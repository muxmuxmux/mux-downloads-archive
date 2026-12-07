package mcpserver

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"

	tb "most/core/toolbroker"
)

// DefaultPort is the server's TCP port on every bound address.
const DefaultPort = 47630

const (
	schemeHTTPS = "https"
	schemeHTTP  = "http"
)

// Config is the user's server configuration (mcp-server.md "Transport", "Availability").
type Config struct {
	Enabled bool `json:"enabled"`
	// LAN binds LANAddress on the selected Wi-Fi interface in addition to loopback.
	LAN        bool   `json:"lan"`
	Interface  string `json:"interface,omitempty"`
	LANAddress string `json:"lan_address,omitempty"`
	// Availability is "foreground" (default) or "background".
	Availability string `json:"availability"`
	Port         int    `json:"port,omitempty"`
	// Scheme is HTTPS by default. HTTP is available only on loopback.
	Scheme string `json:"scheme"`
}

func (c Config) port() int {
	if c.Port > 0 && c.Port < 65536 {
		return c.Port
	}
	return DefaultPort
}

// Status is what the server panel shows.
type Status struct {
	Config
	Active      bool     `json:"active"`    // the host allows serving now (visible app or background service)
	Listening   []string `json:"listening"` // bound addresses
	URL         string   `json:"url,omitempty"`
	LANURL      string   `json:"lan_url,omitempty"`
	Fingerprint string   `json:"fingerprint,omitempty"`
	BindError   string   `json:"bind_error,omitempty"`
}

// Options configure a server.
type Options struct {
	Broker  *tb.Broker
	DB      *DB
	Secrets Secrets
	// Audit is the broker's audit ring; the server persists it and loads it on start.
	Audit *tb.MemoryAudit
	Now   func() time.Time
	// Emit sends a host event ("mcp.status", "mcp.activity", "mcp.proposal", "mcp.oauth.request",
	// "mcp.clients").
	Emit func(kind string, payload any)
	// Version is reported as serverInfo.version.
	Version string
	// Logf receives operational messages without secrets or payloads.
	Logf func(format string, args ...any)
}

type brokerSession struct {
	p     tb.Principal
	epoch int64
}

type accessToken struct {
	clientID string
	epoch    int64
	expires  time.Time
}

type mcpSession struct {
	clientID string
	created  time.Time
	lastSeen time.Time
}

// Server is the MCP server.
type Server struct {
	broker *tb.Broker
	db     *DB
	sec    Secrets
	auditR *tb.MemoryAudit
	opts   Options
	now    func() time.Time

	rebindMu    sync.Mutex
	clientMu    sync.Mutex // serializes client grant edits and broker session creation
	mu          sync.Mutex
	cfg         Config
	active      bool
	cert        *Certificate
	listeners   []*http.Server
	listening   []string
	bindErr     string
	sessions    map[string]*brokerSession // client ID -> broker session
	access      map[string]accessToken    // token verifier -> access token
	mcpSessions map[string]*mcpSession    // Mcp-Session-Id -> session
	connected   map[string]time.Time      // client ID -> last request
	oauth       *oauthState
	limits      *authLimiter
	calls       chan struct{}
}

// New opens the server state. It starts off; Apply and SetActive control the listener.
func New(ctx context.Context, opts Options) (*Server, error) {
	if opts.Broker == nil || opts.DB == nil || opts.Secrets == nil {
		return nil, errors.New("mcpserver needs a broker, a database and a secret store")
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Emit == nil {
		opts.Emit = func(string, any) {}
	}
	if opts.Logf == nil {
		opts.Logf = func(string, ...any) {}
	}
	s := &Server{broker: opts.Broker, db: opts.DB, sec: opts.Secrets, auditR: opts.Audit, opts: opts, now: opts.Now,
		sessions: map[string]*brokerSession{}, access: map[string]accessToken{}, mcpSessions: map[string]*mcpSession{},
		connected: map[string]time.Time{}, oauth: newOAuthState(), limits: newAuthLimiter(),
		calls: make(chan struct{}, tb.GlobalMCPConcurrency)}
	raw, err := s.db.meta(ctx, "config")
	if err != nil {
		return nil, err
	}
	if raw != "" {
		_ = json.Unmarshal([]byte(raw), &s.cfg)
	}
	if s.cfg.Scheme != schemeHTTP || s.cfg.LAN {
		s.cfg.Scheme = schemeHTTPS
	}
	if s.cfg.Availability == "" {
		s.cfg.Availability = "foreground"
	}
	if s.auditR != nil {
		entries, err := s.db.loadAudit(ctx)
		if err == nil {
			s.auditR.Load(entries, s.now())
		}
		s.auditR.OnAppend = func(e tb.AuditEntry) {
			if e.Source == tb.SourceMCPClient || e.Source == "" {
				_ = s.db.appendAudit(context.Background(), e)
			}
		}
	}
	return s, nil
}

// Observe receives broker activity and records MCP client activity in the client's chat.
func (s *Server) Observe(a tb.Activity) {
	if a.Source != tb.SourceMCPClient {
		return
	}
	e := entryFor(a)
	if e == nil {
		return
	}
	if err := s.db.addEntry(context.Background(), e, s.now()); err != nil {
		s.opts.Logf("mcp: store activity: %v", err)
		return
	}
	s.opts.Emit("mcp.activity", e)
	if e.Proposal != nil {
		s.opts.Emit("mcp.proposal", e.Proposal)
	}
}

func (s *Server) audit(e tb.AuditEntry) {
	if e.Time.IsZero() {
		e.Time = s.now()
	}
	s.broker.Audit().Append(e)
}

func (s *Server) emitClients() {
	cs, err := s.Clients(context.Background())
	if err == nil {
		s.opts.Emit("mcp.clients", cs)
	}
}

// Config returns the stored configuration.
func (s *Server) Config() Config {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg
}

// Apply stores a new configuration and rebinds. Turning the server off disconnects every client
// and cancels outstanding proposals.
func (s *Server) Apply(ctx context.Context, cfg Config) (Status, error) {
	switch cfg.Scheme {
	case "":
		cfg.Scheme = schemeHTTPS
	case schemeHTTPS:
	case schemeHTTP:
		if cfg.LAN {
			return s.Status(), errors.New("turn off LAN access to use HTTP")
		}
	default:
		return s.Status(), errors.New("choose HTTP or HTTPS")
	}
	if cfg.Availability != "background" {
		cfg.Availability = "foreground"
	}
	if cfg.LAN {
		ip := net.ParseIP(cfg.LANAddress)
		if ip == nil || !eligibleLAN(ip) {
			return s.Status(), errors.New("choose a Wi-Fi network address for LAN access")
		}
	}
	b, _ := json.Marshal(cfg)
	if err := s.db.setMeta(ctx, "config", string(b)); err != nil {
		return s.Status(), err
	}
	s.mu.Lock()
	wasOn := s.cfg.Enabled
	s.cfg = cfg
	s.mu.Unlock()
	if wasOn && !cfg.Enabled {
		s.disconnectAll()
	}
	s.rebind()
	return s.Status(), nil
}

// SetActive tells the server whether the host currently allows serving: the app is visible with
// the screen on and unlocked, or the user started Background access.
func (s *Server) SetActive(active bool) Status {
	s.mu.Lock()
	changed := s.active != active
	s.active = active
	s.mu.Unlock()
	if changed {
		s.rebind()
	}
	return s.Status()
}

// Close stops listening and closes every client session.
func (s *Server) Close() {
	s.mu.Lock()
	s.active = false
	s.mu.Unlock()
	s.rebind()
	s.disconnectAll()
}

func (s *Server) disconnectAll() {
	s.mu.Lock()
	ids := make([]string, 0, len(s.sessions))
	for id := range s.sessions {
		ids = append(ids, id)
	}
	s.mu.Unlock()
	for _, id := range ids {
		s.invalidate(id)
	}
	s.mu.Lock()
	s.mcpSessions = map[string]*mcpSession{}
	s.access = map[string]accessToken{}
	s.connected = map[string]time.Time{}
	s.mu.Unlock()
}

// Status reports the listener state.
func (s *Server) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := Status{Config: s.cfg, Active: s.active, Listening: append([]string{}, s.listening...), BindError: s.bindErr}
	if s.cfg.Scheme == schemeHTTPS && s.cert != nil {
		st.Fingerprint = s.cert.Fingerprint
	}
	if len(s.listening) > 0 {
		st.URL = s.cfg.Scheme + "://127.0.0.1:" + strconv.Itoa(s.cfg.port()) + "/mcp"
		if s.cfg.LAN && s.cfg.LANAddress != "" {
			st.LANURL = s.cfg.Scheme + "://" + net.JoinHostPort(s.cfg.LANAddress, strconv.Itoa(s.cfg.port())) + "/mcp"
		}
	}
	return st
}

// CertificatePEM returns the current certificate, creating it if needed.
func (s *Server) CertificatePEM() (string, string, error) {
	s.mu.Lock()
	cfg := s.cfg
	s.mu.Unlock()
	if cfg.Scheme == schemeHTTP {
		return "", "", errors.New("the HTTP listener does not use a certificate")
	}
	c, err := loadOrCreateCert(s.sec, lanIPs(cfg), s.now())
	if err != nil {
		return "", "", err
	}
	s.mu.Lock()
	s.cert = c
	s.mu.Unlock()
	return c.PEM, c.Fingerprint, nil
}

func lanIPs(cfg Config) []net.IP {
	if !cfg.LAN {
		return nil
	}
	if ip := net.ParseIP(cfg.LANAddress); ip != nil {
		return []net.IP{ip}
	}
	return nil
}

// rebind closes the current listeners and opens the configured ones when enabled and active.
func (s *Server) rebind() {
	s.rebindMu.Lock()
	defer func() {
		s.rebindMu.Unlock()
		s.opts.Emit("mcp.status", s.Status())
	}()
	s.mu.Lock()
	old := s.listeners
	s.listeners, s.listening, s.bindErr = nil, nil, ""
	cfg, active := s.cfg, s.active
	s.mu.Unlock()
	for _, srv := range old {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = srv.Shutdown(ctx)
		cancel()
	}
	if !cfg.Enabled || !active {
		return
	}
	var cert *Certificate
	if cfg.Scheme == schemeHTTPS {
		var err error
		cert, err = loadOrCreateCert(s.sec, lanIPs(cfg), s.now())
		if err != nil {
			s.mu.Lock()
			s.bindErr = "certificate: " + err.Error()
			s.mu.Unlock()
			return
		}
	}
	addrs := []string{net.JoinHostPort("127.0.0.1", strconv.Itoa(cfg.port()))}
	if cfg.LAN && cfg.LANAddress != "" {
		addrs = append(addrs, net.JoinHostPort(cfg.LANAddress, strconv.Itoa(cfg.port())))
	}
	var servers []*http.Server
	var bound []string
	var bindErrs []string
	for _, addr := range addrs {
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			bindErrs = append(bindErrs, fmt.Sprintf("%s: %v", addr, err))
			continue
		}
		srv := &http.Server{
			Handler:           s.handler(cfg),
			ReadHeaderTimeout: 10 * time.Second,
			ReadTimeout:       30 * time.Second,
			WriteTimeout:      approvalDeadline + 30*time.Second,
			IdleTimeout:       90 * time.Second,
			MaxHeaderBytes:    32 << 10,
			ErrorLog:          nil,
		}
		ln = limitListener(ln, 32)
		if cert != nil {
			srv.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{cert.TLS}}
			ln = tls.NewListener(ln, srv.TLSConfig)
		}
		go func() { _ = srv.Serve(ln) }()
		servers = append(servers, srv)
		bound = append(bound, addr)
	}
	s.mu.Lock()
	s.cert, s.listeners, s.listening = cert, servers, bound
	if len(bindErrs) > 0 {
		s.bindErr = fmt.Sprint(bindErrs)
	}
	s.mu.Unlock()
}

// eligibleLAN accepts private IPv4 and unique-local IPv6 addresses only.
func eligibleLAN(ip net.IP) bool {
	if ip.IsLoopback() || ip.IsUnspecified() || ip.IsMulticast() {
		return false
	}
	return ip.IsPrivate()
}

// Interface is one eligible network interface.
type Interface struct {
	Name      string   `json:"name"`
	Addresses []string `json:"addresses"`
}

// Interfaces lists up, non-loopback interfaces with private addresses, excluding cellular, VPN,
// tunnel and hotspot interfaces by name. Hosts that cannot enumerate interfaces (Android 11+)
// pass the Wi-Fi address themselves.
func Interfaces() ([]Interface, error) {
	ifs, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	out := []Interface{}
	for _, it := range ifs {
		if it.Flags&net.FlagUp == 0 || it.Flags&net.FlagLoopback != 0 || excludedIface(it.Name) {
			continue
		}
		addrs, err := it.Addrs()
		if err != nil {
			continue
		}
		var ips []string
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok && eligibleLAN(n.IP) && n.IP.To4() != nil {
				ips = append(ips, n.IP.String())
			}
		}
		if len(ips) > 0 {
			out = append(out, Interface{Name: it.Name, Addresses: ips})
		}
	}
	return out, nil
}

func excludedIface(name string) bool {
	for _, p := range []string{"rmnet", "ccmni", "pdp", "tun", "utun", "ppp", "ipsec", "wg", "ap", "swlan", "bridge", "docker", "veth", "awdl", "llw", "anpi", "gif", "stf", "vmnet"} {
		if len(name) >= len(p) && name[:len(p)] == p {
			return true
		}
	}
	return false
}
