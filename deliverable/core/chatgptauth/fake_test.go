package chatgptauth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"most/core/secrets"
)

// fakeAS is a fake OpenAI issuer and API following developers.openai.com/siwc. Every token it
// issues is synthetic.
type fakeAS struct {
	t   *testing.T
	srv *httptest.Server
	now func() time.Time

	mu         sync.Mutex
	nextClient int
	nextTok    int
	codes      map[string]codeGrant
	refresh    map[string]refreshGrant
	access     map[string]bool
	authorize  []url.Values
	tokenForms []url.Values
	revokeForm []url.Values
	refreshes  int
	apiCalls   int

	// Knobs.
	refreshStatus    int    // non-zero: refresh fails with this status
	refreshErr       string // and this OAuth error code
	revokeStatus     int    // non-zero: revocation fails with this status
	callbackClientID *string
	denyWith         string
	badNonce         bool
	refreshGate      chan struct{} // when set, refresh waits on it
}

type codeGrant struct{ client, challenge, redirect, nonce string }
type refreshGrant struct {
	client string
	used   bool
}

func newFakeAS(t *testing.T, now func() time.Time) *fakeAS {
	f := &fakeAS{t: t, now: now, codes: map[string]codeGrant{}, refresh: map[string]refreshGrant{},
		access: map[string]bool{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/accounts/authorize", f.handleAuthorize)
	mux.HandleFunc("/api/accounts/oauth/token", f.handleToken)
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"issuer": f.srv.URL, "revocation_endpoint": f.srv.URL + "/oauth/revoke"})
	})
	mux.HandleFunc("/oauth/revoke", f.handleRevoke)
	mux.HandleFunc("/v1/models", f.handleModels)
	mux.HandleFunc("/v1/responses", f.handleResponses)
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeAS) config() Config {
	return Config{Issuer: f.srv.URL, APIBase: f.srv.URL + "/v1", Ports: []int{0},
		Timeout: 5 * time.Second, HTTPClient: f.srv.Client(), Now: f.now,
		sleep: func(context.Context, time.Duration) error { return nil }}
}

func (f *fakeAS) token(prefix string) string {
	f.nextTok++
	return fmt.Sprintf("%s-fake-%d", prefix, f.nextTok)
}

func (f *fakeAS) idToken(client, nonce string) string {
	claims, _ := json.Marshal(map[string]any{"iss": f.srv.URL, "aud": client, "nonce": nonce,
		"exp": f.now().Add(time.Hour).Unix(), "email": "alice@example.com",
		"https://api.openai.com/auth": map[string]any{"chatgpt_plan_type": "plus"}})
	enc := base64.RawURLEncoding.EncodeToString
	return enc([]byte(`{"alg":"RS256"}`)) + "." + enc(claims) + ".c2ln"
}

func (f *fakeAS) handleAuthorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f.mu.Lock()
	f.authorize = append(f.authorize, q)
	redirect := q.Get("redirect_uri")
	back := url.Values{"state": {q.Get("state")}}
	if f.denyWith != "" {
		back.Set("error", f.denyWith)
		back.Set("error_description", "The user denied the request.")
		f.mu.Unlock()
		http.Redirect(w, r, redirect+"?"+back.Encode(), http.StatusFound)
		return
	}
	client := q.Get("client_id")
	if client == dynamicClientID {
		f.nextClient++
		client = fmt.Sprintf("oaiapp_fake%d", f.nextClient)
	}
	code := f.token("code")
	nonce := q.Get("nonce")
	if f.badNonce {
		nonce = "other"
	}
	f.codes[code] = codeGrant{client: client, challenge: q.Get("code_challenge"), redirect: redirect, nonce: nonce}
	cb := client
	if f.callbackClientID != nil {
		cb = *f.callbackClientID
	}
	f.mu.Unlock()
	back.Set("code", code)
	if cb != "" {
		back.Set("client_id", cb)
	}
	http.Redirect(w, r, redirect+"?"+back.Encode(), http.StatusFound)
}

func oauthErr(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": code, "error_description": "fake " + code})
}

func (f *fakeAS) handleToken(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Content-Type") != "application/x-www-form-urlencoded" {
		oauthErr(w, 400, "invalid_request")
		return
	}
	_ = r.ParseForm()
	form := r.PostForm
	if gate := f.refreshGate; gate != nil && form.Get("grant_type") == "refresh_token" {
		<-gate
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tokenForms = append(f.tokenForms, form)
	if form.Get("resource") != DefaultResource {
		oauthErr(w, 400, "invalid_target")
		return
	}
	var client, nonce string
	switch form.Get("grant_type") {
	case "authorization_code":
		g, ok := f.codes[form.Get("code")]
		delete(f.codes, form.Get("code"))
		sum := sha256.Sum256([]byte(form.Get("code_verifier")))
		if !ok || g.client != form.Get("client_id") || g.redirect != form.Get("redirect_uri") ||
			base64.RawURLEncoding.EncodeToString(sum[:]) != g.challenge {
			oauthErr(w, 400, "invalid_grant")
			return
		}
		client, nonce = g.client, g.nonce
	case "refresh_token":
		f.refreshes++
		if f.refreshStatus != 0 {
			oauthErr(w, f.refreshStatus, f.refreshErr)
			return
		}
		if form.Get("scope") != "" {
			oauthErr(w, 400, "invalid_scope")
			return
		}
		g, ok := f.refresh[form.Get("refresh_token")]
		if !ok || g.client != form.Get("client_id") {
			oauthErr(w, 400, "invalid_grant")
			return
		}
		if g.used {
			oauthErr(w, 400, "refresh_token_reused")
			return
		}
		g.used = true
		f.refresh[form.Get("refresh_token")] = g
		client = g.client
	default:
		oauthErr(w, 400, "unsupported_grant_type")
		return
	}
	access, refresh := f.token("access"), f.token("refresh")
	f.access[access] = true
	f.refresh[refresh] = refreshGrant{client: client}
	resp := map[string]any{"access_token": access, "refresh_token": refresh, "token_type": "Bearer",
		"expires_in": 3600, "scope": scopes}
	if nonce != "" {
		resp["id_token"] = f.idToken(client, nonce)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

func (f *fakeAS) handleRevoke(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	f.mu.Lock()
	defer f.mu.Unlock()
	f.revokeForm = append(f.revokeForm, r.PostForm)
	if f.revokeStatus != 0 {
		w.WriteHeader(f.revokeStatus)
		return
	}
	delete(f.refresh, r.PostForm.Get("token"))
}

func (f *fakeAS) authorized(r *http.Request) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.apiCalls++
	tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	return ok && f.access[tok]
}

func (f *fakeAS) handleModels(w http.ResponseWriter, r *http.Request) {
	if !f.authorized(r) {
		w.WriteHeader(401)
		_, _ = w.Write([]byte(`{"detail":"Unauthorized"}`))
		return
	}
	_, _ = w.Write([]byte(`{"models":[{"slug":"gpt-fake-1","display_name":"Fake One","visibility":"list"},` +
		`{"slug":"gpt-fake-hidden","display_name":"Hidden","visibility":"hide"},{"slug":"gpt-fake-2","visibility":"list"}]}`))
}

func (f *fakeAS) handleResponses(w http.ResponseWriter, r *http.Request) {
	if !f.authorized(r) {
		w.WriteHeader(401)
		_, _ = w.Write([]byte(`{"error":{"code":"invalid_api_key","message":"bad token"}}`))
		return
	}
	body, _ := io.ReadAll(r.Body)
	w.Header().Set("Content-Type", "text/event-stream")
	_, _ = fmt.Fprintf(w, "data: {\"type\":\"response.completed\",\"echo\":%q}\n\n", body)
}

// expireAccess makes every issued access token invalid at the API.
func (f *fakeAS) expireAccess() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.access = map[string]bool{}
}

// browser follows the authorize URL to the loopback callback like a system browser.
func browser(t *testing.T) func(string) error {
	return func(u string) error {
		go func() {
			resp, err := http.Get(u)
			if err == nil {
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
			}
		}()
		return nil
	}
}

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) Add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func setup(t *testing.T) (*fakeAS, *clock, *secrets.Memory) {
	c := &clock{t: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)}
	return newFakeAS(t, c.Now), c, secrets.NewMemory()
}
