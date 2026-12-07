package outlook

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"

	"most/core/sources/gmail"
)

// fakeIdentity is a local stand-in for the Microsoft identity platform's token endpoint. Tests never
// reach Microsoft.
type fakeIdentity struct {
	mu       sync.Mutex
	forms    []url.Values
	status   int
	answer   map[string]any
	srv      *httptest.Server
	clientID string
}

func newFakeIdentity(t *testing.T) *fakeIdentity {
	f := &fakeIdentity{status: 200, clientID: "11111111-2222-3333-4444-555555555555"}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/common/oauth2/v2.0/token" || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		_ = r.ParseForm()
		f.mu.Lock()
		f.forms = append(f.forms, r.PostForm)
		status, answer := f.status, f.answer
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(answer)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeIdentity) set(status int, answer map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.status, f.answer = status, answer
}

func (f *fakeIdentity) last() url.Values {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.forms[len(f.forms)-1]
}

func idToken(claims map[string]string) string {
	raw, _ := json.Marshal(claims)
	return "eyJhbGciOiJub25lIn0." + base64.RawURLEncoding.EncodeToString(raw) + ".sig"
}

func TestAuthorizeURLAndPKCE(t *testing.T) {
	p := NewPKCE()
	if len(p.Verifier) < 43 || p.State == "" || p.Verifier == p.State {
		t.Fatalf("pkce %+v", p)
	}
	sum := sha256.Sum256([]byte(p.Verifier))
	if p.Challenge != base64.RawURLEncoding.EncodeToString(sum[:]) {
		t.Fatal("the challenge is not S256 of the verifier")
	}
	u, err := url.Parse(AuthorizeURL(LoginBase, "11111111-2222-3333-4444-555555555555", "alice@outlook.com", p))
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if u.Host != "login.microsoftonline.com" || u.Path != "/common/oauth2/v2.0/authorize" {
		t.Fatalf("endpoint %s", u)
	}
	for k, want := range map[string]string{
		"client_id": "11111111-2222-3333-4444-555555555555", "response_type": "code", "redirect_uri": RedirectURI,
		"code_challenge": p.Challenge, "code_challenge_method": "S256", "state": p.State, "login_hint": "alice@outlook.com",
		"response_mode": "query",
	} {
		if q.Get(k) != want {
			t.Fatalf("%s = %q, want %q", k, q.Get(k), want)
		}
	}
	for _, s := range []string{"https://outlook.office.com/IMAP.AccessAsUser.All", "https://outlook.office.com/SMTP.Send", "offline_access"} {
		if !strings.Contains(q.Get("scope"), s) {
			t.Fatalf("scope lacks %s", s)
		}
	}
	if q.Get("client_secret") != "" {
		t.Fatal("a public client has no secret")
	}
	if !ValidClientID("11111111-2222-3333-4444-555555555555") || ValidClientID("thunderbird") || ValidClientID("") {
		t.Fatal("client ID check")
	}
}

func TestRedeemRenewAndRotation(t *testing.T) {
	f := newFakeIdentity(t)
	ctx := context.Background()
	f.set(200, map[string]any{"access_token": "at1", "refresh_token": "rt1", "expires_in": 3600,
		"id_token": idToken(map[string]string{"tid": PersonalTenant, "preferred_username": "alice@outlook.com"})})
	tok, err := Redeem(ctx, f.srv.URL, f.clientID, "the-code", "the-verifier")
	if err != nil {
		t.Fatal(err)
	}
	form := f.last()
	if form.Get("grant_type") != "authorization_code" || form.Get("code") != "the-code" || form.Get("code_verifier") != "the-verifier" ||
		form.Get("redirect_uri") != RedirectURI || form.Get("client_id") != f.clientID {
		t.Fatalf("redeem form %v", form)
	}
	if tok.Access != "at1" || tok.Refresh != "rt1" || tok.TenantID != PersonalTenant || tok.Username != "alice@outlook.com" {
		t.Fatalf("token %+v", tok)
	}
	if SMTPAddr(tok.TenantID) != PersonalSMTPAddr || SMTPAddr("aaaaaaaa-0000-0000-0000-000000000000") != WorkSMTPAddr {
		t.Fatal("SMTP servers by tenant")
	}

	// The current token is used until close to expiry; then the refresh token renews it and a rotated
	// refresh token is saved.
	var saved []string
	src := NewSource(f.srv.URL, f.clientID, "rt1", tok, func(r string) error { saved = append(saved, r); return nil })
	if at, err := src.Token(false); err != nil || at != "at1" {
		t.Fatalf("current token: %q %v", at, err)
	}
	f.set(200, map[string]any{"access_token": "at2", "refresh_token": "rt2", "expires_in": 3600})
	if at, err := src.Token(true); err != nil || at != "at2" {
		t.Fatalf("fresh token: %q %v", at, err)
	}
	if form := f.last(); form.Get("grant_type") != "refresh_token" || form.Get("refresh_token") != "rt1" {
		t.Fatalf("renew form %v", form)
	}
	if len(saved) != 1 || saved[0] != "rt2" {
		t.Fatalf("rotated refresh token not saved: %v", saved)
	}
	f.set(200, map[string]any{"access_token": "at3", "expires_in": 60}) // expires inside the margin
	if at, _ := src.Token(true); at != "at3" {
		t.Fatal("at3")
	}
	if f.last().Get("refresh_token") != "rt2" {
		t.Fatal("the rotated refresh token is the one used next")
	}
	f.set(200, map[string]any{"access_token": "at4", "expires_in": 3600})
	if at, _ := src.Token(false); at != "at4" {
		t.Fatal("a token about to expire is renewed")
	}

	// Refused: the account must sign in again. The message names the reason, never a token.
	f.set(400, map[string]any{"error": "invalid_grant", "error_description": "AADSTS70000: The refresh token has expired.\r\nTrace ID: x"})
	_, err = src.Token(true)
	if !errors.Is(err, gmail.ErrBadCredentials) || strings.Contains(err.Error(), "rt2") || strings.Contains(err.Error(), "Trace") {
		t.Fatalf("refused refresh: %v", err)
	}

	// Microsoft down: temporary.
	f.set(503, map[string]any{})
	if _, err = src.Token(true); !errors.Is(err, gmail.ErrAuthUnavailable) || errors.Is(err, gmail.ErrBadCredentials) {
		t.Fatalf("unavailable: %v", err)
	}
	if _, err = Renew(ctx, "http://127.0.0.1:1", f.clientID, "rt"); !errors.Is(err, gmail.ErrAuthUnavailable) {
		t.Fatalf("unreachable: %v", err)
	}
}

func TestNoRefreshTokenIsBadCredentials(t *testing.T) {
	src := NewSource("http://127.0.0.1:1", "id", "", nil, nil)
	if _, err := src.Token(false); !errors.Is(err, gmail.ErrBadCredentials) {
		t.Fatal(err)
	}
}

func TestExtractJSOnlyOnTheRedirect(t *testing.T) {
	if !strings.Contains(ExtractJS, RedirectURI) || !strings.Contains(ExtractJS, `"code"`) || !strings.Contains(ExtractJS, `"state"`) {
		t.Fatal("extract_js reads the code and state from the redirect only")
	}
	re := regexp.MustCompile(RedirectPattern)
	if !re.MatchString(RedirectURI+"?code=x&state=y") || re.MatchString("https://login.live.com/oauth20_authorize.srf?x=1") ||
		re.MatchString("https://evil.example/?u="+RedirectURI+"?code=x") {
		t.Fatal("the wait pattern matches only the redirect")
	}
}
