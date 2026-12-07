package mcpserver

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	tb "most/core/toolbroker"
)

const (
	maxBody   = 1 << 20
	maxResult = 256 << 10
	// approvalDeadline bounds a call that waits for the user's decision on its approval card.
	approvalDeadline = 5*time.Minute + 30*time.Second
	latestVersion    = "2025-11-25"
	connectedFor     = 2 * time.Minute
	maxMCPSession    = 64
)

// supportedVersions are the MCP protocol versions the server speaks.
var supportedVersions = []string{"2025-11-25", "2025-06-18", "2025-03-26"}

// wireName maps "mux.search" to "mux_search" for clients that reject dots.
func wireName(name string) string { return strings.Replace(name, ".", "_", 1) }

func internalName(wire string) string {
	if rest, ok := strings.CutPrefix(wire, "mux_"); ok {
		return "mux." + rest
	}
	return wire
}

func (s *Server) handler(cfg Config) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/mcp", s.serveMCP)
	mux.HandleFunc("/.well-known/oauth-protected-resource", s.serveResourceMetadata)
	mux.HandleFunc("/.well-known/oauth-protected-resource/mcp", s.serveResourceMetadata)
	mux.HandleFunc("/.well-known/oauth-authorization-server", s.serveAuthMetadata)
	mux.HandleFunc("/register", s.serveRegister)
	mux.HandleFunc("/authorize", s.serveAuthorize)
	mux.HandleFunc("/authorize/poll", s.serveAuthorizePoll)
	mux.HandleFunc("/token", s.serveToken)
	allowed := allowedHosts(cfg)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if !slices.Contains(allowed, strings.ToLower(r.Host)) {
			http.Error(w, "invalid host", http.StatusMisdirectedRequest)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func allowedHosts(cfg Config) []string {
	p := strconv.Itoa(cfg.port())
	h := []string{"127.0.0.1:" + p, "localhost:" + p, "[::1]:" + p}
	if cfg.LAN && cfg.LANAddress != "" {
		h = append(h, strings.ToLower(net.JoinHostPort(cfg.LANAddress, p)))
	}
	return h
}

func baseURL(r *http.Request) string {
	if r.TLS != nil {
		return schemeHTTPS + "://" + r.Host
	}
	return schemeHTTP + "://" + r.Host
}

// ---- JSON-RPC ----

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) unauthorized(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="`+baseURL(r)+`/.well-known/oauth-protected-resource"`)
	writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid_token"})
}

func remoteIP(r *http.Request) string {
	h, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return h
}

func (s *Server) serveMCP(w http.ResponseWriter, r *http.Request) {
	// Browsers always send Origin on cross-origin POSTs; MCP clients do not. Reject any origin
	// that is not this server itself.
	if o := r.Header.Get("Origin"); o != "" && o != baseURL(r) {
		http.Error(w, "origin not allowed", http.StatusForbidden)
		return
	}
	switch r.Method {
	case http.MethodPost:
	case http.MethodDelete:
		if id := r.Header.Get("Mcp-Session-Id"); id != "" {
			s.mu.Lock()
			delete(s.mcpSessions, id)
			s.mu.Unlock()
		}
		w.WriteHeader(http.StatusNoContent)
		return
	default:
		w.Header().Set("Allow", "POST, DELETE")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	ip := remoteIP(r)
	if !s.limits.allow(ip, s.now()) {
		http.Error(w, "too many failed attempts", http.StatusTooManyRequests)
		return
	}
	client, err := s.authenticate(r.Context(), r.Header.Get("Authorization"))
	if err != nil {
		if s.limits.fail(ip, s.now()) {
			s.audit(tb.AuditEntry{Event: tb.AuditAuthFailure, Source: tb.SourceMCPClient, Outcome: "unauthorized"})
		}
		s.unauthorized(w, r)
		return
	}
	if v := r.Header.Get("MCP-Protocol-Version"); v != "" && !slices.Contains(supportedVersions, v) {
		http.Error(w, "unsupported protocol version", http.StatusBadRequest)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
	if err != nil || len(body) > maxBody {
		s.statusEntry(client.ID, "request too large or unreadable")
		writeJSON(w, http.StatusRequestEntityTooLarge, rpcResponse{JSONRPC: "2.0", ID: json.RawMessage("null"),
			Error: &rpcError{Code: -32600, Message: "request too large"}})
		return
	}
	var req rpcRequest
	if err := json.Unmarshal(body, &req); err != nil || req.JSONRPC != "2.0" || req.Method == "" {
		s.statusEntry(client.ID, "invalid request")
		writeJSON(w, http.StatusBadRequest, rpcResponse{JSONRPC: "2.0", ID: json.RawMessage("null"),
			Error: &rpcError{Code: -32600, Message: "invalid JSON-RPC request"}})
		return
	}
	now := s.now()
	s.mu.Lock()
	s.connected[client.ID] = now
	s.mu.Unlock()
	_ = s.db.touchClient(r.Context(), client.ID, now)

	if req.Method != "initialize" {
		sid := r.Header.Get("Mcp-Session-Id")
		s.mu.Lock()
		ms := s.mcpSessions[sid]
		if ms != nil && ms.clientID == client.ID {
			ms.lastSeen = now
		}
		s.mu.Unlock()
		if sid != "" && (ms == nil || ms.clientID != client.ID) {
			http.Error(w, "unknown session", http.StatusNotFound)
			return
		}
	}
	if len(req.ID) == 0 {
		// A notification or a response: accepted without a body.
		w.WriteHeader(http.StatusAccepted)
		return
	}
	resp := rpcResponse{JSONRPC: "2.0", ID: req.ID}
	switch req.Method {
	case "initialize":
		resp.Result = s.initialize(w, client, req.Params)
	case "ping":
		resp.Result = struct{}{}
	case "tools/list":
		res, rerr := s.toolsList(r.Context(), client)
		resp.Result, resp.Error = res, rerr
	case "tools/call":
		res, rerr := s.toolsCall(r.Context(), client, req.Params)
		resp.Result, resp.Error = res, rerr
	default:
		resp.Error = &rpcError{Code: -32601, Message: "method not found"}
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) statusEntry(clientID, status string) {
	e := &Entry{ClientID: clientID, Time: s.now(), Kind: "status", Status: status}
	if s.db.addEntry(context.Background(), e, s.now()) == nil {
		s.opts.Emit("mcp.activity", e)
	}
}

func (s *Server) initialize(w http.ResponseWriter, c *Client, params json.RawMessage) any {
	var p struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	_ = json.Unmarshal(params, &p)
	version := latestVersion
	if slices.Contains(supportedVersions, p.ProtocolVersion) {
		version = p.ProtocolVersion
	}
	sid := randToken(18)
	now := s.now()
	s.mu.Lock()
	if len(s.mcpSessions) >= maxMCPSession {
		var oldest string
		for k, v := range s.mcpSessions {
			if oldest == "" || v.lastSeen.Before(s.mcpSessions[oldest].lastSeen) {
				oldest = k
			}
		}
		delete(s.mcpSessions, oldest)
	}
	s.mcpSessions[sid] = &mcpSession{clientID: c.ID, created: now, lastSeen: now}
	s.mu.Unlock()
	w.Header().Set("Mcp-Session-Id", sid)
	e := &Entry{ClientID: c.ID, Time: now, Kind: "connected", Status: "connected"}
	if s.db.addEntry(context.Background(), e, now) == nil {
		s.opts.Emit("mcp.activity", e)
	}
	s.emitClients()
	version2 := s.opts.Version
	if version2 == "" {
		version2 = "0"
	}
	return map[string]any{
		"protocolVersion": version,
		"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
		"serverInfo":      map[string]any{"name": "mux", "title": "Mux", "version": version2},
		"instructions":    Instructions,
	}
}

// Instructions are set by the host to the server instructions text.
var Instructions = ""

type wireTool struct {
	Name         string          `json:"name"`
	Title        string          `json:"title,omitempty"`
	Description  string          `json:"description"`
	InputSchema  json.RawMessage `json:"inputSchema"`
	OutputSchema json.RawMessage `json:"outputSchema,omitempty"`
	Annotations  tb.Annotations  `json:"annotations"`
}

func (s *Server) toolsList(ctx context.Context, c *Client) (any, *rpcError) {
	p, err := s.principal(ctx, c)
	if err != nil {
		return nil, &rpcError{Code: -32603, Message: "session unavailable"}
	}
	ds, err := s.broker.List(ctx, p)
	if err != nil {
		return nil, &rpcError{Code: -32001, Message: "unauthorized; reconnect"}
	}
	tools := []wireTool{}
	for _, d := range ds {
		if d.Registry != tb.RegistryMux {
			continue // never expose another registry, whatever the broker returns
		}
		desc := d.Description
		if d.NeedsApproval {
			desc += " This creates a proposal the user reviews in Mux; nothing happens until they approve it."
		}
		tools = append(tools, wireTool{Name: wireName(d.Name), Title: d.Title, Description: desc,
			InputSchema: d.InputSchema, Annotations: d.Annotations})
	}
	return map[string]any{"tools": tools}, nil
}

func (s *Server) toolsCall(ctx context.Context, c *Client, params json.RawMessage) (any, *rpcError) {
	var p struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(params, &p); err != nil || p.Name == "" {
		return nil, &rpcError{Code: -32602, Message: "invalid params"}
	}
	name := internalName(p.Name)
	if !strings.HasPrefix(name, "mux.") {
		return toolError(tb.Errorf(tb.ErrNotFound, "no such tool")), nil
	}
	select {
	case s.calls <- struct{}{}:
		defer func() { <-s.calls }()
	default:
		return toolError(tb.Errorf(tb.ErrTemporarilyUnavailable, "server is busy")), nil
	}
	pr, err := s.principal(ctx, c)
	if err != nil {
		return nil, &rpcError{Code: -32603, Message: "session unavailable"}
	}
	// A call may wait for the user's decision; the broker bounds the wait itself.
	ctx, cancel := context.WithTimeout(ctx, approvalDeadline)
	defer cancel()
	// Wire input never carries an approval ref.
	res := s.broker.Invoke(ctx, pr, name, p.Arguments, "")
	return callResult(res), nil
}

func toolError(e *tb.Error) map[string]any {
	b, _ := json.Marshal(map[string]any{"error": e})
	return map[string]any{"content": []map[string]any{{"type": "text", "text": string(b)}}, "isError": true,
		"structuredContent": map[string]any{"error": e}}
}

// callResult converts a broker result to an MCP CallToolResult, trimming records to the size cap.
func callResult(res *tb.Result) map[string]any {
	if res.Error != nil {
		return toolError(res.Error)
	}
	out := map[string]any{}
	if len(res.Data) > 0 {
		var d any
		if json.Unmarshal(res.Data, &d) == nil {
			out["data"] = d
		}
	}
	if len(res.Records) > 0 {
		out["records"] = res.Records
	}
	if res.NextCursor != "" {
		out["next_cursor"] = res.NextCursor
	}
	if res.Proposal != nil {
		out["proposal"] = res.Proposal
	}
	b, _ := json.Marshal(out)
	for len(b) > maxResult && len(res.Records) > 0 {
		res.Records = res.Records[:len(res.Records)/2]
		out["records"] = res.Records
		out["truncated"] = true
		delete(out, "next_cursor") // the trimmed records cannot be continued from the original cursor
		b, _ = json.Marshal(out)
	}
	if res.Truncated {
		out["truncated"] = true
		b, _ = json.Marshal(out)
	}
	return map[string]any{"content": []map[string]any{{"type": "text", "text": string(b)}}, "structuredContent": out, "isError": false}
}

// ---- limits ----

// limitListener bounds concurrent connections (pre-auth included).
func limitListener(ln net.Listener, n int) net.Listener {
	return &limitedListener{Listener: ln, sem: make(chan struct{}, n)}
}

type limitedListener struct {
	net.Listener
	sem chan struct{}
}

func (l *limitedListener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		select {
		case l.sem <- struct{}{}:
			return &limitedConn{Conn: c, release: func() { <-l.sem }}, nil
		default:
			_ = c.Close()
		}
	}
}

type limitedConn struct {
	net.Conn
	once    sync.Once
	release func()
}

func (c *limitedConn) Close() error {
	err := c.Conn.Close()
	c.once.Do(c.release)
	return err
}

// authLimiter blocks addresses with repeated failed authentication and bounds failure logging.
type authLimiter struct {
	mu    sync.Mutex
	state map[string]*failState
}

type failState struct {
	count   int
	window  time.Time
	logged  time.Time
	blocked time.Time
}

func newAuthLimiter() *authLimiter { return &authLimiter{state: map[string]*failState{}} }

func (l *authLimiter) allow(ip string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	f := l.state[ip]
	return f == nil || now.After(f.blocked)
}

// fail records a failure and reports whether it should be audited (at most once a minute per
// address).
func (l *authLimiter) fail(ip string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.state) > 1024 {
		l.state = map[string]*failState{}
	}
	f := l.state[ip]
	if f == nil {
		f = &failState{}
		l.state[ip] = f
	}
	if now.Sub(f.window) > time.Minute {
		f.window, f.count = now, 0
	}
	f.count++
	if f.count >= 10 {
		f.blocked = now.Add(time.Minute)
	}
	if now.Sub(f.logged) >= time.Minute {
		f.logged = now
		return true
	}
	return false
}
