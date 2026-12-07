package mcpserver

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	_ "go.mau.fi/util/dbutil/litestream"

	tb "most/core/toolbroker"
)

type memSecrets struct{ m map[string]string }

func (m *memSecrets) Get(k string) (string, error) { return m.m[k], nil }
func (m *memSecrets) Put(k, v string) error        { m.m[k] = v; return nil }
func (m *memSecrets) Delete(k string) error        { delete(m.m, k); return nil }
func (m *memSecrets) Dump() string {
	var b strings.Builder
	for k, v := range m.m {
		b.WriteString(k + "=" + v + "\n")
	}
	return b.String()
}

type env struct {
	t    *testing.T
	s    *Server
	b    *tb.Broker
	sec  *memSecrets
	cfg  Config
	h    http.Handler
	sent []string
}

var readGrant = tb.Grant{Profiles: []string{"global"}, AllAccounts: true, Scopes: []tb.Scope{tb.ScopeChats, tb.ScopeChatSend}}

func newEnv(t *testing.T) *env {
	t.Helper()
	ctx := context.Background()
	e := &env{t: t, sec: &memSecrets{m: map[string]string{}}}
	audit := tb.NewMemoryAudit()
	e.b = tb.New(tb.Options{Audit: audit, AutoBlock: func(_ tb.Source, _ tb.Group, review *tb.Review) string {
		if review.Summary == "Safety review" {
			return "Synthetic network restriction"
		}
		return ""
	}, Observer: func(a tb.Activity) {
		if e.s != nil {
			e.s.Observe(a)
		}
	}})
	e.b.MustRegister(tb.RegistryMux, tb.Tool{Name: "mux.search_chats", Group: tb.GroupRead, Description: "chats", Scopes: []tb.Scope{tb.ScopeChats},
		Annotations: tb.Annotations{ReadOnly: true},
		Run: func(ctx context.Context, c *tb.Call) (*tb.Result, error) {
			r := &tb.Result{Records: []tb.Record{{Trust: tb.TrustUntrusted, Kind: "chat", Subject: "Alice"}}}
			return r, r.SetData(map[string]any{"chats": []string{"1"}})
		}})
	e.b.MustRegister(tb.RegistryMux, tb.Tool{Name: "mux.send_message", Group: tb.GroupSend, Description: "send", Approval: tb.ApprovalAlways,
		Scopes: []tb.Scope{tb.ScopeChatSend},
		Prepare: func(ctx context.Context, c *tb.Call) (*tb.Review, error) {
			summary := "Send to Alice"
			if strings.Contains(string(c.Args), `"body":"restricted"`) {
				summary = "Safety review"
			}
			return &tb.Review{Summary: summary, Detail: json.RawMessage(`{"to":"Alice","api_key":"zzz"}`)}, nil
		},
		Execute: func(ctx context.Context, c *tb.Call, r *tb.Review) (*tb.Result, error) {
			e.sent = append(e.sent, string(c.Args))
			return &tb.Result{}, nil
		}})
	e.b.MustRegister(tb.RegistryPhone, tb.Tool{Name: "phone.battery.get", Description: "battery", Profile: tb.ProfileNone,
		Interactive: true, Run: func(ctx context.Context, c *tb.Call) (*tb.Result, error) { return &tb.Result{}, nil }})
	db, err := OpenDB(ctx, "sqlite3-fk-wal", filepath.Join(t.TempDir(), "mcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	e.s, err = New(ctx, Options{Broker: e.b, DB: db, Secrets: e.sec, Audit: audit})
	if err != nil {
		t.Fatal(err)
	}
	e.cfg = Config{Enabled: true, Availability: "foreground"}
	e.h = e.s.handler(e.cfg)
	return e
}

func (e *env) do(method, path, auth string, body any, hdr ...string) *httptest.ResponseRecorder {
	var rd io.Reader
	switch b := body.(type) {
	case nil:
	case string:
		rd = strings.NewReader(b)
	default:
		raw, _ := json.Marshal(b)
		rd = bytes.NewReader(raw)
	}
	r := httptest.NewRequest(method, "https://127.0.0.1:47630"+path, rd)
	r.Host = "127.0.0.1:47630"
	r.RemoteAddr = "127.0.0.1:50000"
	if auth != "" {
		r.Header.Set("Authorization", "Bearer "+auth)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		r.Header.Set(hdr[i], hdr[i+1])
	}
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, r)
	return w
}

func rpc(id int, method string, params any) map[string]any {
	return map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}
}

func (e *env) rpcOK(auth, sid, method string, params any) (map[string]any, string) {
	e.t.Helper()
	var hdr []string
	if sid != "" {
		hdr = []string{"Mcp-Session-Id", sid}
	}
	w := e.do("POST", "/mcp", auth, rpc(1, method, params), hdr...)
	if w.Code != 200 {
		e.t.Fatalf("%s: %d %s", method, w.Code, w.Body)
	}
	var resp map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &resp)
	if resp["error"] != nil {
		e.t.Fatalf("%s: %v", method, resp["error"])
	}
	res, _ := resp["result"].(map[string]any)
	return res, w.Header().Get("Mcp-Session-Id")
}

func (e *env) addClient(g tb.Grant) (*Client, string) {
	e.t.Helper()
	c, cred, err := e.s.AddClient(context.Background(), AddClientRequest{Name: "Laptop agent", Grant: g})
	if err != nil {
		e.t.Fatal(err)
	}
	return c, cred
}

func TestUnauthenticatedGetsResourceMetadataChallenge(t *testing.T) {
	e := newEnv(t)
	w := e.do("POST", "/mcp", "", rpc(1, "initialize", map[string]any{}))
	if w.Code != 401 || !strings.Contains(w.Header().Get("WWW-Authenticate"), "/.well-known/oauth-protected-resource") {
		t.Fatalf("%d %q", w.Code, w.Header().Get("WWW-Authenticate"))
	}
	for _, bad := range []string{"mux_x_y", "mux_" + strings.Repeat("a", 18) + "_nope", "muxat_abc_def", "garbage"} {
		if w := e.do("POST", "/mcp", bad, rpc(1, "ping", nil)); w.Code != 401 {
			t.Fatalf("%q: %d", bad, w.Code)
		}
	}
}

func TestHostAndOriginChecks(t *testing.T) {
	e := newEnv(t)
	_, cred := e.addClient(readGrant)
	r := httptest.NewRequest("POST", "https://evil.example/mcp", strings.NewReader(`{}`))
	r.Host = "evil.example"
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, r)
	if w.Code != http.StatusMisdirectedRequest {
		t.Fatalf("foreign host = %d", w.Code)
	}
	if w := e.do("POST", "/mcp", cred, rpc(1, "ping", nil), "Origin", "https://evil.example"); w.Code != 403 {
		t.Fatalf("browser origin = %d", w.Code)
	}
}

func TestBearerClientLifecycle(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	c, cred := e.addClient(readGrant)
	if strings.Contains(e.sec.Dump(), cred) {
		t.Fatal("credential stored in plain text")
	}
	init, sid := e.rpcOK(cred, "", "initialize", map[string]any{"protocolVersion": "2025-06-18"})
	if init["protocolVersion"] != "2025-06-18" || !strings.Contains(init["instructions"].(string), Instructions) || sid == "" {
		t.Fatalf("initialize = %v sid=%q", init, sid)
	}
	list, _ := e.rpcOK(cred, sid, "tools/list", nil)
	raw, _ := json.Marshal(list)
	if !strings.Contains(string(raw), `"mux_search_chats"`) || strings.Contains(string(raw), "phone") {
		t.Fatalf("tools = %s", raw)
	}
	call, _ := e.rpcOK(cred, sid, "tools/call", map[string]any{"name": "mux_search_chats", "arguments": map[string]any{"profile_id": "global"}})
	if call["isError"] != false || call["structuredContent"] == nil {
		t.Fatalf("call = %v", call)
	}
	// Device tools are not reachable by any name.
	for _, n := range []string{"phone.battery.get", "phone_battery.get", "mux_../phone.battery.get"} {
		res, _ := e.rpcOK(cred, sid, "tools/call", map[string]any{"name": n})
		if res["isError"] != true {
			t.Fatalf("%s reachable: %v", n, res)
		}
	}
	entries, _ := e.s.Activity(ctx, c.ID, 0, 50)
	kinds := map[string]bool{}
	for _, en := range entries {
		kinds[en.Kind] = true
	}
	if !kinds["connected"] || !kinds["request"] || !kinds["response"] {
		t.Fatalf("activity kinds = %v", kinds)
	}

	// Rotation: the old credential stops working, the new one works, the chat is kept.
	cred2, err := e.s.RotateClient(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if w := e.do("POST", "/mcp", cred, rpc(1, "ping", nil)); w.Code != 401 {
		t.Fatalf("old credential after rotate = %d", w.Code)
	}
	e.rpcOK(cred2, "", "ping", nil)
	if after, _ := e.s.Activity(ctx, c.ID, 0, 50); len(after) < len(entries) {
		t.Fatal("rotation lost the chat")
	}
	// Revocation.
	if err := e.s.RevokeClient(ctx, c.ID); err != nil {
		t.Fatal(err)
	}
	if w := e.do("POST", "/mcp", cred2, rpc(1, "ping", nil)); w.Code != 401 {
		t.Fatalf("revoked = %d", w.Code)
	}
}

func TestGrantEditTakesEffectImmediately(t *testing.T) {
	e := newEnv(t)
	c, cred := e.addClient(readGrant)
	_, sid := e.rpcOK(cred, "", "initialize", map[string]any{})
	narrow := tb.Grant{Profiles: []string{"global"}, AllAccounts: true}
	if _, err := e.s.UpdateClient(context.Background(), UpdateClientRequest{ID: c.ID, Grant: &narrow}); err != nil {
		t.Fatal(err)
	}
	// The MCP session ended with the grant change; a reinitialized session sees the new catalog.
	if w := e.do("POST", "/mcp", cred, rpc(1, "tools/list", nil), "Mcp-Session-Id", sid); w.Code != 404 {
		t.Fatalf("old session = %d", w.Code)
	}
	list, _ := e.rpcOK(cred, "", "tools/list", nil)
	raw, _ := json.Marshal(list)
	if strings.Contains(string(raw), "mux_search_chats") {
		t.Fatalf("revoked scope still listed: %s", raw)
	}
	if _, err := e.s.UpdateClient(context.Background(), UpdateClientRequest{ID: c.ID,
		Grant: &tb.Grant{Scopes: []tb.Scope{"phone.battery"}}}); err == nil {
		t.Fatal("device scope granted to an MCP client")
	}
}

func TestOAuthAuthorizationCodeWithPKCE(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	w := e.do("GET", "/.well-known/oauth-authorization-server", "", nil)
	var meta map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &meta)
	if meta["code_challenge_methods_supported"] == nil || !strings.HasSuffix(meta["token_endpoint"].(string), "/token") {
		t.Fatalf("metadata = %v", meta)
	}
	redirect := "http://127.0.0.1:33418/callback"
	w = e.do("POST", "/register", "", map[string]any{"client_name": "Desk client", "redirect_uris": []string{redirect}})
	var reg map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &reg)
	appID, _ := reg["client_id"].(string)
	if w.Code != 201 || appID == "" {
		t.Fatalf("register = %d %s", w.Code, w.Body)
	}
	if w := e.do("POST", "/register", "", map[string]any{"redirect_uris": []string{"javascript:alert(1)"}}); w.Code != 400 {
		t.Fatalf("bad redirect accepted: %d", w.Code)
	}
	verifierStr := strings.Repeat("v", 50)
	sum := sha256.Sum256([]byte(verifierStr))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	q := url.Values{"response_type": {"code"}, "client_id": {appID}, "redirect_uri": {redirect},
		"code_challenge": {challenge}, "code_challenge_method": {"S256"}, "state": {"xyz"}}
	if w := e.do("GET", "/authorize?"+q.Encode()+"&x=1", "", nil); w.Code != 200 {
		t.Fatalf("authorize = %d", w.Code)
	}
	bad := url.Values{"response_type": {"code"}, "client_id": {appID}, "redirect_uri": {"https://evil.example/cb"},
		"code_challenge": {challenge}, "code_challenge_method": {"S256"}}
	if w := e.do("GET", "/authorize?"+bad.Encode(), "", nil); w.Code != 400 {
		t.Fatalf("unregistered redirect = %d", w.Code)
	}
	pending := e.s.PendingOAuth()
	if len(pending) != 1 || pending[0].AppName != "Desk client" {
		t.Fatalf("pending = %+v", pending)
	}
	client, err := e.s.DecideOAuth(ctx, pending[0].ID, true, AddClientRequest{Grant: readGrant})
	if err != nil || client.Kind != "oauth" {
		t.Fatalf("decide = %+v %v", client, err)
	}
	w = e.do("GET", "/authorize/poll?id="+pending[0].ID, "", nil)
	var poll map[string]string
	_ = json.Unmarshal(w.Body.Bytes(), &poll)
	loc, _ := url.Parse(poll["location"])
	code := loc.Query().Get("code")
	if code == "" || loc.Query().Get("state") != "xyz" || !strings.HasPrefix(poll["location"], redirect) {
		t.Fatalf("location = %q", poll["location"])
	}
	token := func(form url.Values) (int, map[string]any) {
		r := httptest.NewRequest("POST", "https://127.0.0.1:47630/token", strings.NewReader(form.Encode()))
		r.Host = "127.0.0.1:47630"
		r.RemoteAddr = "127.0.0.1:50000"
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		e.h.ServeHTTP(w, r)
		var m map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &m)
		return w.Code, m
	}
	exch := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {redirect},
		"client_id": {appID}, "code_verifier": {strings.Repeat("w", 50)}}
	if st, _ := token(exch); st != 400 {
		t.Fatal("wrong PKCE verifier accepted")
	}
	// The failed attempt consumed the code; start again.
	w = e.do("GET", "/authorize?"+q.Encode(), "", nil)
	pending = e.s.PendingOAuth()
	if _, err := e.s.DecideOAuth(ctx, pending[0].ID, true, AddClientRequest{Grant: readGrant}); err != nil {
		t.Fatal(err)
	}
	w = e.do("GET", "/authorize/poll?id="+pending[0].ID, "", nil)
	_ = json.Unmarshal(w.Body.Bytes(), &poll)
	loc, _ = url.Parse(poll["location"])
	exch.Set("code", loc.Query().Get("code"))
	exch.Set("code_verifier", verifierStr)
	st, tok := token(exch)
	access, _ := tok["access_token"].(string)
	if st != 200 || access == "" {
		t.Fatalf("token = %d %v", st, tok)
	}
	if st, _ := token(exch); st != 400 {
		t.Fatal("code reused")
	}
	e.rpcOK(access, "", "ping", nil)
	st, tok2 := token(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {tok["refresh_token"].(string)}, "client_id": {appID}})
	if st != 200 {
		t.Fatalf("refresh = %d %v", st, tok2)
	}
	// Refresh tokens rotate.
	if st, _ := token(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {tok["refresh_token"].(string)}, "client_id": {appID}}); st != 400 {
		t.Fatal("old refresh token reused")
	}
	if err := e.s.RevokeClient(ctx, client.ID); err != nil {
		t.Fatal(err)
	}
	if w := e.do("POST", "/mcp", tok2["access_token"].(string), rpc(1, "ping", nil)); w.Code != 401 {
		t.Fatalf("revoked OAuth token = %d", w.Code)
	}
}

func TestOAuthDecline(t *testing.T) {
	e := newEnv(t)
	redirect := "https://client.example/cb"
	w := e.do("POST", "/register", "", map[string]any{"client_name": "X", "redirect_uris": []string{redirect}})
	var reg map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &reg)
	q := url.Values{"response_type": {"code"}, "client_id": {reg["client_id"].(string)}, "redirect_uri": {redirect},
		"code_challenge": {strings.Repeat("c", 43)}, "code_challenge_method": {"S256"}}
	e.do("GET", "/authorize?"+q.Encode(), "", nil)
	p := e.s.PendingOAuth()[0]
	if c, err := e.s.DecideOAuth(context.Background(), p.ID, false, AddClientRequest{}); err != nil || c != nil {
		t.Fatal(err)
	}
	w = e.do("GET", "/authorize/poll?id="+p.ID, "", nil)
	if !strings.Contains(w.Body.String(), "access_denied") {
		t.Fatalf("poll = %s", w.Body)
	}
	if cs, _ := e.s.Clients(context.Background()); len(cs) != 0 {
		t.Fatal("declined request created a client")
	}
}

func TestFailedAuthIsRateLimitedAndAudited(t *testing.T) {
	e := newEnv(t)
	for range 10 {
		e.do("POST", "/mcp", "mux_aaaaaaaaaaaaaaaaaa_bad", rpc(1, "ping", nil))
	}
	if w := e.do("POST", "/mcp", "mux_aaaaaaaaaaaaaaaaaa_bad", rpc(1, "ping", nil)); w.Code != 429 {
		t.Fatalf("after 10 failures = %d", w.Code)
	}
	n := 0
	for _, a := range e.s.Audit() {
		if a.Event == tb.AuditAuthFailure {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("auth failures audited %d times", n)
	}
}

func TestClearAuditKeepsOtherSourcesAndClientActivity(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	muxEntry := tb.AuditEntry{Source: tb.SourceMuxAI, Event: tb.AuditCall, Time: e.s.now()}
	e.s.auditR.Append(muxEntry)
	if audit := e.s.Audit(); audit == nil || len(audit) != 0 {
		t.Fatalf("an empty MCP server must return an empty list: %+v", audit)
	}
	c, cred := e.addClient(readGrant)
	e.rpcOK(cred, "", "tools/call", map[string]any{"name": "mux_search_chats", "arguments": map[string]any{"profile_id": "global"}})
	if len(e.s.Audit()) == 0 {
		t.Fatal("MCP server did not record its calls")
	}
	if err := e.s.ClearAudit(ctx); err != nil {
		t.Fatal(err)
	}
	if audit := e.s.Audit(); len(audit) != 0 {
		t.Fatalf("MCP audit still contains entries: %+v", audit)
	}
	if audit := e.s.auditR.Entries(""); len(audit) != 1 || audit[0] != muxEntry {
		t.Fatalf("clearing MCP activity changed another source: %+v", audit)
	}
	if entries, err := e.s.Activity(ctx, c.ID, 0, 20); err != nil || len(entries) == 0 {
		t.Fatalf("client activity was cleared: %+v, %v", entries, err)
	}
}

func TestActivityRedactsAndBounds(t *testing.T) {
	e := newEnv(t)
	c, cred := e.addClient(readGrant)
	e.rpcOK(cred, "", "tools/call", map[string]any{"name": "mux_search_chats",
		"arguments": map[string]any{"profile_id": "global", "password": "hunter2"}})
	entries, _ := e.s.Activity(context.Background(), c.ID, 0, 50)
	raw, _ := json.Marshal(entries)
	if strings.Contains(string(raw), "hunter2") || strings.Contains(string(raw), cred) {
		t.Fatalf("activity leaked a secret: %s", raw)
	}
	big := strings.Repeat("x", activityClientBytes/4)
	for range 6 {
		_ = e.s.db.addEntry(context.Background(), &Entry{ClientID: c.ID, Time: time.Now(), Kind: "status", Status: big}, time.Now())
	}
	var total int
	_ = e.s.db.sql.QueryRow(`SELECT SUM(bytes) FROM mcp_activity WHERE client_id = ?`, c.ID).Scan(&total)
	if total > activityClientBytes {
		t.Fatalf("activity %d bytes over budget", total)
	}
}

func TestListenerServesTLSWithFingerprint(t *testing.T) {
	e := newEnv(t)
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	_, cred := e.addClient(readGrant)
	if _, err := e.s.Apply(context.Background(), Config{Enabled: true, Port: port}); err != nil {
		t.Fatal(err)
	}
	if st := e.s.Status(); len(st.Listening) != 0 {
		t.Fatal("listening before the host made it active")
	}
	st := e.s.SetActive(true)
	t.Cleanup(e.s.Close)
	if len(st.Listening) != 1 || st.Fingerprint == "" || st.BindError != "" {
		t.Fatalf("status = %+v", st)
	}
	pemStr, fp, err := e.s.CertificatePEM()
	if err != nil || fp != st.Fingerprint {
		t.Fatalf("fingerprint %q vs %q (%v)", fp, st.Fingerprint, err)
	}
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM([]byte(pemStr))
	hc := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}}, Timeout: 5 * time.Second}
	body, _ := json.Marshal(rpc(1, "initialize", map[string]any{"protocolVersion": latestVersion}))
	req, _ := http.NewRequest("POST", st.URL, bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+cred)
	req.Header.Set("Content-Type", "application/json")
	resp, err := hc.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	// Turning the server off closes the listener.
	if _, err := e.s.Apply(context.Background(), Config{Enabled: false, Port: port}); err != nil {
		t.Fatal(err)
	}
	if _, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(port), time.Second); err == nil {
		t.Fatal("still listening after off")
	}
	if _, err := e.s.Apply(context.Background(), Config{Enabled: true, LAN: true, LANAddress: "8.8.8.8", Port: port}); err == nil {
		t.Fatal("public address accepted for LAN access")
	}
}

func TestForgetProfileAndAccountNarrowGrants(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	c, cred := e.addClient(tb.Grant{Profiles: []string{"global", "work"}, Accounts: []string{"signal:a", "telegram:b"}, Scopes: []tb.Scope{tb.ScopeChats}})
	_, _ = e.s.DB().SaveDraft(ctx, DraftOwner("mcp_client", c.ID), &Draft{Profile: "work", Kind: "message", Body: "x"}, 0, time.Now())
	_, sid := e.rpcOK(cred, "", "initialize", map[string]any{})
	if err := e.s.ForgetProfile(ctx, "work"); err != nil {
		t.Fatal(err)
	}
	if err := e.s.ForgetAccount(ctx, "telegram:b"); err != nil {
		t.Fatal(err)
	}
	cs, _ := e.s.Clients(ctx)
	if g := cs[0].Grant; len(g.Profiles) != 1 || g.Profiles[0] != "global" || len(g.Accounts) != 1 || g.Accounts[0] != "signal:a" || cs[0].Epoch != 3 {
		t.Fatalf("grant = %+v epoch %d", g, cs[0].Epoch)
	}
	if w := e.do("POST", "/mcp", cred, rpc(1, "ping", nil), "Mcp-Session-Id", sid); w.Code != 404 {
		t.Fatalf("session survived = %d", w.Code)
	}
	if ds, _ := e.s.DB().Drafts(ctx, DraftOwner("mcp_client", c.ID), "work", "", 0, 10); len(ds) != 0 {
		t.Fatal("drafts of a deleted profile kept")
	}
}

// callAsync runs tools/call in the background and returns its structured result when it ends.
func (e *env) callAsync(cred, sid, tool string, args map[string]any) <-chan map[string]any {
	out := make(chan map[string]any, 1)
	go func() {
		w := e.do("POST", "/mcp", cred, rpc(1, "tools/call", map[string]any{"name": tool, "arguments": args}), "Mcp-Session-Id", sid)
		var resp map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &resp)
		res, _ := resp["result"].(map[string]any)
		sc, _ := res["structuredContent"].(map[string]any)
		out <- sc
	}()
	return out
}

// waitForCard returns the client's pending card once the waiting call has created it.
func (e *env) waitForCard(clientID string) ProposalView {
	e.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, p := range e.s.Proposals(clientID) {
			if p.State == tb.OpPending {
				return *p
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	e.t.Fatal("no approval card appeared")
	return ProposalView{}
}

func result(e *env, ch <-chan map[string]any) map[string]any {
	e.t.Helper()
	select {
	case r := <-ch:
		return r
	case <-time.After(10 * time.Second):
		e.t.Fatal("the call did not return")
		return nil
	}
}

func TestSafetyReviewWaitsForTheCardThenReturnsTheOutcome(t *testing.T) {
	e := newEnv(t)
	grant := readGrant
	grant.Policy = tb.Policy{tb.GroupSend: tb.DecisionAllow}
	c, cred := e.addClient(grant)
	_, sid := e.rpcOK(cred, "", "initialize", map[string]any{})
	ch := e.callAsync(cred, sid, "mux_send_message", map[string]any{"profile_id": "global", "body": "restricted", "request_id": "r1"})
	card := e.waitForCard(c.ID)
	if card.Group != "" || card.Reason == "" || strings.Contains(string(card.Detail), "zzz") || len(e.sent) != 0 {
		t.Fatalf("card = %+v sent=%d", card, len(e.sent))
	}
	select {
	case <-ch:
		t.Fatal("the call returned before the user decided")
	case <-time.After(100 * time.Millisecond):
	}
	if _, err := e.s.ApproveProposal(context.Background(), card.ID); err != nil {
		t.Fatal(err)
	}
	r := result(e, ch)
	if r["error"] != nil || r["proposal"] != nil || len(e.sent) != 1 {
		t.Fatalf("outcome = %v sent=%d", r, len(e.sent))
	}
	if _, err := e.s.ApproveProposal(context.Background(), card.ID); err == nil || len(e.sent) != 1 {
		t.Fatal("approved twice")
	}
}

func TestDeclineReturnsDeclined(t *testing.T) {
	e := newEnv(t)
	grant := readGrant
	grant.Policy = tb.Policy{tb.GroupSend: tb.DecisionAllow}
	c, cred := e.addClient(grant)
	_, sid := e.rpcOK(cred, "", "initialize", map[string]any{})
	ch := e.callAsync(cred, sid, "mux_send_message", map[string]any{"profile_id": "global", "body": "restricted"})
	card := e.waitForCard(c.ID)
	if err := e.s.DeclineProposal(card.ID); err != nil {
		t.Fatal(err)
	}
	r := result(e, ch)
	errv, _ := r["error"].(map[string]any)
	if errv["class"] != "denied" || len(e.sent) != 0 {
		t.Fatalf("declined = %v sent=%d", r, len(e.sent))
	}
}

func TestDenyPreventsApprovalOfAnOpenSafetyReview(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	grant := readGrant
	grant.Policy = tb.Policy{tb.GroupSend: tb.DecisionAllow}
	c, cred := e.addClient(grant)
	ch := e.callAsync(cred, "", "mux_send_message", map[string]any{"profile_id": "global", "body": "restricted"})
	card := e.waitForCard(c.ID)
	if _, err := e.s.SetClientPolicy(ctx, c.ID, tb.GroupSend, tb.DecisionNever); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.ApproveProposal(ctx, card.ID); err == nil {
		t.Fatal("a newly denied action could still be approved")
	}
	if r := result(e, ch); r["error"] == nil || len(e.sent) != 0 {
		t.Fatalf("denied safety review executed: %v", r)
	}
}

func TestUnansweredCardTimesOut(t *testing.T) {
	ctx := context.Background()
	audit := tb.NewMemoryAudit()
	b := tb.New(tb.Options{Audit: audit, ApprovalWait: 150 * time.Millisecond})
	b.MustRegister(tb.RegistryMux, tb.Tool{Name: "mux.send_message", Group: tb.GroupSend, Description: "send",
		Approval: tb.ApprovalAlways, Scopes: []tb.Scope{tb.ScopeChatSend},
		Prepare: func(ctx context.Context, c *tb.Call) (*tb.Review, error) { return &tb.Review{Summary: "Send"}, nil },
		Execute: func(ctx context.Context, c *tb.Call, r *tb.Review) (*tb.Result, error) {
			t.Fatal("executed without approval")
			return nil, nil
		}})
	p, _ := b.Open(tb.Session{Source: tb.SourceMCPClient, ID: "c1", Grant: readGrant})
	r := b.Invoke(ctx, p, "mux.send_message", json.RawMessage(`{"profile_id":"global"}`), "")
	if r.Error == nil || r.Error.Class != tb.ErrTimeout {
		t.Fatalf("timeout = %+v", r)
	}
	// A client that hangs up stops waiting and nothing happens.
	cctx, cancel := context.WithCancel(ctx)
	done := make(chan *tb.Result, 1)
	go func() {
		done <- b.Invoke(cctx, p, "mux.send_message", json.RawMessage(`{"profile_id":"global","x":1}`), "")
	}()
	time.Sleep(30 * time.Millisecond)
	cancel()
	if r := <-done; r.Error == nil || r.Error.Class != tb.ErrCancelled {
		t.Fatalf("cancelled = %+v", r)
	}
}

func TestClientToolPermissions(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	grant := readGrant
	grant.Policy = tb.Policy{tb.GroupSend: tb.DecisionAsk}
	c, cred := e.addClient(grant)
	other, otherCred := e.addClient(readGrant)
	_, sid := e.rpcOK(cred, "", "initialize", map[string]any{})
	call := func(token, session, profile string) map[string]any {
		return result(e, e.callAsync(token, session, "mux_send_message", map[string]any{
			"profile_id": profile, "body": "hi", "request_id": "r1",
		}))
	}
	if r := call(cred, sid, "global"); r["error"] == nil || len(e.s.Proposals(c.ID)) != 0 || len(e.sent) != 0 {
		t.Fatalf("legacy Ask executed or proposed: %v", r)
	}
	if _, err := e.s.SetClientPolicy(ctx, c.ID, tb.GroupSend, tb.DecisionAsk); err == nil {
		t.Fatal("new Ask policy was accepted")
	}
	if _, err := e.s.SetClientPolicies(ctx, c.ID, []tb.Group{tb.GroupSend, tb.GroupPhone}, tb.DecisionAllow); err == nil {
		t.Fatal("Allow all accepted an unavailable group")
	}
	updated, err := e.s.SetClientPolicies(ctx, c.ID, []tb.Group{tb.GroupRead, tb.GroupSend}, tb.DecisionAllow)
	if err != nil || updated.Epoch != c.Epoch || !sameGrantIgnoringPolicy(c.Grant, updated.Grant) {
		t.Fatalf("unexpected grant or epoch change: %v, %v", updated, err)
	}
	if r := call(otherCred, "", "global"); r["error"] == nil || len(e.s.Proposals(other.ID)) != 0 {
		t.Fatalf("Allow all changed a second client or inherited Ask proposed: %v", r)
	}
	if r := call(cred, sid, "other"); r["error"] == nil {
		t.Fatalf("Allow all widened profile access: %v", r)
	}
	if r := call(cred, sid, "global"); r["error"] != nil || len(e.sent) != 1 {
		t.Fatalf("explicit allowance did not work: %v, sent=%d", r, len(e.sent))
	}
	if _, err := e.s.SetClientPolicy(ctx, c.ID, tb.GroupSend, tb.DecisionNever); err != nil {
		t.Fatal(err)
	}
	list, _ := e.rpcOK(cred, sid, "tools/list", nil)
	if raw, _ := json.Marshal(list); strings.Contains(string(raw), "mux_send_message") {
		t.Fatal("blocked group still listed")
	}
	if r := call(cred, sid, "global"); r["error"] == nil || len(e.sent) != 1 {
		t.Fatalf("blocked call executed: %v", r)
	}
	for _, a := range e.s.Audit() {
		if a.Event == tb.AuditAutoApproved && a.SessionID == c.ID {
			return
		}
	}
	t.Fatal("the allowed send has no audit entry")
}

func TestAllowAllCannotGrantBlankClientDataOrActions(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	c, cred := e.addClient(tb.Grant{})
	groups := []tb.Group{tb.GroupRead, tb.GroupLocal, tb.GroupSend, tb.GroupOrganize,
		tb.GroupContacts, tb.GroupDelete, tb.GroupCalendar, tb.GroupSettings}
	if _, err := e.s.SetClientPolicies(ctx, c.ID, groups, tb.DecisionAllow); err != nil {
		t.Fatal(err)
	}
	list, _ := e.rpcOK(cred, "", "tools/list", nil)
	raw, _ := json.Marshal(list)
	if strings.Contains(string(raw), "mux_search_chats") || strings.Contains(string(raw), "mux_send_message") {
		t.Fatalf("blank client gained access: %s", raw)
	}
	if e.s.Config().Enabled {
		t.Fatal("Allow all enabled the server")
	}
}

// Assistant-only scopes such as sending feedback can never be granted to an MCP client.
func TestMCPGrantRejectsAssistantOnlyScopes(t *testing.T) {
	if err := checkMCPGrant(tb.Grant{Scopes: []tb.Scope{tb.ScopeChats, "feedback.send"}}); err == nil {
		t.Fatal("an MCP client was granted feedback.send")
	}
	if err := checkMCPGrant(tb.Grant{Scopes: []tb.Scope{tb.ScopeChats}}); err != nil {
		t.Fatal(err)
	}
}
