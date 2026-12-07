//go:build !no_googlechat

package networks

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"strings"
	"testing"

	gchat "github.com/Deniel9204/mautrix-googlechat/pkg/connector"
	"github.com/rs/zerolog"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"

	"most/core/secrets"
)

// Fictional cookie values; nothing here talks to Google.
const (
	fakeCompass = "dynamite-ui=CgAQ0123456789"
	fakeSID     = "g.a000example-sid"
)

func fakeCookies() map[string]string {
	return map[string]string{"COMPASS": fakeCompass, "SSID": "ssid-1", "SID": fakeSID, "OSID": "osid-1", "HSID": "hsid-1"}
}

// countingStore counts writes to a memory store.
type countingStore struct {
	*secrets.Memory
	puts int
}

func (s *countingStore) Put(key, value string) error {
	s.puts++
	return s.Memory.Put(key, value)
}

// TestGoogleChatRegistered checks the connector, its config, the flows most offers and the
// history limits (chat-networks.md "Google Chat").
func TestGoogleChatRegistered(t *testing.T) {
	n, err := Get("googlechat")
	if err != nil {
		t.Fatal(err)
	}
	if n.DisplayName != "Google Chat" || n.NeedsConfig(&Settings{}) != "" || n.Wake != nil || n.Directory != nil {
		t.Errorf("unexpected network: %+v", n)
	}
	connector, err := n.New(&Settings{Secrets: secrets.NewMemory()})
	if err != nil {
		t.Fatal(err)
	}
	gc, ok := connector.(*GoogleChatConnector)
	if !ok {
		t.Fatalf("connector is %T", connector)
	}
	if got := gc.GetName().NetworkID; got != "googlechat" {
		t.Errorf("network ID = %q", got)
	}
	cfg := gc.GChatConnector.Config
	if cfg.InitialChatSync != GoogleChatInitialChats || strings.Contains(cfg.DisplaynameTemplate, "(Google Chat)") ||
		!cfg.DisableInlineURLMedia || cfg.DisableOutboundMedia {
		t.Errorf("config = %+v", cfg)
	}
	if err = cfg.PostProcess(); err != nil {
		t.Fatal(err)
	}
	if got := cfg.FormatDisplayname(context.Background(), gchat.DisplaynameParams{Name: "Alice Example", Email: "alice@example.com"}); got != "Alice Example" {
		t.Errorf("display name = %q", got)
	}
	if got := cfg.FormatDisplayname(context.Background(), gchat.DisplaynameParams{Email: "bob@example.com"}); got != "bob@example.com" {
		t.Errorf("display name without a name = %q", got)
	}
	withPreviews, _ := n.New(&Settings{FetchLinkPreviews: true})
	if withPreviews.(*GoogleChatConnector).GChatConnector.Config.DisableInlineURLMedia {
		t.Error("link-chip media stays off with Fetch link previews on")
	}

	flows := n.Flows(connector)
	if len(flows) != 2 || flows[0].ID != GoogleChatBrowserFlowID || flows[0].Name != "Browser" ||
		flows[1].ID != GoogleChatPasteFlowID || flows[1].Name != "Paste from a desktop browser" {
		t.Fatalf("flows = %+v", flows)
	}
	if n.Recommended != GoogleChatBrowserFlowID || n.RecommendReason == "" {
		t.Errorf("recommended = %q %q", n.Recommended, n.RecommendReason)
	}

	bcfg := BridgeConfig("!googlechat")
	n.AdjustBridge(bcfg)
	if b := bcfg.Backfill; !b.Enabled || b.MaxInitialMessages != GoogleChatInitialMessages || b.MaxCatchupMessages != GoogleChatCatchupMessages ||
		b.Queue.Enabled || b.Threads.MaxInitialMessages != 0 {
		t.Errorf("backfill = %+v", b)
	}
	// The connector keys spaces without a receiver, which split portals refuse.
	if bcfg.SplitPortals || !BridgeConfig("!x").SplitPortals {
		t.Errorf("split portals: Google Chat %v, shared %v", bcfg.SplitPortals, BridgeConfig("!x").SplitPortals)
	}
	if shared := BridgeConfig("!x").Backfill; shared.MaxInitialMessages <= GoogleChatInitialMessages {
		t.Errorf("Google Chat should load less than the shared %d", shared.MaxInitialMessages)
	}
}

// TestGoogleChatCookieStep checks the connector's web view step after most's adjustment: most's
// instructions with the account warning, sign-in on accounts.google.com with no forced user agent,
// submission on the signed-in pages, the connector's fields plus optional extra cookies, and
// chat.google.com alone loaded as a desktop site.
func TestGoogleChatCookieStep(t *testing.T) {
	n, _ := Get("googlechat")
	connector, _ := n.New(&Settings{Secrets: secrets.NewMemory()})
	proc, err := connector.CreateLogin(context.Background(), nil, GoogleChatBrowserFlowID)
	if err != nil {
		t.Fatal(err)
	}
	step, err := proc.Start(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	n.AdjustLoginStep(step)
	if step.Type != bridgev2.LoginStepTypeCookies || step.Instructions != GoogleChatBrowserInstructions ||
		!strings.Contains(step.Instructions, GoogleChatAccountWarning) {
		t.Fatalf("step = %+v", step)
	}
	p := step.CookiesParams
	if p == nil || p.URL != GoogleChatSignInURL || p.UserAgent != "" || p.WaitForURLPattern != GoogleChatSignedInPattern {
		t.Fatalf("cookie params = %+v", p)
	}
	if u, err := url.Parse(p.URL); err != nil || u.Host != "accounts.google.com" || u.Query().Get("continue") != "https://chat.google.com/" {
		t.Errorf("sign-in URL = %q", p.URL)
	}
	wait := regexp.MustCompile(p.WaitForURLPattern)
	for _, page := range []string{"https://chat.google.com/u/0/", "https://mail.google.com/chat/u/0/"} {
		if !wait.MatchString(page) {
			t.Errorf("%s is not a signed-in page", page)
		}
	}
	if wait.MatchString("https://accounts.google.com/v3/signin/identifier?continue=https%3A%2F%2Fchat.google.com%2F") {
		t.Error("the sign-in page counts as signed in")
	}
	// Adjusting twice adds the extra cookies once.
	n.AdjustLoginStep(step)
	var required []string
	ua := false
	for _, f := range p.Fields {
		if f.Required {
			required = append(required, f.ID)
		}
		if f.ID == googleChatUserAgentField && !f.Required && len(f.Sources) == 1 && f.Sources[0].Name == "User-Agent" {
			ua = true
		}
	}
	if strings.Join(required, ",") != "COMPASS,SSID,SID,OSID,HSID" || !ua || len(p.Fields) != 6+len(googleChatExtraCookies) {
		t.Errorf("fields = %+v", p.Fields)
	}

	d := n.CookieDesktop
	if d == nil || d.UserAgent == "" || strings.Contains(d.UserAgent, "Android") || strings.Contains(d.UserAgent, "Mobile") ||
		d.URL != "https://chat.google.com/" {
		t.Fatalf("desktop pages = %+v", d)
	}
	desk := regexp.MustCompile(d.URLPattern)
	if !desk.MatchString("https://chat.google.com/u/0/") || desk.MatchString(GoogleChatSignInURL) ||
		desk.MatchString("https://accounts.google.com/v3/signin/challenge/pwd") {
		t.Errorf("desktop pattern %q", d.URLPattern)
	}
	app := regexp.MustCompile(d.AppPagePattern)
	for _, text := range []string{"Install the Google Chat standalone app",
		`<a href="https://play.google.com/store/apps/details?id=com.google.android.apps.dynamite">Get it</a>`} {
		if !app.MatchString(text) {
			t.Errorf("app page not recognised: %q", text)
		}
	}
	if app.MatchString("Chat with Alice Example") {
		t.Error("an ordinary chat page counts as the app page")
	}

	// The connector reads only /u/0, so the account picker allows only index 0, isolates the step and
	// signs the login browser in to only the picked account otherwise.
	a := n.CookieAccounts
	if a == nil || a.UsableIndex != "0" || !a.Isolated || !strings.HasPrefix(a.SwitchURL, "https://accounts.google.com/Logout?continue=") ||
		!strings.HasPrefix(a.SwitchContinue, GoogleChatSignInURL) || !strings.Contains(a.SwitchContinue, "{email}") ||
		!strings.Contains(a.Probe, "oPEP7c") || !strings.Contains(a.Probe, "'/u/' + i + '/'") {
		t.Errorf("account picker = %+v", a)
	}
}

// fakeCookieLogin records what the paste flow hands to the connector's cookie login.
type fakeCookieLogin struct {
	got       map[string]string
	cancelled bool
}

func (f *fakeCookieLogin) Start(context.Context) (*bridgev2.LoginStep, error) { return nil, nil }
func (f *fakeCookieLogin) Cancel()                                            { f.cancelled = true }
func (f *fakeCookieLogin) SubmitCookies(_ context.Context, c map[string]string) (*bridgev2.LoginStep, error) {
	f.got = c
	return &bridgev2.LoginStep{Type: bridgev2.LoginStepTypeComplete, StepID: "done"}, nil
}

// TestGoogleChatPasteFlow checks most's paste flow: its step, and that pasted cookies and the user
// agent reach the connector's cookie login unchanged.
func TestGoogleChatPasteFlow(t *testing.T) {
	n, _ := Get("googlechat")
	connector, _ := n.New(&Settings{Secrets: secrets.NewMemory()})
	proc, err := connector.CreateLogin(context.Background(), nil, GoogleChatPasteFlowID)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := proc.(*googleChatPasteLogin); !ok {
		t.Fatalf("paste login is %T", proc)
	}
	step, err := proc.Start(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if step.Type != bridgev2.LoginStepTypeUserInput || step.StepID != googleChatPasteStep ||
		!strings.Contains(step.Instructions, "private (incognito) window") || !strings.Contains(step.Instructions, GoogleChatAccountWarning) {
		t.Fatalf("step = %+v", step)
	}
	f := step.UserInputParams.Fields
	if len(f) != 2 || f[0].ID != "cookies" || f[0].Type != bridgev2.LoginInputFieldTypePassword || f[0].Optional ||
		f[1].ID != googleChatUserAgentField || !f[1].Optional {
		t.Fatalf("fields = %+v", f)
	}

	fake := &fakeCookieLogin{}
	pl := &googleChatPasteLogin{inner: fake}
	header := "COMPASS=" + fakeCompass + "; SSID=ssid-1; SID=" + fakeSID + "; OSID=osid-1; HSID=hsid-1; NID=nid-1"
	next, err := pl.SubmitUserInput(context.Background(), map[string]string{"cookies": header, googleChatUserAgentField: " Mozilla/5.0 (Example) "})
	if err != nil || next.Type != bridgev2.LoginStepTypeComplete {
		t.Fatalf("submit: %v %+v", err, next)
	}
	if fake.got["COMPASS"] != fakeCompass || fake.got["SID"] != fakeSID || fake.got["NID"] != "nid-1" ||
		fake.got[googleChatUserAgentField] != "Mozilla/5.0 (Example)" {
		t.Errorf("handed over %v", fake.got)
	}
	if _, err = pl.SubmitUserInput(context.Background(), map[string]string{"cookies": "   "}); err == nil {
		t.Error("an empty paste was accepted")
	}
	pl.Cancel()
	if !fake.cancelled {
		t.Error("Cancel did not reach the connector's login")
	}
}

// TestGoogleChatNeedsSecretStore checks that no login starts without a secret store: the cookies
// would have nowhere safe to go.
func TestGoogleChatNeedsSecretStore(t *testing.T) {
	n, _ := Get("googlechat")
	connector, _ := n.New(&Settings{})
	for _, flow := range []string{GoogleChatBrowserFlowID, GoogleChatPasteFlowID} {
		if _, err := connector.CreateLogin(context.Background(), nil, flow); !errors.Is(err, errNoSecretStore) {
			t.Errorf("%s: err = %v", flow, err)
		}
	}
	if _, err := connector.(*GoogleChatConnector).Seal("1", []byte(`{"cookies":{"SID":"x"}}`)); err == nil {
		t.Error("cookies were sealed without a secret store")
	}
}

func TestParseGoogleCookies(t *testing.T) {
	chrome := "curl 'https://chat.google.com/u/0/webchannel/events?VER=8' \\\n" +
		"  -H 'accept: */*' \\\n" +
		"  -b 'COMPASS=" + fakeCompass + "; SSID=ssid-1; SID=" + fakeSID + "; OSID=osid-1; HSID=hsid-1' \\\n" +
		"  -H 'user-agent: Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/141.0.0.0 Safari/537.36'"
	firefox := `curl 'https://chat.google.com/api/get_self_user_status' -X POST -H 'User-Agent: Mozilla/5.0 (X11; Linux x86_64; rv:140.0) Gecko/20100101 Firefox/140.0' -H 'Cookie: SID=` + fakeSID + `; HSID=hsid-1; SSID=ssid-1; OSID=osid-1; COMPASS=` + fakeCompass + `'`
	ansi := `curl 'https://chat.google.com/' -H $'cookie: SID=` + fakeSID + `; COMPASS=a\'b'`
	cases := []struct {
		name, in, ua string
		want         map[string]string
	}{
		{"chrome curl", chrome, "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/141.0.0.0 Safari/537.36", fakeCookies()},
		{"firefox curl", firefox, "Mozilla/5.0 (X11; Linux x86_64; rv:140.0) Gecko/20100101 Firefox/140.0", fakeCookies()},
		{"ansi-c quoting", ansi, "", map[string]string{"SID": fakeSID, "COMPASS": "a'b"}},
		{"cookie header", "cookie: SID=" + fakeSID + "; HSID=hsid-1", "", map[string]string{"SID": fakeSID, "HSID": "hsid-1"}},
		{"bare header", "SID=" + fakeSID + ";HSID=hsid-1;", "", map[string]string{"SID": fakeSID, "HSID": "hsid-1"}},
		{"json object", `{"COMPASS":"` + fakeCompass + `","SID":"` + fakeSID + `"}`, "", map[string]string{"COMPASS": fakeCompass, "SID": fakeSID}},
		{"cookie editor array", `[{"name":"SID","value":"` + fakeSID + `","domain":".google.com"},{"name":"OSID","value":"osid-1"}]`, "",
			map[string]string{"SID": fakeSID, "OSID": "osid-1"}},
	}
	for _, c := range cases {
		got, ua, err := ParseGoogleCookies(c.in)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if ua != c.ua || len(got) != len(c.want) {
			t.Errorf("%s: got %v, ua %q", c.name, got, ua)
			continue
		}
		for k, v := range c.want {
			if got[k] != v {
				t.Errorf("%s: %s = %q, want %q", c.name, k, got[k], v)
			}
		}
	}
	for _, bad := range []string{"", "hello", "curl 'https://chat.google.com/'", "{not json", "[1,2]"} {
		if _, _, err := ParseGoogleCookies(bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}

// TestGoogleChatSeal checks that a login's cookies go to the secret store and out of the metadata
// the database keeps, that unchanged cookies are not written again, and that the login loads with
// them back.
func TestGoogleChatSeal(t *testing.T) {
	st := &countingStore{Memory: secrets.NewMemory()}
	n, _ := Get("googlechat")
	connector, _ := n.New(&Settings{Secrets: st})
	gc := connector.(*GoogleChatConnector)

	meta := &gchat.UserLoginMetadata{Cookies: fakeCookies(), UserAgent: "Mozilla/5.0 (Example)", Revision: 42}
	raw, _ := json.Marshal(meta)
	sealed, err := gc.Seal("1001", raw)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(sealed), fakeSID) || strings.Contains(string(sealed), "cookies") {
		t.Fatalf("sealed metadata still holds the cookies: %s", sealed)
	}
	var back gchat.UserLoginMetadata
	if err = json.Unmarshal(sealed, &back); err != nil || back.Revision != 42 || back.UserAgent != meta.UserAgent || back.Cookies != nil {
		t.Fatalf("sealed metadata = %s (%v)", sealed, err)
	}
	kept, err := st.Get(GoogleChatCookieKey("1001"))
	if err != nil || !strings.Contains(kept, fakeSID) {
		t.Fatalf("secret store = %q, %v", kept, err)
	}

	// The connector saves on every event; unchanged cookies are not written again.
	meta.Revision = 43
	raw, _ = json.Marshal(meta)
	if _, err = gc.Seal("1001", raw); err != nil || st.puts != 1 {
		t.Errorf("puts = %d, %v", st.puts, err)
	}
	// Rotated cookies are.
	meta.Cookies["SIDCC"] = "sidcc-1"
	raw, _ = json.Marshal(meta)
	if _, err = gc.Seal("1001", raw); err != nil || st.puts != 2 {
		t.Errorf("puts after rotation = %d, %v", st.puts, err)
	}
	// A logout clears the metadata's cookies; the secret stays until the login is deleted.
	raw, _ = json.Marshal(&gchat.UserLoginMetadata{Revision: 44})
	if out, err := gc.Seal("1001", raw); err != nil || strings.Contains(string(out), "cookies") {
		t.Errorf("logged-out metadata = %s, %v", out, err)
	}
	if _, err = st.Get(GoogleChatCookieKey("1001")); err != nil {
		t.Errorf("logout removed the secret: %v", err)
	}

	// A fresh connector, as after a restart, loads the login with its cookies back.
	connector2, _ := n.New(&Settings{Secrets: st})
	login := &bridgev2.UserLogin{UserLogin: &database.UserLogin{ID: "1001", Metadata: &back}, Log: zerolog.Nop()}
	if err = connector2.LoadUserLogin(context.Background(), login); err != nil {
		t.Fatal(err)
	}
	if back.Cookies["SID"] != fakeSID || back.Cookies["SIDCC"] != "sidcc-1" {
		t.Errorf("restored cookies = %v", back.Cookies)
	}
	if _, ok := login.Client.(*gchat.GChatClient); !ok {
		t.Errorf("client = %T", login.Client)
	}
	// What was just read is not written back.
	puts := st.puts
	raw, _ = json.Marshal(&back)
	if _, err = connector2.(*GoogleChatConnector).Seal("1001", raw); err != nil || st.puts != puts {
		t.Errorf("puts after load = %d, want %d (%v)", st.puts, puts, err)
	}

	if err = gc.Forget("1001"); err != nil {
		t.Fatal(err)
	}
	if _, err = st.Get(GoogleChatCookieKey("1001")); !errors.Is(err, secrets.ErrNotFound) {
		t.Errorf("forgotten cookies: %v", err)
	}
	if err = gc.Forget("1001"); err != nil {
		t.Errorf("forgetting twice: %v", err)
	}
}
