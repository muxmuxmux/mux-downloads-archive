package mcpserver

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"html/template"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	tb "most/core/toolbroker"
)

const (
	authRequestTTL = 10 * time.Minute
	authCodeTTL    = 2 * time.Minute
	maxOAuthApps   = 32
	maxPendingAuth = 8
)

// OAuthRequest is an authorization the user approves or declines in Mux.
type OAuthRequest struct {
	ID       string    `json:"id"`
	AppName  string    `json:"app_name"` // supplied by the client: render as untrusted text
	Redirect string    `json:"redirect_host"`
	Created  time.Time `json:"created"`
	Expires  time.Time `json:"expires"`

	appID     string
	redirect  string
	challenge string
	state     string
	decided   bool
	location  string // where the browser goes once decided
}

type authCode struct {
	clientID  string
	epoch     int64
	appID     string
	redirect  string
	challenge string
	expires   time.Time
}

type oauthState struct {
	mu       sync.Mutex
	requests map[string]*OAuthRequest
	codes    map[string]*authCode
}

func newOAuthState() *oauthState {
	return &oauthState{requests: map[string]*OAuthRequest{}, codes: map[string]*authCode{}}
}

func (s *Server) serveResourceMetadata(w http.ResponseWriter, r *http.Request) {
	b := baseURL(r)
	writeJSON(w, http.StatusOK, map[string]any{
		"resource":                 b + "/mcp",
		"authorization_servers":    []string{b},
		"bearer_methods_supported": []string{"header"},
		"resource_name":            "Mux",
	})
}

func (s *Server) serveAuthMetadata(w http.ResponseWriter, r *http.Request) {
	b := baseURL(r)
	writeJSON(w, http.StatusOK, map[string]any{
		"issuer":                                b,
		"authorization_endpoint":                b + "/authorize",
		"token_endpoint":                        b + "/token",
		"registration_endpoint":                 b + "/register",
		"response_types_supported":              []string{"code"},
		"grant_types_supported":                 []string{"authorization_code", "refresh_token"},
		"code_challenge_methods_supported":      []string{"S256"},
		"token_endpoint_auth_methods_supported": []string{"none"},
	})
}

// validRedirect accepts https URLs, http loopback URLs and private-use schemes, without fragments.
func validRedirect(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Fragment != "" || u.Scheme == "" || len(raw) > 512 {
		return false
	}
	switch u.Scheme {
	case "https":
		return u.Host != ""
	case "http":
		h := u.Hostname()
		return h == "127.0.0.1" || h == "localhost" || h == "::1"
	case "javascript", "data", "file", "vbscript":
		return false
	}
	return strings.Contains(u.Scheme, ".") || strings.HasPrefix(u.Scheme, "x-") || len(u.Scheme) > 2
}

func oauthError(w http.ResponseWriter, status int, code, desc string) {
	writeJSON(w, status, map[string]string{"error": code, "error_description": desc})
}

func (s *Server) serveRegister(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !s.limits.allow(remoteIP(r), s.now()) {
		http.Error(w, "too many requests", http.StatusTooManyRequests)
		return
	}
	var req struct {
		ClientName   string   `json:"client_name"`
		RedirectURIs []string `json:"redirect_uris"`
	}
	body, _ := io.ReadAll(io.LimitReader(r.Body, 16<<10))
	if json.Unmarshal(body, &req) != nil || len(req.RedirectURIs) == 0 || len(req.RedirectURIs) > 5 {
		oauthError(w, http.StatusBadRequest, "invalid_client_metadata", "redirect_uris required")
		return
	}
	for _, u := range req.RedirectURIs {
		if !validRedirect(u) {
			oauthError(w, http.StatusBadRequest, "invalid_redirect_uri", "unsupported redirect URI")
			return
		}
	}
	name := strings.TrimSpace(req.ClientName)
	if name == "" {
		name = "MCP client"
	}
	if len([]rune(name)) > 60 {
		name = string([]rune(name)[:60])
	}
	var n int
	_ = s.db.sql.QueryRowContext(r.Context(), `SELECT COUNT(*) FROM mcp_oauth_app`).Scan(&n)
	if n >= maxOAuthApps {
		// Drop the oldest registration that no client uses.
		_, _ = s.db.sql.ExecContext(r.Context(), `DELETE FROM mcp_oauth_app WHERE id = (SELECT id FROM mcp_oauth_app
			WHERE id NOT IN (SELECT oauth_app FROM mcp_client) ORDER BY created_ts LIMIT 1)`)
	}
	id := "app-" + randHexID()
	redir, _ := json.Marshal(req.RedirectURIs)
	if _, err := s.db.sql.ExecContext(r.Context(), `INSERT INTO mcp_oauth_app (id, name, redirect_json, created_ts) VALUES (?, ?, ?, ?)`,
		id, name, string(redir), timeMS(s.now())); err != nil {
		oauthError(w, http.StatusInternalServerError, "server_error", "registration failed")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"client_id": id, "client_name": name, "redirect_uris": req.RedirectURIs,
		"token_endpoint_auth_method": "none", "grant_types": []string{"authorization_code", "refresh_token"},
		"response_types": []string{"code"}})
}

func (s *Server) oauthApp(ctx context.Context, id string) (name string, redirects []string, ok bool) {
	var raw string
	if err := s.db.sql.QueryRowContext(ctx, `SELECT name, redirect_json FROM mcp_oauth_app WHERE id = ?`, id).Scan(&name, &raw); err != nil {
		return "", nil, false
	}
	_ = json.Unmarshal([]byte(raw), &redirects)
	return name, redirects, true
}

var authorizePage = template.Must(template.New("a").Parse(`<!doctype html><html><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1"><title>Mux</title>
<style>body{font-family:system-ui,sans-serif;max-width:32rem;margin:3rem auto;padding:0 1rem;line-height:1.5}</style></head>
<body><h1>Approve in Mux</h1><p>Open Mux on this device and review the request from <b>{{.App}}</b>.
Choose what it may access, then approve or decline it there.</p><p id="s">Waiting…</p>
<script>
const id={{.ID}};
async function poll(){try{const r=await fetch("/authorize/poll?id="+encodeURIComponent(id));
if(r.status===200){const j=await r.json();if(j.location){location.replace(j.location);return}}
else if(r.status===404){document.getElementById("s").textContent="This request expired. Start again from your client.";return}}catch(e){}
setTimeout(poll,1500)}poll();
</script></body></html>`))

func (s *Server) serveAuthorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	appID, redirect := q.Get("client_id"), q.Get("redirect_uri")
	name, redirects, ok := s.oauthApp(r.Context(), appID)
	if !ok || redirect == "" || !contains(redirects, redirect) {
		// Never redirect to an unverified URI.
		http.Error(w, "unknown client or redirect URI", http.StatusBadRequest)
		return
	}
	fail := func(code string) {
		u, _ := url.Parse(redirect)
		v := u.Query()
		v.Set("error", code)
		if st := q.Get("state"); st != "" {
			v.Set("state", st)
		}
		u.RawQuery = v.Encode()
		http.Redirect(w, r, u.String(), http.StatusFound)
	}
	if q.Get("response_type") != "code" {
		fail("unsupported_response_type")
		return
	}
	if q.Get("code_challenge_method") != "S256" || len(q.Get("code_challenge")) < 43 {
		fail("invalid_request")
		return
	}
	if res := q.Get("resource"); res != "" && res != baseURL(r)+"/mcp" {
		fail("invalid_target")
		return
	}
	now := s.now()
	s.oauth.mu.Lock()
	for id, rq := range s.oauth.requests {
		if !now.Before(rq.Expires) {
			delete(s.oauth.requests, id)
		}
	}
	if len(s.oauth.requests) >= maxPendingAuth {
		s.oauth.mu.Unlock()
		fail("temporarily_unavailable")
		return
	}
	u, _ := url.Parse(redirect)
	req := &OAuthRequest{ID: randToken(18), AppName: name, Redirect: u.Scheme + "://" + u.Host, Created: now,
		Expires: now.Add(authRequestTTL), appID: appID, redirect: redirect, challenge: q.Get("code_challenge"),
		state: q.Get("state")}
	s.oauth.requests[req.ID] = req
	s.oauth.mu.Unlock()
	s.opts.Emit("mcp.oauth.request", req)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; connect-src 'self'")
	w.Header().Set("X-Frame-Options", "DENY")
	_ = authorizePage.Execute(w, map[string]string{"App": name, "ID": req.ID})
}

func contains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

func (s *Server) serveAuthorizePoll(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	s.oauth.mu.Lock()
	req := s.oauth.requests[id]
	if req != nil && !s.now().Before(req.Expires) {
		delete(s.oauth.requests, id)
		req = nil
	}
	var loc string
	if req != nil && req.decided {
		loc = req.location
		delete(s.oauth.requests, id)
	}
	s.oauth.mu.Unlock()
	if req == nil {
		http.NotFound(w, r)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"location": loc})
}

// PendingOAuth lists authorization requests waiting for the user.
func (s *Server) PendingOAuth() []*OAuthRequest {
	s.oauth.mu.Lock()
	defer s.oauth.mu.Unlock()
	out := []*OAuthRequest{}
	now := s.now()
	for _, r := range s.oauth.requests {
		if !r.decided && now.Before(r.Expires) {
			cp := *r
			out = append(out, &cp)
		}
	}
	return out
}

// DecideOAuth is the user's decision on a pending authorization. Approval creates a named OAuth
// client with the chosen grant (or updates the existing client for the same registration) and
// issues a single-use code bound to the PKCE challenge and redirect URI.
func (s *Server) DecideOAuth(ctx context.Context, id string, approve bool, add AddClientRequest) (*Client, error) {
	s.oauth.mu.Lock()
	req := s.oauth.requests[id]
	if req == nil || req.decided || !s.now().Before(req.Expires) {
		s.oauth.mu.Unlock()
		return nil, errors.New("this request expired")
	}
	s.oauth.mu.Unlock()
	u, _ := url.Parse(req.redirect)
	v := u.Query()
	if req.state != "" {
		v.Set("state", req.state)
	}
	var client *Client
	if approve {
		name := add.Name
		if strings.TrimSpace(name) == "" {
			name = req.AppName
		}
		var err error
		if client, err = s.oauthClient(ctx, req.appID, AddClientRequest{Name: name, ExpiresDays: add.ExpiresDays, Grant: add.Grant}); err != nil {
			return nil, err
		}
		code := randToken(32)
		s.oauth.mu.Lock()
		s.oauth.codes[verifier(code)] = &authCode{clientID: client.ID, epoch: client.Epoch, appID: req.appID,
			redirect: req.redirect, challenge: req.challenge, expires: s.now().Add(authCodeTTL)}
		s.oauth.mu.Unlock()
		v.Set("code", code)
		s.audit(tb.AuditEntry{Event: tb.AuditGrantChange, Source: tb.SourceMCPClient, SessionID: client.ID, Outcome: "oauth_approved"})
	} else {
		v.Set("error", "access_denied")
		s.audit(tb.AuditEntry{Event: tb.AuditDeclined, Source: tb.SourceMCPClient, Outcome: "oauth_declined"})
	}
	u.RawQuery = v.Encode()
	s.oauth.mu.Lock()
	req.decided, req.location = true, u.String()
	s.oauth.mu.Unlock()
	return client, nil
}

func (s *Server) oauthClient(ctx context.Context, appID string, add AddClientRequest) (*Client, error) {
	name, err := cleanName(add.Name)
	if err != nil {
		return nil, err
	}
	if err := checkMCPGrant(add.Grant); err != nil {
		return nil, err
	}
	existing, err := s.db.clients(ctx, `WHERE oauth_app = ? AND revoked = 0`, appID)
	if err != nil {
		return nil, err
	}
	now := s.now()
	var c *Client
	if len(existing) > 0 {
		c = existing[0]
		c.Name, c.Grant, c.Expires = name, add.Grant, expiry(now, add.ExpiresDays)
		c.Epoch++
		s.invalidate(c.ID)
	} else {
		c = &Client{ID: randHexID(), Name: name, Kind: "oauth", Grant: add.Grant, Created: now,
			Expires: expiry(now, add.ExpiresDays), Epoch: 1, OAuthApp: appID}
	}
	if err := s.db.putClient(ctx, c); err != nil {
		return nil, err
	}
	s.emitClients()
	return c, nil
}

func pkceOK(verifierStr, challenge string) bool {
	if len(verifierStr) < 43 || len(verifierStr) > 128 {
		return false
	}
	sum := sha256.Sum256([]byte(verifierStr))
	got := base64.RawURLEncoding.EncodeToString(sum[:])
	return subtle.ConstantTimeCompare([]byte(got), []byte(challenge)) == 1
}

func (s *Server) serveToken(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	ip := remoteIP(r)
	if !s.limits.allow(ip, s.now()) {
		oauthError(w, http.StatusTooManyRequests, "slow_down", "too many attempts")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil {
		oauthError(w, http.StatusBadRequest, "invalid_request", "bad form")
		return
	}
	f := r.PostForm
	if res := f.Get("resource"); res != "" && res != baseURL(r)+"/mcp" {
		oauthError(w, http.StatusBadRequest, "invalid_target", "unknown resource")
		return
	}
	var c *Client
	switch f.Get("grant_type") {
	case "authorization_code":
		s.oauth.mu.Lock()
		key := verifier(f.Get("code"))
		code := s.oauth.codes[key]
		delete(s.oauth.codes, key) // single use
		s.oauth.mu.Unlock()
		if code == nil || !s.now().Before(code.expires) || code.redirect != f.Get("redirect_uri") ||
			code.appID != f.Get("client_id") || !pkceOK(f.Get("code_verifier"), code.challenge) {
			s.limits.fail(ip, s.now())
			oauthError(w, http.StatusBadRequest, "invalid_grant", "invalid code")
			return
		}
		cl, err := s.db.client(r.Context(), code.clientID)
		if err != nil || cl == nil || cl.Revoked || cl.Epoch != code.epoch {
			oauthError(w, http.StatusBadRequest, "invalid_grant", "access changed")
			return
		}
		c = cl
	case "refresh_token":
		id, _, ok := splitToken(f.Get("refresh_token"), refreshPrefix)
		cl, err := s.db.client(r.Context(), id)
		want, _ := s.sec.Get(refreshKey(id))
		if !ok || !validID(id) || err != nil || cl == nil || cl.Revoked || cl.OAuthApp != f.Get("client_id") || want == "" ||
			subtle.ConstantTimeCompare([]byte(want), []byte(refreshVerifier(f.Get("refresh_token"), cl.Epoch))) != 1 {
			s.limits.fail(ip, s.now())
			oauthError(w, http.StatusBadRequest, "invalid_grant", "invalid refresh token")
			return
		}
		c = cl
	default:
		oauthError(w, http.StatusBadRequest, "unsupported_grant_type", "unsupported grant type")
		return
	}
	if !c.Expires.IsZero() && !s.now().Before(c.Expires) {
		oauthError(w, http.StatusBadRequest, "invalid_grant", "access expired")
		return
	}
	access := accessPrefix + c.ID + "_" + randToken(32)
	refresh := refreshPrefix + c.ID + "_" + randToken(32)
	if err := s.sec.Put(refreshKey(c.ID), refreshVerifier(refresh, c.Epoch)); err != nil {
		oauthError(w, http.StatusInternalServerError, "server_error", "token storage failed")
		return
	}
	s.mu.Lock()
	s.access[verifier(access)] = accessToken{clientID: c.ID, epoch: c.Epoch, expires: s.now().Add(accessTokenTTL)}
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"access_token": access, "token_type": "Bearer",
		"expires_in": int(accessTokenTTL.Seconds()), "refresh_token": refresh})
}

// refreshVerifier binds a refresh token to the client's epoch, so rotation and grant changes
// invalidate it.
func refreshVerifier(tok string, epoch int64) string {
	return verifier(tok + "|" + strconv.FormatInt(epoch, 10))
}
