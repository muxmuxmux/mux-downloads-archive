//go:build !no_googlechat

package networks

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	gchat "github.com/Deniel9204/mautrix-googlechat/pkg/connector"
	"github.com/rs/zerolog"
	"maunium.net/go/mautrix/bridgev2"

	"most/core/secrets"
)

// A fictional phone webview user agent, like the one the login browser sends on sign-in pages.
const fakeWebviewUA = "Mozilla/5.0 (Linux; Android 17; Pixel Example; wv) AppleWebKit/537.36 (KHTML, like Gecko) Version/4.0 Chrome/150.0.0.0 Mobile Safari/537.36"

// failingCookieLogin answers every submit with err, recording what it got.
type failingCookieLogin struct {
	got map[string]string
	err error
}

func (f *failingCookieLogin) Start(context.Context) (*bridgev2.LoginStep, error) { return nil, nil }
func (f *failingCookieLogin) Cancel()                                            {}
func (f *failingCookieLogin) SubmitCookies(_ context.Context, c map[string]string) (*bridgev2.LoginStep, error) {
	f.got = c
	if f.err != nil {
		return nil, f.err
	}
	return &bridgev2.LoginStep{Type: bridgev2.LoginStepTypeComplete, StepID: "done"}, nil
}

func TestUserAgentKind(t *testing.T) {
	for ua, want := range map[string]string{
		"":                          "none",
		fakeWebviewUA:               "webview",
		GoogleChatDesktop.UserAgent: "desktop",
		"Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) Mobile":         "mobile",
		"Mozilla/5.0 (Linux; Android 17) Chrome/150.0.0.0 Mobile Safari/537.36": "mobile",
	} {
		if got := UserAgentKind(ua); got != want {
			t.Errorf("UserAgentKind(%q) = %q, want %q", ua, got, want)
		}
	}
}

// TestGoogleChatBrowserLoginUsesDesktopAgent checks that the browser flow hands the connector the
// desktop user agent in place of a phone or webview one, and leaves a desktop one alone; the paste
// flow passes its user agent unchanged (chat-networks.md "Google Chat").
func TestGoogleChatBrowserLoginUsesDesktopAgent(t *testing.T) {
	for _, c := range []struct {
		ua      string
		desktop bool
		want    string
	}{
		{fakeWebviewUA, true, GoogleChatDesktop.UserAgent},
		{"Mozilla/5.0 (Linux; Android 17) Chrome/150.0.0.0 Mobile Safari/537.36", true, GoogleChatDesktop.UserAgent},
		{"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) Chrome/150.0.0.0 Safari/537.36", true, "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) Chrome/150.0.0.0 Safari/537.36"},
		{"", true, ""},
		{fakeWebviewUA, false, fakeWebviewUA},
	} {
		fake := &failingCookieLogin{}
		in := fakeCookies()
		if c.ua != "" {
			in[googleChatUserAgentField] = c.ua
		}
		l := &googleChatCookieLogin{inner: fake, desktopAgent: c.desktop}
		if _, err := l.SubmitCookies(context.Background(), in); err != nil {
			t.Fatal(err)
		}
		if fake.got[googleChatUserAgentField] != c.want {
			t.Errorf("ua %q (desktop %v): connector got %q, want %q", c.ua, c.desktop, fake.got[googleChatUserAgentField], c.want)
		}
		if in[googleChatUserAgentField] != c.ua {
			t.Error("the caller's values were changed")
		}
		if fake.got["SID"] != fakeSID {
			t.Errorf("cookies not handed over: %v", fake.got)
		}
	}
	// The real connector wiring: the browser flow is wrapped with the desktop agent, the paste flow
	// without it.
	n, _ := Get("googlechat")
	conn, _ := n.New(&Settings{Secrets: secrets.NewMemory()})
	proc, err := conn.CreateLogin(context.Background(), nil, GoogleChatBrowserFlowID)
	if err != nil {
		t.Fatal(err)
	}
	if w, ok := proc.(*googleChatCookieLogin); !ok || !w.desktopAgent {
		t.Errorf("browser login is %T %+v", proc, proc)
	}
	proc, _ = conn.CreateLogin(context.Background(), nil, GoogleChatPasteFlowID)
	if p, ok := proc.(*googleChatPasteLogin); !ok {
		t.Errorf("paste login is %T", proc)
	} else if w, ok := p.inner.(*googleChatCookieLogin); !ok || w.desktopAgent {
		t.Errorf("paste login wraps %T", p.inner)
	}
	if _, err = conn.CreateLogin(context.Background(), nil, "nonexistent"); err == nil {
		t.Error("an unknown flow started")
	}
	if n.CookieFallback != GoogleChatPasteFlowID {
		t.Errorf("fallback = %q", n.CookieFallback)
	}
}

// TestGoogleChatRefusedLoginIsDiagnosed checks that a refused check runs the diagnosis, logs its
// shape without cookie values, and turns it into the step's error.
func TestGoogleChatRefusedLoginIsDiagnosed(t *testing.T) {
	for _, connectorErr := range []error{gchat.ErrLoginFailed, gchat.ErrLoginCookiesInvalid} {
		var buf bytes.Buffer
		ctx := zerolog.New(&buf).WithContext(context.Background())
		var diagUA string
		l := &googleChatCookieLogin{inner: &failingCookieLogin{err: connectorErr}, desktopAgent: true,
			diagnose: func(_ context.Context, c map[string]string, ua string) GoogleChatDiagnosis {
				diagUA = ua
				return GoogleChatDiagnosis{Status: 200, FinalHost: "chat.google.com", FinalPath: "/u/0/mole/world",
					Title: "Google Chat", Markers: []string{"app_page"}}
			}}
		in := fakeCookies()
		in[googleChatUserAgentField] = fakeWebviewUA
		_, err := l.SubmitCookies(ctx, in)
		if err == nil || err.Error() != "Google sent its app download page instead of Chat, as it does for phones." {
			t.Fatalf("error = %v", err)
		}
		if diagUA != GoogleChatDesktop.UserAgent {
			t.Errorf("diagnosed with %q", diagUA)
		}
		log := buf.String()
		for _, want := range []string{`"cookie_names":["COMPASS","HSID","OSID","SID","SSID"]`, `"user_agent_kind":"webview"`,
			`"user_agent_replaced":true`, `"final_host":"chat.google.com"`, `"markers":["app_page"]`, `"status":200`} {
			if !strings.Contains(log, want) {
				t.Errorf("log lacks %s:\n%s", want, log)
			}
		}
		for _, secret := range []string{fakeCompass, fakeSID, "ssid-1", "osid-1", "hsid-1", "Pixel Example"} {
			if strings.Contains(log, secret) {
				t.Errorf("log holds %q", secret)
			}
		}
	}
	// Other errors pass through without a diagnosis.
	called := false
	l := &googleChatCookieLogin{inner: &failingCookieLogin{err: bridgev2.WrapRespErrManual(context.Canceled, "X", 400)},
		diagnose: func(context.Context, map[string]string, string) GoogleChatDiagnosis {
			called = true
			return GoogleChatDiagnosis{}
		}}
	if _, err := l.SubmitCookies(context.Background(), fakeCookies()); err == nil || called {
		t.Errorf("err %v, diagnosed %v", err, called)
	}
}

// TestDiagnoseGoogleChat runs the diagnostic request against fake pages: the redirects, the final
// host and path without the query, the title with emails masked, the markers, the cookies sent
// as the connector's jar sends them, and the cause.
func TestDiagnoseGoogleChat(t *testing.T) {
	const signIn = `<html><head><title>Sign in - Google Accounts (alice@example.com)</title></head><body>` +
		`<script nonce="n">window.WIZ_global_data = {"qwAQke":"AccountsSignInUi","cfb2h":"boot"};</script>` +
		`<form action="https://accounts.google.com/v3/signin/identifier"></form></body></html>`
	const app = `<html><head><title>Google Chat</title></head><body>Install the Google Chat standalone app ` +
		`<a href="https://play.google.com/store/apps/details?id=com.google.android.apps.dynamite">Get it</a></body></html>`
	const ok = `<html><head><title>Chat</title></head><body><script nonce="n">window.WIZ_global_data = {"qwAQke":"DynamiteWebUi","SMqcke":"xsrf-example"};</script></body></html>`
	const changed = `<html><head><title>Chat</title></head><body><script>window.WIZ_global_data={"qwAQke":"DynamiteWebUi"}</script></body></html>`

	var gotCookie, gotUA, gotRefer string
	mux := http.NewServeMux()
	mux.HandleFunc("/u/0/mole/world", func(w http.ResponseWriter, r *http.Request) {
		gotCookie, gotUA, gotRefer = r.Header.Get("Cookie"), r.Header.Get("User-Agent"), r.Header.Get("refer")
		switch r.Header.Get("X-Test-Page") {
		case "signin":
			http.Redirect(w, r, "/v3/signin/identifier?continue=secret-query", http.StatusFound)
		case "app":
			_, _ = w.Write([]byte(app))
		case "ok":
			_, _ = w.Write([]byte(ok))
		case "changed":
			_, _ = w.Write([]byte(changed))
		default:
			http.Error(w, "nope", http.StatusForbidden)
		}
	})
	mux.HandleFunc("/v3/signin/identifier", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(signIn))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	page := ""
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		r.Header.Set("X-Test-Page", page)
		return http.DefaultTransport.RoundTrip(r)
	})}
	all := func(string) bool { return true }
	cookies := map[string]string{"COMPASS": fakeCompass, "SID": fakeSID, "__Secure-1PSID": "p1", googleChatUserAgentField: "ignored"}

	page = "signin"
	d := DiagnoseGoogleChat(context.Background(), client, srv.URL+"/u/0", cookies, "", all)
	if d.Status != 200 || len(d.Hops) != 1 || !strings.HasSuffix(d.Hops[0], "/v3/signin/identifier") || d.FinalPath != "/v3/signin/identifier" {
		t.Errorf("sign-in diagnosis = %+v", d)
	}
	if d.Title != "Sign in - Google Accounts (<email>)" || d.UIName != "AccountsSignInUi" || !d.Has("accounts_sign_in_ui") || !d.Has("sign_in_form") {
		t.Errorf("sign-in page = %+v", d)
	}
	if d.Reason() != "Google asked to sign in again, so it didn't take this session." {
		t.Errorf("sign-in cause = %q", d.Reason())
	}
	for _, h := range append(d.Hops, d.FinalPath) {
		if strings.Contains(h, "secret-query") {
			t.Errorf("a query was kept: %q", h)
		}
	}
	if gotCookie != "COMPASS="+fakeCompass+"; SID="+fakeSID+"; __SECURE-1PSID=p1" || gotUA != GoogleChatDesktop.UserAgent || gotRefer != "https://mail.google.com/" {
		t.Errorf("sent cookie %q, ua %q, refer %q", gotCookie, gotUA, gotRefer)
	}

	page = "app"
	d = DiagnoseGoogleChat(context.Background(), client, srv.URL+"/u/0", cookies, fakeWebviewUA, func(string) bool { return false })
	if !d.Has("app_page") || d.Has("wiz_global_data") || d.Reason() != "Google sent its app download page instead of Chat, as it does for phones." {
		t.Errorf("app page = %+v, %q", d, d.Reason())
	}
	if gotCookie != "" || gotUA != fakeWebviewUA {
		t.Errorf("cookies went to a host that is not allowed (%q) or ua %q", gotCookie, gotUA)
	}

	page = "ok"
	d = DiagnoseGoogleChat(context.Background(), client, srv.URL+"/u/0", cookies, "", all)
	if !d.Has("wiz_connector_form") || !d.Has("xsrf_token") || d.UIName != "DynamiteWebUi" || !strings.Contains(d.Reason(), "second check") {
		t.Errorf("ok page = %+v, %q", d, d.Reason())
	}

	page = "changed"
	d = DiagnoseGoogleChat(context.Background(), client, srv.URL+"/u/0", cookies, "", all)
	if !d.Has("wiz_global_data") || d.Has("wiz_connector_form") || d.Reason() != "Chat's page has changed, so its data can't be read." {
		t.Errorf("changed page = %+v, %q", d, d.Reason())
	}

	page = "forbidden"
	d = DiagnoseGoogleChat(context.Background(), client, srv.URL+"/u/0", cookies, "", all)
	if d.Status != 403 || d.Reason() != "Google answered with an error (HTTP 403)." {
		t.Errorf("forbidden = %+v, %q", d, d.Reason())
	}

	d = DiagnoseGoogleChat(context.Background(), client, "http://127.0.0.1:1/u/0", cookies, "", all)
	if d.Err == "" || strings.Contains(d.Err, "mole/world") || !strings.Contains(d.Reason(), "couldn't reach Google") {
		t.Errorf("unreachable = %+v", d)
	}

	for host, want := range map[string]bool{"chat.google.com": true, "google.com": true, "evilgoogle.com": false, "lh3.googleusercontent.com": false} {
		if googleHost(host) != want {
			t.Errorf("googleHost(%q) != %v", host, want)
		}
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
