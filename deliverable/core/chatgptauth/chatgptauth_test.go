package chatgptauth

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func signIn(t *testing.T, a *Account) Status {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	s, err := a.SignIn(ctx, browser(t))
	if err != nil {
		t.Fatalf("sign-in: %v", err)
	}
	return s
}

func storedRecord(t *testing.T, a *Account) record {
	t.Helper()
	v, err := a.store.Get(SecretKey(a.id))
	if err != nil {
		t.Fatalf("no stored record: %v", err)
	}
	var r record
	if err := json.Unmarshal([]byte(v), &r); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(v, "access-fake") {
		t.Fatalf("an access token was persisted")
	}
	return r
}

// TestSignInRegistersRefreshesAndListsModels walks the whole flow A against the fake issuer:
// dynamic registration, the code exchange, a rotated refresh, the model list and a sign-in again.
func TestSignInRegistersRefreshesAndListsModels(t *testing.T) {
	f, clk, store := setup(t)
	a := New(store, "acct1", f.config())

	s := signIn(t, a)
	if !s.SignedIn || s.Email != "alice@example.com" || s.Plan != "plus" {
		t.Fatalf("status = %+v", s)
	}

	q := f.authorize[0]
	for k, want := range map[string]string{
		"response_type": "code", "client_id": dynamicClientID, "agent_name_hint": "mux",
		"scope": scopes, "resource": DefaultResource, "code_challenge_method": "S256",
	} {
		if q.Get(k) != want {
			t.Errorf("authorize %s = %q, want %q", k, q.Get(k), want)
		}
	}
	ru, _ := url.Parse(q.Get("redirect_uri"))
	if ru.Scheme != "http" || ru.Hostname() != "127.0.0.1" || ru.Path != "/auth/callback" {
		t.Errorf("redirect_uri = %s", ru)
	}
	if !strings.HasPrefix(q.Get("ext_agent_host_id"), thumbprintURN) {
		t.Errorf("ext_agent_host_id = %q", q.Get("ext_agent_host_id"))
	}
	if len(q.Get("state")) < 43 || len(q.Get("nonce")) < 43 || q.Get("state") == q.Get("nonce") {
		t.Errorf("state/nonce too short or equal")
	}
	ex := f.tokenForms[0]
	if ex.Get("grant_type") != "authorization_code" || ex.Get("client_id") != "oaiapp_fake1" ||
		ex.Get("redirect_uri") != q.Get("redirect_uri") || ex.Get("code_verifier") == "" {
		t.Errorf("exchange form = %v", ex)
	}

	rec := storedRecord(t, a)
	if rec.ClientID != "oaiapp_fake1" || rec.RefreshToken == "" || rec.NeedsSignIn {
		t.Fatalf("record = %+v", rec)
	}
	firstRefresh := rec.RefreshToken

	tok1, err := a.Token(context.Background())
	if err != nil || tok1 == "" {
		t.Fatalf("token: %q %v", tok1, err)
	}
	if f.refreshes != 0 {
		t.Fatalf("a fresh token was refreshed")
	}

	// Under five minutes left: refresh, rotating the refresh token.
	clk.Add(56 * time.Minute)
	tok2, err := a.Token(context.Background())
	if err != nil || tok2 == tok1 {
		t.Fatalf("refreshed token: %q %v", tok2, err)
	}
	rf := f.tokenForms[len(f.tokenForms)-1]
	if rf.Get("grant_type") != "refresh_token" || rf.Get("client_id") != "oaiapp_fake1" ||
		rf.Get("refresh_token") != firstRefresh || rf.Has("scope") {
		t.Errorf("refresh form = %v", rf)
	}
	if rec := storedRecord(t, a); rec.RefreshToken == firstRefresh {
		t.Fatalf("the rotated refresh token was not saved")
	}

	models, err := a.Models(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 2 || models[0] != (Model{"gpt-fake-1", "Fake One"}) || models[1] != (Model{"gpt-fake-2", "gpt-fake-2"}) {
		t.Fatalf("models = %+v", models)
	}

	// Sign in again: the issued client ID and the hints, no agent_name_hint, same host ID.
	signIn(t, a)
	q2 := f.authorize[1]
	if q2.Get("client_id") != "oaiapp_fake1" || q2.Has("agent_name_hint") ||
		q2.Get("id_token_hint") == "" || q2.Get("login_hint") != "alice@example.com" ||
		q2.Get("ext_agent_host_id") != q.Get("ext_agent_host_id") {
		t.Errorf("reauthorize = %v", q2)
	}
	if rec := storedRecord(t, a); rec.ClientID != "oaiapp_fake1" {
		t.Errorf("client ID changed on sign in again: %s", rec.ClientID)
	}
}

func TestTokenAfterRestartRefreshes(t *testing.T) {
	f, _, store := setup(t)
	signIn(t, New(store, "acct1", f.config()))
	restarted := New(store, "acct1", f.config())
	if tok, err := restarted.Token(context.Background()); err != nil || tok == "" {
		t.Fatalf("token after restart: %v", err)
	}
	if f.refreshes != 1 {
		t.Fatalf("refreshes = %d, want 1", f.refreshes)
	}
}

func TestPortInUseStops(t *testing.T) {
	f, _, store := setup(t)
	busy, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	cfg := f.config()
	cfg.Ports = []int{busy.Addr().(*net.TCPAddr).Port}
	_, err = New(store, "acct1", cfg).SignIn(context.Background(), func(string) error {
		t.Fatal("the browser opened without a listener")
		return nil
	})
	if !errors.Is(err, ErrPortInUse) {
		t.Fatalf("err = %v, want ErrPortInUse", err)
	}
}

func TestPortFallsBackToFreePort(t *testing.T) {
	f, _, store := setup(t)
	busy, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	busyPort := busy.Addr().(*net.TCPAddr).Port
	cfg := f.config()
	cfg.Ports = []int{busyPort, 0}
	a := New(store, "acct1", cfg)
	signIn(t, a)
	ru, _ := url.Parse(f.authorize[0].Get("redirect_uri"))
	if ru.Port() == strconv.Itoa(busyPort) {
		t.Fatalf("used the busy port")
	}
	if f.tokenForms[0].Get("redirect_uri") != ru.String() {
		t.Fatalf("exchange redirect_uri differs from authorize")
	}
}

func TestCancelAndTimeoutCloseListener(t *testing.T) {
	f, _, store := setup(t)
	a := New(store, "acct1", f.config())
	p, err := a.Begin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	p.Cancel()
	if _, err := p.Wait(context.Background()); !errors.Is(err, ErrCancelled) {
		t.Fatalf("err = %v, want ErrCancelled", err)
	}
	waitClosed(t, p.RedirectURI)

	ctx, cancel := context.WithCancel(context.Background())
	p2, err := a.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	if _, err := p2.Wait(ctx); !errors.Is(err, ErrCancelled) {
		t.Fatalf("ctx cancel err = %v", err)
	}

	cfg := f.config()
	cfg.Timeout = 50 * time.Millisecond
	_, err = New(store, "acct2", cfg).SignIn(context.Background(), func(string) error { return nil })
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("err = %v, want ErrTimeout", err)
	}
	if st, _ := a.Status(); st.SignedIn {
		t.Fatalf("a cancelled sign-in saved an account")
	}
}

func waitClosed(t *testing.T, redirect string) {
	t.Helper()
	u, _ := url.Parse(redirect)
	for i := 0; i < 100; i++ {
		c, err := net.DialTimeout("tcp4", u.Host, 100*time.Millisecond)
		if err != nil {
			return
		}
		_ = c.Close()
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("listener still open")
}

func TestForgedCallbacksAreIgnored(t *testing.T) {
	f, _, store := setup(t)
	a := New(store, "acct1", f.config())
	p, err := a.Begin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	base := strings.TrimSuffix(p.RedirectURI, "/auth/callback")
	get := func(u string) int {
		resp, err := http.Get(u)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	if c := get(base + "/"); c != 404 {
		t.Errorf("other path = %d, want 404", c)
	}
	if c := get(p.RedirectURI + "?code=x&state=wrong"); c != 400 {
		t.Errorf("state mismatch = %d, want 400", c)
	}
	if c := get(p.RedirectURI + "?error=access_denied&state=wrong"); c != 400 {
		t.Errorf("forged error = %d, want 400", c)
	}
	state, _ := url.Parse(p.URL)
	if c := get(p.RedirectURI + "?state=" + url.QueryEscape(state.Query().Get("state"))); c != 400 {
		t.Errorf("no code = %d, want 400", c)
	}
	// A rebinding page reaches the port under another Host.
	req, _ := http.NewRequest(http.MethodGet, p.RedirectURI+"?code=x&state="+url.QueryEscape(state.Query().Get("state")), nil)
	req.Host = "evil.example.com"
	if resp, err := http.DefaultClient.Do(req); err != nil || resp.StatusCode != 400 {
		t.Errorf("foreign Host accepted")
	} else {
		_ = resp.Body.Close()
	}
	// The real callback still completes.
	_ = browser(t)(p.URL)
	if s, err := p.Wait(context.Background()); err != nil || !s.SignedIn {
		t.Fatalf("real callback: %v", err)
	}
	// After the first valid callback the listener is gone, or refuses anything still in flight.
	if resp, err := http.Get(p.RedirectURI + "?code=again&state=" + url.QueryEscape(state.Query().Get("state"))); err == nil {
		_ = resp.Body.Close()
		if resp.StatusCode == 200 {
			t.Errorf("a second callback was accepted")
		}
	}
}

func TestAccessDeniedShowsProviderMessage(t *testing.T) {
	f, _, store := setup(t)
	f.denyWith = "access_denied"
	_, err := New(store, "acct1", f.config()).SignIn(context.Background(), browser(t))
	var pe *ProviderError
	if !errors.As(err, &pe) || pe.Code != "access_denied" || pe.Message == "" {
		t.Fatalf("err = %v", err)
	}
}

func TestClientIDChecks(t *testing.T) {
	f, _, store := setup(t)
	empty := ""
	f.callbackClientID = &empty
	if _, err := New(store, "acct1", f.config()).SignIn(context.Background(), browser(t)); !errors.Is(err, ErrClientID) {
		t.Fatalf("registration without client_id: %v", err)
	}
	if _, err := store.Get(SecretKey("acct1")); err == nil {
		t.Fatalf("a failed registration saved a record")
	}

	f.callbackClientID = nil
	a := New(store, "acct2", f.config())
	signIn(t, a)
	other := "oaiapp_someone_else"
	f.callbackClientID = &other
	if _, err := a.SignIn(context.Background(), browser(t)); !errors.Is(err, ErrClientID) {
		t.Fatalf("mismatched client_id: %v", err)
	}
	if storedRecord(t, a).ClientID != "oaiapp_fake2" {
		t.Fatalf("the saved client ID changed")
	}
}

func TestIDTokenNonceMismatchFails(t *testing.T) {
	f, _, store := setup(t)
	f.badNonce = true
	if _, err := New(store, "acct1", f.config()).SignIn(context.Background(), browser(t)); !errors.Is(err, ErrIDToken) {
		t.Fatalf("err = %v, want ErrIDToken", err)
	}
	if _, err := store.Get(SecretKey("acct1")); err == nil {
		t.Fatalf("an invalid ID token saved a record")
	}
}

func TestRefreshPermanentFailureNeedsSignIn(t *testing.T) {
	for _, tc := range []struct {
		status int
		code   string
	}{{400, "invalid_grant"}, {400, "refresh_token_reused"}, {401, "unauthorized"}, {400, "refresh_token_expired"}} {
		t.Run(tc.code, func(t *testing.T) {
			f, _, store := setup(t)
			a := New(store, "acct1", f.config())
			signIn(t, a)
			f.refreshStatus, f.refreshErr = tc.status, tc.code
			err := a.Refresh(context.Background())
			if !errors.Is(err, ErrSignInAgain) {
				t.Fatalf("err = %v, want ErrSignInAgain", err)
			}
			if strings.Contains(err.Error(), "refresh-fake") || strings.Contains(err.Error(), "access-fake") {
				t.Fatalf("a token leaked into the error: %v", err)
			}
			if st, _ := a.Status(); !st.NeedsSignIn || st.SignedIn {
				t.Fatalf("status = %+v", st)
			}
			before := f.refreshes
			if _, err := New(store, "acct1", f.config()).Token(context.Background()); !errors.Is(err, ErrSignInAgain) {
				t.Fatalf("after restart: %v", err)
			}
			if _, err := a.Token(context.Background()); !errors.Is(err, ErrSignInAgain) {
				t.Fatalf("token: %v", err)
			}
			if f.refreshes != before {
				t.Fatalf("a permanent failure was retried")
			}
			// Signing in again clears the flag and keeps the client ID.
			f.refreshStatus = 0
			signIn(t, a)
			if rec := storedRecord(t, a); rec.NeedsSignIn || rec.ClientID != "oaiapp_fake1" {
				t.Fatalf("record after sign in again = %+v", rec)
			}
		})
	}
}

func TestRefreshTransientFailureBacksOff(t *testing.T) {
	f, clk, store := setup(t)
	a := New(store, "acct1", f.config())
	signIn(t, a)
	f.refreshStatus, f.refreshErr = 503, "temporarily_unavailable"

	// Inside the 5-minute margin the old token is still served.
	clk.Add(57 * time.Minute)
	if tok, err := a.Token(context.Background()); err != nil || tok == "" {
		t.Fatalf("inside margin: %v", err)
	}
	// Expired: the transient error surfaces, and the backoff stops a retry storm.
	clk.Add(5 * time.Minute)
	if _, err := a.Token(context.Background()); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}
	n := f.refreshes
	for i := 0; i < 5; i++ {
		if _, err := a.Token(context.Background()); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("during backoff: %v", err)
		}
	}
	if f.refreshes != n {
		t.Fatalf("refreshed during backoff")
	}
	if st, _ := a.Status(); st.NeedsSignIn {
		t.Fatalf("a transient failure marked Sign in again")
	}
	clk.Add(maxBackoff)
	f.refreshStatus = 0
	if _, err := a.Token(context.Background()); err != nil {
		t.Fatalf("after backoff: %v", err)
	}
}

func TestConcurrentRefreshIsSerialized(t *testing.T) {
	f, clk, store := setup(t)
	a := New(store, "acct1", f.config())
	signIn(t, a)
	clk.Add(2 * time.Hour)
	gate := make(chan struct{})
	f.refreshGate = gate
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); _, err := a.Token(context.Background()); errs <- err }()
	}
	time.Sleep(50 * time.Millisecond)
	close(gate)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("token: %v", err)
		}
	}
	if f.refreshes != 1 {
		t.Fatalf("refreshes = %d, want 1", f.refreshes)
	}
}

func TestHTTPClientRefreshesOnceAfter401(t *testing.T) {
	f, _, store := setup(t)
	a := New(store, "acct1", f.config())
	signIn(t, a)
	if _, err := a.Token(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.expireAccess()
	body := `{"model":"gpt-fake-1","stream":true,"store":false,"input":[]}`
	resp, err := a.HTTPClient().Post(f.srv.URL+"/v1/responses", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	out, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(out), "gpt-fake-1") {
		t.Fatalf("status %d body %s", resp.StatusCode, out)
	}
	if f.refreshes != 1 || f.apiCalls != 2 {
		t.Fatalf("refreshes=%d apiCalls=%d, want 1 and 2", f.refreshes, f.apiCalls)
	}
}

func TestHTTPClientSendsTokenOnlyToAPIHost(t *testing.T) {
	f, _, store := setup(t)
	a := New(store, "acct1", f.config())
	signIn(t, a)
	_, err := a.HTTPClient().Get("http://example.com/v1/models")
	if err == nil || !strings.Contains(err.Error(), "refusing") {
		t.Fatalf("err = %v", err)
	}
}

func TestSignOutRevokesAndDeletes(t *testing.T) {
	f, _, store := setup(t)
	a := New(store, "acct1", f.config())
	signIn(t, a)
	refresh := storedRecord(t, a).RefreshToken
	if err := a.SignOut(context.Background()); err != nil {
		t.Fatal(err)
	}
	rf := f.revokeForm[0]
	if rf.Get("token") != refresh || rf.Get("token_type_hint") != "refresh_token" || rf.Get("client_id") != "oaiapp_fake1" {
		t.Fatalf("revoke form = %v", rf)
	}
	if _, err := store.Get(SecretKey("acct1")); err == nil {
		t.Fatalf("record survived sign-out")
	}
	if _, err := a.Token(context.Background()); !errors.Is(err, ErrNotSignedIn) {
		t.Fatalf("token after sign-out: %v", err)
	}
	if _, err := store.Get(HostSecretKey); err != nil {
		t.Fatalf("the per-install host key was deleted")
	}
}

func TestSignOutDeletesEvenWhenRevocationFails(t *testing.T) {
	f, _, store := setup(t)
	a := New(store, "acct1", f.config())
	signIn(t, a)
	f.revokeStatus = 503
	err := a.SignOut(context.Background())
	if !errors.Is(err, ErrRevokeUnconfirmed) {
		t.Fatalf("err = %v, want ErrRevokeUnconfirmed", err)
	}
	if len(f.revokeForm) != 3 {
		t.Fatalf("revocation attempts = %d, want 3", len(f.revokeForm))
	}
	if strings.Contains(err.Error(), "refresh-fake") {
		t.Fatalf("a token leaked into the error")
	}
	if _, err := store.Get(SecretKey("acct1")); err == nil {
		t.Fatalf("record survived sign-out")
	}
}

func TestHostIDIsStableThumbprint(t *testing.T) {
	_, _, store := setup(t)
	id1, err := HostID(store)
	if err != nil {
		t.Fatal(err)
	}
	id2, _ := HostID(store)
	if id1 != id2 || !strings.HasPrefix(id1, thumbprintURN) || len(strings.TrimPrefix(id1, thumbprintURN)) != 43 {
		t.Fatalf("host IDs %q %q", id1, id2)
	}
	// RFC 8037 appendix A.3 test vector for an Ed25519 JWK thumbprint.
	pub := []byte{0xd7, 0x5a, 0x98, 0x01, 0x82, 0xb1, 0x0a, 0xb7, 0xd5, 0x4b, 0xfe, 0xd3, 0xc9, 0x64, 0x07, 0x3a,
		0x0e, 0xe1, 0x72, 0xf3, 0xda, 0xa6, 0x23, 0x25, 0xaf, 0x02, 0x1a, 0x68, 0xf7, 0x07, 0x51, 0x1a}
	if got := thumbprintID(pub); got != thumbprintURN+"kPrK_qmxVWaYVA9wwBF6Iuo3vVzz7TxHCTwXBygrS4k" {
		t.Fatalf("thumbprint = %s", got)
	}
}

func TestNewSignInCancelsUnfinishedAttempt(t *testing.T) {
	f, _, store := setup(t)
	a := New(store, "acct1", f.config())
	p1, err := a.Begin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	signIn(t, a)
	if _, err := p1.Wait(context.Background()); !errors.Is(err, ErrCancelled) {
		t.Fatalf("first attempt: %v", err)
	}
}
