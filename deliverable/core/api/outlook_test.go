package api

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"most/core/sources/gmail/gmailtest"
	"most/core/sources/outlook"
)

// TestOutlookOAuthLogin signs in through the generic login API against a fake identity platform
// and a fake Outlook IMAP server (email.md, Outlook, Login), then checks that the account syncs, the
// tokens stay out of the database and the log, and the account comes back after a restart.
func TestOutlookOAuthLogin(t *testing.T) {
	const addr, clientID = "alice.test@outlook.com", "11111111-2222-3333-4444-555555555555"
	const code, refresh1, refresh2 = "auth-code-123", "refresh-token-AAA", "refresh-token-BBB"
	// The core points TMPDIR and HOME into its data directory; restore them for later tests.
	t.Setenv("TMPDIR", os.Getenv("TMPDIR"))
	t.Setenv("HOME", os.Getenv("HOME"))
	f := gmailtest.NewOutlook(t, addr, "access-1")
	f.Add(&gmailtest.Msg{Raw: []byte("From: Bob <bob@example.com>\r\nTo: " + addr +
		"\r\nSubject: Board games\r\nMessage-ID: <g1@example.com>\r\nDate: Mon, 16 Nov 2026 10:00:00 +0000\r\n\r\nFriday at 7?\r\n")})

	var mu sync.Mutex
	var forms []url.Values
	idTok := "x." + base64.RawURLEncoding.EncodeToString([]byte(`{"tid":"`+outlook.PersonalTenant+`","preferred_username":"`+addr+`"}`)) + ".y"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		mu.Lock()
		forms = append(forms, r.PostForm)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.PostForm.Get("grant_type") == "authorization_code" && r.PostForm.Get("code") == code:
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "access-1", "refresh_token": refresh1, "expires_in": 3600, "id_token": idTok})
		case r.PostForm.Get("grant_type") == "refresh_token" && r.PostForm.Get("refresh_token") == refresh1:
			f.SetToken("access-2")
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "access-2", "refresh_token": refresh2, "expires_in": 3600})
		default:
			w.WriteHeader(400)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "invalid_grant", "error_description": "AADSTS70008: expired"})
		}
	}))
	t.Cleanup(srv.Close)
	testOutlook.login, testOutlook.imap, testOutlook.smtp, testOutlook.plain = srv.URL, f.Addr(), "127.0.0.1:1", true
	t.Cleanup(func() { testOutlook.login, testOutlook.imap, testOutlook.smtp, testOutlook.plain = "", "", "", false })

	dir := t.TempDir()
	start := func() *Core {
		core, err := New(Config{DataDir: dir, LogLevel: "debug", Networks: []string{"none"}})
		if err != nil {
			t.Fatal(err)
		}
		return core
	}
	core := start()
	nets, _ := json.Marshal(core.outlookNetworkInfo())
	if !strings.Contains(string(nets), `"id":"outlook"`) || !strings.Contains(string(nets), "oauth") {
		t.Fatalf("Outlook is not offered: %s", nets)
	}

	resp, err := core.loginStart("outlook", "oauth")
	if err != nil {
		t.Fatal(err)
	}
	if resp.Step.StepID != "most.outlook.client" || !strings.Contains(resp.Step.Instructions, "outlook-setup.md") {
		t.Fatalf("first step: %+v", resp.Step)
	}
	// Without a client ID of the user's own registration nothing goes to Microsoft.
	resp, err = core.loginSubmit(resp.LoginID, "most.outlook.client", map[string]string{"email": addr, "client_id": "not-a-guid"})
	if err != nil || resp.Step.StepID != "most.outlook.client" || !strings.Contains(resp.Step.Instructions, "GUID") {
		t.Fatalf("a bad client ID must ask again: %+v %v", resp, err)
	}
	resp, err = core.loginSubmit(resp.LoginID, "most.outlook.client", map[string]string{"email": addr, "client_id": clientID})
	if err != nil || resp.Step.StepID != "most.outlook.signin" || resp.Step.CookiesParams == nil {
		t.Fatalf("sign-in step: %+v %v", resp, err)
	}
	mu.Lock()
	if len(forms) != 0 {
		t.Fatal("the token endpoint was called before the sign-in")
	}
	mu.Unlock()
	cp := resp.Step.CookiesParams
	u, _ := url.Parse(cp.URL)
	state := u.Query().Get("state")
	if !strings.HasPrefix(cp.URL, srv.URL+"/common/oauth2/v2.0/authorize?") || u.Query().Get("client_id") != clientID || state == "" ||
		u.Query().Get("login_hint") != addr || cp.ExtractJS == "" || cp.WaitForURLPattern == "" {
		t.Fatalf("sign-in page: %+v", cp)
	}

	// A result whose state is not this sign-in's is refused and starts over.
	resp, err = core.loginSubmit(resp.LoginID, "most.outlook.signin", map[string]string{"code": code, "state": "forged"})
	if err != nil || resp.Step.StepID != "most.outlook.client" || !strings.Contains(resp.Step.Instructions, "did not come back") {
		t.Fatalf("forged state: %+v %v", resp, err)
	}
	// Declining on Microsoft's page explains and starts over.
	resp, _ = core.loginSubmit(resp.LoginID, "most.outlook.client", map[string]string{"email": addr, "client_id": clientID})
	resp, err = core.loginSubmit(resp.LoginID, "most.outlook.signin", map[string]string{"code": "error", "error": "access_denied", "error_description": "The user declined."})
	if err != nil || resp.Step.StepID != "most.outlook.client" || !strings.Contains(resp.Step.Instructions, "access_denied") {
		t.Fatalf("declined: %+v %v", resp, err)
	}
	// The saved client ID is offered again.
	if fields := resp.Step.UserInputParams.Fields; fields[1].DefaultValue != clientID {
		t.Fatalf("client ID not kept: %+v", fields)
	}
	resp, _ = core.loginSubmit(resp.LoginID, "most.outlook.client", map[string]string{"email": addr, "client_id": clientID})
	u, _ = url.Parse(resp.Step.CookiesParams.URL)
	resp, err = core.loginSubmit(resp.LoginID, "most.outlook.signin", map[string]string{"code": code, "state": u.Query().Get("state")})
	if err != nil || !resp.Done {
		t.Fatalf("sign-in did not complete: %+v %v", resp, err)
	}
	mu.Lock()
	redeem := forms[len(forms)-1]
	mu.Unlock()
	if redeem.Get("code_verifier") == "" || redeem.Get("client_id") != clientID || redeem.Get("client_secret") != "" {
		t.Fatalf("redeem: %v", redeem)
	}

	accountID := outlook.AccountID(addr)
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		var n int
		_ = core.Store.DB.QueryRow(`SELECT COUNT(*) FROM most_item WHERE kind = 'email' AND account_id = ?`, accountID).Scan(&n)
		if n == 1 {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	var title string
	_ = core.Store.DB.QueryRow(`SELECT c.title FROM most_conversation c WHERE c.account_id = ? AND c.kind = 'email_thread'`, accountID).Scan(&title)
	if title != "Board games" {
		t.Fatalf("the Outlook thread did not sync: %q", title)
	}
	labels, _, err := core.handleEmail("email.labels", json.RawMessage(fmt.Sprintf(`{"account_id":%q}`, accountID)))
	if raw, _ := json.Marshal(labels); err != nil || strings.Contains(string(raw), `"label"`) || !strings.Contains(string(raw), `"archive"`) {
		t.Fatalf("Outlook actions: %s %v", raw, err)
	}
	if got := core.connectedGmail(); len(got) != 1 || got[0].ID != accountID {
		t.Fatalf("Outlook is not a sending account: %+v", got)
	}
	core.Shutdown()

	for _, name := range []string{"most.db", "most.db-wal", "settings.json", filepath.Join("logs", "most.log")} {
		data, err := os.ReadFile(filepath.Join(dir, name))
		for _, secret := range []string{refresh1, "access-1", code} {
			if err == nil && bytes.Contains(data, []byte(secret)) {
				t.Fatalf("%q leaked into %s", secret, name)
			}
		}
	}
	if data, err := os.ReadFile(filepath.Join(dir, "secrets.json")); err != nil || !bytes.Contains(data, []byte(refresh1)) {
		t.Fatalf("the refresh token is not in the secret store: %v", err)
	}

	// After a restart the account renews its access token from the stored refresh token, and the
	// rotated refresh token replaces it.
	core = start()
	defer core.Shutdown()
	deadline = time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if auths := f.Auths(); len(auths) > 0 && auths[len(auths)-1] == "access-2" {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if auths := f.Auths(); auths[len(auths)-1] != "access-2" {
		t.Fatalf("the account did not reconnect with a renewed token: %v", auths)
	}
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if v, _ := core.secrets.Get(outlookRefreshKey(accountID)); v == refresh2 {
			return
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatal("the rotated refresh token was not saved")
}
