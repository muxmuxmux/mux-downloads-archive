package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"most/core/chatgptauth"
)

// fakeChatGPTIssuer is a minimal Sign in with ChatGPT issuer with synthetic tokens: it registers
// one client, redeems codes and revokes. The full protocol is tested in chatgptauth.
func fakeChatGPTIssuer(t *testing.T) (*httptest.Server, *[]string) {
	var revoked []string
	var srv *httptest.Server
	nonces := map[string]string{}
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/accounts/authorize":
			q := r.URL.Query()
			nonces["code-fake-1"] = q.Get("nonce")
			back := url.Values{"code": {"code-fake-1"}, "state": {q.Get("state")}, "client_id": {"oaiapp_fakeapi"}}
			http.Redirect(w, r, q.Get("redirect_uri")+"?"+back.Encode(), http.StatusFound)
		case "/api/accounts/oauth/token":
			_ = r.ParseForm()
			claims, _ := json.Marshal(map[string]any{"iss": srv.URL, "aud": "oaiapp_fakeapi",
				"nonce": nonces[r.PostForm.Get("code")], "exp": time.Now().Add(time.Hour).Unix(), "email": "alice@example.com"})
			idTok := "e30." + base64.RawURLEncoding.EncodeToString(claims) + ".c2ln"
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "access-fake-api", "refresh_token": "refresh-fake-api",
				"id_token": idTok, "expires_in": 3600})
		case "/.well-known/openid-configuration":
			_ = json.NewEncoder(w).Encode(map[string]string{"revocation_endpoint": srv.URL + "/revoke"})
		case "/revoke":
			_ = r.ParseForm()
			revoked = append(revoked, r.PostForm.Get("token"))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &revoked
}

func TestChatGPTSignInAPI(t *testing.T) {
	srv, revoked := fakeChatGPTIssuer(t)
	testChatGPT = &chatgptauth.Config{Issuer: srv.URL, APIBase: srv.URL + "/v1", Ports: []int{0},
		Timeout: 10 * time.Second, HTTPClient: srv.Client()}
	t.Cleanup(func() { testChatGPT = nil })
	c, events := newBareCore(t)
	acct := map[string]any{"account_id": "muxai:0123456789abcdef"}
	var readyID, readyLabel string
	prevReady := chatgptAccountReady
	chatgptAccountReady = func(_ *Core, _ context.Context, id, label string) error { readyID, readyLabel = id, label; return nil }
	t.Cleanup(func() { chatgptAccountReady = prevReady })

	var st struct {
		SignedIn bool `json:"signed_in"`
		Pending  bool `json:"pending"`
	}
	_ = json.Unmarshal(call(t, c, "muxai.chatgpt.status", acct), &st)
	if st.SignedIn || st.Pending {
		t.Fatalf("fresh status = %+v", st)
	}

	// A cancelled attempt reports cancelled, and a new begin replaces an unfinished one.
	call(t, c, "muxai.chatgpt.begin", acct)
	call(t, c, "muxai.chatgpt.cancel", acct)
	var begun struct {
		AuthorizeURL string `json:"authorize_url"`
		RedirectURI  string `json:"redirect_uri"`
	}
	if err := json.Unmarshal(call(t, c, "muxai.chatgpt.begin", acct), &begun); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(begun.AuthorizeURL, srv.URL+"/api/accounts/authorize?") ||
		!strings.HasPrefix(begun.RedirectURI, "http://127.0.0.1:") {
		t.Fatalf("begin = %+v", begun)
	}
	go func() {
		if resp, err := http.Get(begun.AuthorizeURL); err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
		}
	}()
	raw := call(t, c, "muxai.chatgpt.wait", acct)
	var out chatgptOutcome
	_ = json.Unmarshal(raw, &out)
	if out.Outcome != "signed_in" || out.Email != "alice@example.com" {
		t.Fatalf("wait = %s", raw)
	}
	if readyID != "muxai:0123456789abcdef" || readyLabel != "alice@example.com" {
		t.Fatalf("account ready hook got %q %q", readyID, readyLabel)
	}
	_ = json.Unmarshal(call(t, c, "muxai.chatgpt.status", acct), &st)
	if !st.SignedIn {
		t.Fatalf("status after sign-in = %+v", st)
	}
	a, err := c.chatgptAccount("muxai:0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	if tok, err := a.Token(c.ctx); err != nil || tok != "access-fake-api" {
		t.Fatalf("engine token: %v", err)
	}

	var so struct {
		Revoked bool `json:"revoked"`
	}
	_ = json.Unmarshal(call(t, c, "muxai.chatgpt.sign_out", acct), &so)
	if !so.Revoked || len(*revoked) != 1 || (*revoked)[0] != "refresh-fake-api" {
		t.Fatalf("sign-out revoked=%v calls=%v", so.Revoked, *revoked)
	}
	_ = json.Unmarshal(call(t, c, "muxai.chatgpt.status", acct), &st)
	if st.SignedIn {
		t.Fatalf("still signed in after sign-out")
	}

	for _, e := range events() {
		b, _ := json.Marshal(e)
		if strings.Contains(string(b), "fake-api\"") && strings.Contains(string(b), "access-") {
			t.Fatalf("an event carried a token: %s", b)
		}
	}
	changed := 0
	for _, e := range events() {
		if e["type"] == "muxai.chatgpt.changed" {
			changed++
		}
	}
	if changed == 0 {
		t.Fatalf("no muxai.chatgpt.changed event")
	}
}

func TestChatGPTSignInAPIRejectsBadAccountID(t *testing.T) {
	c, _ := newBareCore(t)
	raw, _ := json.Marshal(map[string]any{"method": "muxai.chatgpt.begin", "params": map[string]any{"account_id": "../x"}})
	var resp struct {
		OK bool `json:"ok"`
	}
	_ = json.Unmarshal(c.Call(raw), &resp)
	if resp.OK {
		t.Fatalf("an invalid account_id was accepted")
	}
}

// TestChatGPTProviderLifecycle signs in through a mux assistant-minted provider ID, then checks that the
// provider is added, inference gets the account, and muxai.remove revokes the sign-in.
func TestChatGPTProviderLifecycle(t *testing.T) {
	srv, revoked := fakeChatGPTIssuer(t)
	testChatGPT = &chatgptauth.Config{Issuer: srv.URL, APIBase: srv.URL + "/v1", Ports: []int{0},
		Timeout: 10 * time.Second, HTTPClient: srv.Client()}
	t.Cleanup(func() { testChatGPT = nil })
	c, _ := newBareCore(t)

	var minted struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(call(t, c, "muxai.new_chatgpt", map[string]any{}), &minted)
	acct := map[string]any{"account_id": minted.ID}
	if c.muxai.chatgpt(minted.ID) != nil {
		t.Fatalf("inference got an account before sign-in")
	}
	var begun struct {
		AuthorizeURL string `json:"authorize_url"`
	}
	_ = json.Unmarshal(call(t, c, "muxai.chatgpt.begin", acct), &begun)
	go func() {
		if resp, err := http.Get(begun.AuthorizeURL); err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
		}
	}()
	var out chatgptOutcome
	_ = json.Unmarshal(call(t, c, "muxai.chatgpt.wait", acct), &out)
	if out.Outcome != "signed_in" {
		t.Fatalf("wait = %+v", out)
	}
	ps, _ := c.muxAIProviders()
	if len(ps) != 1 || ps[0].ID != minted.ID || ps[0].Kind != "chatgpt" || !ps[0].Ready || ps[0].Label != "alice@example.com" {
		t.Fatalf("providers = %+v", ps)
	}
	if c.muxai.chatgpt(minted.ID) == nil {
		t.Fatalf("inference did not get the signed-in account")
	}

	call(t, c, "muxai.remove", map[string]any{"id": minted.ID})
	if len(*revoked) != 1 {
		t.Fatalf("remove did not revoke: %v", *revoked)
	}
	if c.muxai.chatgpt(minted.ID) != nil {
		t.Fatalf("inference still has the account after remove")
	}
	if ps, _ := c.muxAIProviders(); len(ps) != 0 {
		t.Fatalf("provider survived remove: %+v", ps)
	}
}
