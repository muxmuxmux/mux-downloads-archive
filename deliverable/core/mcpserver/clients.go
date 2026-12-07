package mcpserver

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	tb "most/core/toolbroker"
)

const (
	bearerPrefix       = "mux_"
	accessPrefix       = "muxat_"
	refreshPrefix      = "muxrt_"
	defaultExpiryDays  = 30
	accessTokenTTL     = time.Hour
	refreshTokenTTL    = 30 * 24 * time.Hour
	maxClients         = 32
	clientIDBytes      = 9
	credentialBytes    = 32
	secretVerifierPref = "mcp.client."
)

func randToken(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func verifier(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

func verifierKey(clientID string) string { return secretVerifierPref + clientID + ".verifier" }
func refreshKey(clientID string) string  { return secretVerifierPref + clientID + ".refresh" }

// splitToken parses "<prefix><clientID>_<secret>".
func splitToken(tok, prefix string) (clientID, secret string, ok bool) {
	rest, found := strings.CutPrefix(tok, prefix)
	if !found {
		return "", "", false
	}
	clientID, secret, ok = strings.Cut(rest, "_")
	return clientID, secret, ok && clientID != "" && secret != ""
}

func validID(id string) bool {
	if id == "" || len(id) > 32 {
		return false
	}
	for _, r := range id {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-') {
			return false
		}
	}
	return true
}

// AddClientRequest creates a named client.
type AddClientRequest struct {
	Name        string   `json:"name"`
	ExpiresDays int      `json:"expires_days"` // 0 = default 30; negative = no expiry
	Grant       tb.Grant `json:"grant"`
}

func cleanName(n string) (string, error) {
	n = strings.TrimSpace(n)
	if n == "" || len([]rune(n)) > 60 {
		return "", errors.New("a client needs a name of at most 60 characters")
	}
	return n, nil
}

func expiry(now time.Time, days int) time.Time {
	switch {
	case days < 0:
		return time.Time{}
	case days == 0:
		days = defaultExpiryDays
	}
	return now.Add(time.Duration(days) * 24 * time.Hour)
}

func checkMCPGrant(g tb.Grant) error {
	if err := g.Policy.Check(); err != nil {
		return err
	}
	for _, sc := range g.Scopes {
		if !isMuxScope(sc) {
			return errors.New("unknown scope " + string(sc))
		}
	}
	for _, t := range g.Tools {
		if !strings.HasPrefix(t, "mux.") {
			return errors.New("MCP clients can only use mux tools")
		}
	}
	return nil
}

func isMuxScope(s tb.Scope) bool {
	for _, x := range tb.ReadScopes {
		if x == s {
			return true
		}
	}
	for _, x := range tb.ActionScopes {
		if x == s {
			return true
		}
	}
	return s == tb.ScopeDiscovery
}

// AddClient creates a bearer client and returns its one-time credential.
func (s *Server) AddClient(ctx context.Context, req AddClientRequest) (*Client, string, error) {
	name, err := cleanName(req.Name)
	if err != nil {
		return nil, "", err
	}
	if err := checkMCPGrant(req.Grant); err != nil {
		return nil, "", err
	}
	all, err := s.db.clients(ctx, ``)
	if err != nil {
		return nil, "", err
	}
	if len(all) >= maxClients {
		return nil, "", errors.New("too many clients; remove one first")
	}
	now := s.now()
	c := &Client{ID: randHexID(), Name: name, Kind: "bearer", Grant: req.Grant, Created: now,
		Expires: expiry(now, req.ExpiresDays), Epoch: 1}
	cred, err := s.issueCredential(c.ID)
	if err != nil {
		return nil, "", err
	}
	if err := s.db.putClient(ctx, c); err != nil {
		_ = s.sec.Delete(verifierKey(c.ID))
		return nil, "", err
	}
	s.audit(tb.AuditEntry{Event: tb.AuditGrantChange, Source: tb.SourceMCPClient, SessionID: c.ID, Outcome: "created"})
	s.emitClients()
	return c, cred, nil
}

func randHexID() string {
	b := make([]byte, clientIDBytes)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

func (s *Server) issueCredential(clientID string) (string, error) {
	secret := randToken(credentialBytes)
	if err := s.sec.Put(verifierKey(clientID), verifier(secret)); err != nil {
		return "", err
	}
	return bearerPrefix + clientID + "_" + secret, nil
}

// UpdateClientRequest changes a client's name, grant or expiry. Nil fields are unchanged.
type UpdateClientRequest struct {
	ID          string    `json:"id"`
	Name        *string   `json:"name,omitempty"`
	Grant       *tb.Grant `json:"grant,omitempty"`
	ExpiresDays *int      `json:"expires_days,omitempty"`
}

// UpdateClient edits a client. A grant or expiry change bumps its epoch, which invalidates its
// sessions, cursors, tokens and pending proposals.
func (s *Server) UpdateClient(ctx context.Context, req UpdateClientRequest) (*Client, error) {
	s.clientMu.Lock()
	defer s.clientMu.Unlock()
	c, err := s.db.client(ctx, req.ID)
	if err != nil || c == nil {
		return nil, errors.New("no such client")
	}
	if req.Name != nil {
		if c.Name, err = cleanName(*req.Name); err != nil {
			return nil, err
		}
	}
	bump := false
	policyOnly := false
	if req.Grant != nil {
		if err := checkMCPGrant(*req.Grant); err != nil {
			return nil, err
		}
		// Approval settings alone apply from the next call without ending the session.
		policyOnly = sameGrantIgnoringPolicy(c.Grant, *req.Grant)
		bump = !policyOnly
		c.Grant = *req.Grant
	}
	if req.ExpiresDays != nil {
		c.Expires, bump = expiry(s.now(), *req.ExpiresDays), true
	}
	if bump {
		c.Epoch++
	}
	if err := s.db.putClient(ctx, c); err != nil {
		return nil, err
	}
	if bump {
		s.invalidate(c.ID)
		s.audit(tb.AuditEntry{Event: tb.AuditGrantChange, Source: tb.SourceMCPClient, SessionID: c.ID, Outcome: "updated"})
	} else if policyOnly {
		s.applyPolicy(c.ID, c.Grant.Policy)
	}
	s.emitClients()
	return c, nil
}

func sameGrantIgnoringPolicy(a, b tb.Grant) bool {
	a.Policy, b.Policy = nil, nil
	ja, _ := json.Marshal(a)
	jb, _ := json.Marshal(b)
	return string(ja) == string(jb)
}

// EffectivePolicy keeps legacy allowed groups and treats proposal settings as denied.
func EffectivePolicy(policy tb.Policy) tb.Policy {
	out := policy.Full()
	for group, decision := range out {
		if decision == tb.DecisionAsk {
			out[group] = tb.DecisionNever
		}
	}
	delete(out, tb.GroupPhone)
	return out
}

// SetClientPolicy changes one action group for a named client.
func (s *Server) SetClientPolicy(ctx context.Context, id string, group tb.Group, decision tb.Decision) (*Client, error) {
	return s.SetClientPolicies(ctx, id, []tb.Group{group}, decision)
}

// SetClientPolicies applies one explicit decision to the groups selected in the host UI.
func (s *Server) SetClientPolicies(ctx context.Context, id string, groups []tb.Group, decision tb.Decision) (*Client, error) {
	s.clientMu.Lock()
	defer s.clientMu.Unlock()
	if len(groups) == 0 || (decision != tb.DecisionAllow && decision != tb.DecisionNever) {
		return nil, errors.New("choose action groups and Allow or Don't allow")
	}
	c, err := s.db.client(ctx, id)
	if err != nil || c == nil || c.Revoked {
		return nil, errors.New("no such client")
	}
	pol := EffectivePolicy(c.Grant.Policy)
	for _, group := range groups {
		if !group.Valid() || group == tb.GroupPhone {
			return nil, errors.New("action group is unavailable to MCP clients")
		}
		pol[group] = decision
	}
	c.Grant.Policy = pol
	if err := s.db.putClient(ctx, c); err != nil {
		return nil, err
	}
	s.applyPolicy(id, pol)
	s.audit(tb.AuditEntry{Event: tb.AuditGrantChange, Source: tb.SourceMCPClient, SessionID: id, Outcome: "policy"})
	s.emitClients()
	return c, nil
}

// applyPolicy updates a live broker session's policy.
func (s *Server) applyPolicy(clientID string, pol tb.Policy) {
	s.mu.Lock()
	ss := s.sessions[clientID]
	s.mu.Unlock()
	if ss != nil {
		_ = s.broker.SetPolicy(ss.p, EffectivePolicy(pol))
	}
}

// RotateClient issues a new credential; the old one, sessions and tokens stop working. The
// client keeps its identity and chat.
func (s *Server) RotateClient(ctx context.Context, id string) (string, error) {
	s.clientMu.Lock()
	defer s.clientMu.Unlock()
	c, err := s.db.client(ctx, id)
	if err != nil || c == nil || c.Revoked {
		return "", errors.New("no such client")
	}
	c.Epoch++
	if err := s.db.putClient(ctx, c); err != nil {
		return "", err
	}
	_ = s.sec.Delete(refreshKey(id))
	s.invalidate(id)
	cred := ""
	if c.Kind == "bearer" {
		if cred, err = s.issueCredential(id); err != nil {
			return "", err
		}
	}
	s.audit(tb.AuditEntry{Event: tb.AuditGrantChange, Source: tb.SourceMCPClient, SessionID: id, Outcome: "rotated"})
	s.emitClients()
	return cred, nil
}

// RevokeClient stops a client for good. Its history stays readable until deleted.
func (s *Server) RevokeClient(ctx context.Context, id string) error {
	s.clientMu.Lock()
	defer s.clientMu.Unlock()
	c, err := s.db.client(ctx, id)
	if err != nil || c == nil {
		return errors.New("no such client")
	}
	c.Revoked = true
	c.Epoch++
	if err := s.db.putClient(ctx, c); err != nil {
		return err
	}
	_ = s.sec.Delete(verifierKey(id))
	_ = s.sec.Delete(refreshKey(id))
	s.invalidate(id)
	s.audit(tb.AuditEntry{Event: tb.AuditRevoked, Source: tb.SourceMCPClient, SessionID: id, Outcome: "ok"})
	s.emitClients()
	return nil
}

// DeleteClient revokes a client and removes it with its chat.
func (s *Server) DeleteClient(ctx context.Context, id string) error {
	if err := s.RevokeClient(ctx, id); err != nil {
		return err
	}
	if err := s.db.deleteClient(ctx, id); err != nil {
		return err
	}
	if err := s.db.DeleteOwnerDrafts(ctx, DraftOwner(string(tb.SourceMCPClient), id)); err != nil {
		return err
	}
	s.emitClients()
	return nil
}

// Clients lists the clients with their connection state.
func (s *Server) Clients(ctx context.Context) ([]*Client, error) {
	cs, err := s.db.clients(ctx, ``)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	for _, c := range cs {
		_, c.Connected = s.connected[c.ID]
	}
	s.mu.Unlock()
	if cs == nil {
		cs = []*Client{}
	}
	return cs, nil
}

// errAuth is every authentication failure; the response never says which part failed.
var errAuth = errors.New("unauthorized")

// authenticate resolves an Authorization header to a live client.
func (s *Server) authenticate(ctx context.Context, header string) (*Client, error) {
	tok, ok := strings.CutPrefix(header, "Bearer ")
	if !ok {
		return nil, errAuth
	}
	tok = strings.TrimSpace(tok)
	var c *Client
	switch {
	case strings.HasPrefix(tok, accessPrefix):
		id, _, ok := splitToken(tok, accessPrefix)
		if !ok || !validID(id) {
			return nil, errAuth
		}
		s.mu.Lock()
		at, found := s.access[verifier(tok)]
		s.mu.Unlock()
		if !found || at.clientID != id || !s.now().Before(at.expires) {
			return nil, errAuth
		}
		cl, err := s.db.client(ctx, id)
		if err != nil || cl == nil || cl.Epoch != at.epoch {
			return nil, errAuth
		}
		c = cl
	case strings.HasPrefix(tok, bearerPrefix):
		id, secret, ok := splitToken(tok, bearerPrefix)
		if !ok || !validID(id) {
			return nil, errAuth
		}
		want, err := s.sec.Get(verifierKey(id))
		got := verifier(secret)
		if err != nil || want == "" || subtle.ConstantTimeCompare([]byte(want), []byte(got)) != 1 {
			return nil, errAuth
		}
		cl, err := s.db.client(ctx, id)
		if err != nil || cl == nil || cl.Kind != "bearer" {
			return nil, errAuth
		}
		c = cl
	default:
		return nil, errAuth
	}
	if c.Revoked || (!c.Expires.IsZero() && !s.now().Before(c.Expires)) {
		return nil, errAuth
	}
	return c, nil
}

// principal returns the broker principal for a client at its current epoch, opening or updating
// the broker session as needed.
func (s *Server) principal(ctx context.Context, c *Client) (tb.Principal, error) {
	s.clientMu.Lock()
	defer s.clientMu.Unlock()
	current, err := s.db.client(ctx, c.ID)
	if err != nil || current == nil || current.Revoked || current.Epoch != c.Epoch {
		return tb.Principal{}, errAuth
	}
	c = current
	s.mu.Lock()
	defer s.mu.Unlock()
	g := c.Grant
	g.Policy = EffectivePolicy(g.Policy)
	g.Expires = c.Expires
	if ss, ok := s.sessions[c.ID]; ok {
		if ss.epoch == c.Epoch {
			if p, ok := s.broker.Current(ss.p.SessionKey()); ok {
				return p, nil
			}
		} else if p, err := s.broker.Update(ss.p, g); err == nil {
			s.sessions[c.ID] = &brokerSession{p: p, epoch: c.Epoch}
			return p, nil
		}
		s.broker.Close(ss.p)
		delete(s.sessions, c.ID)
	}
	p, err := s.broker.Open(tb.Session{Source: tb.SourceMCPClient, ID: c.ID, Grant: g})
	if err != nil {
		return tb.Principal{}, err
	}
	s.sessions[c.ID] = &brokerSession{p: p, epoch: c.Epoch}
	return p, nil
}

// invalidate closes a client's broker session, MCP sessions and access tokens.
func (s *Server) invalidate(clientID string) {
	s.mu.Lock()
	ss := s.sessions[clientID]
	delete(s.sessions, clientID)
	for k, at := range s.access {
		if at.clientID == clientID {
			delete(s.access, k)
		}
	}
	for k, m := range s.mcpSessions {
		if m.clientID == clientID {
			delete(s.mcpSessions, k)
		}
	}
	delete(s.connected, clientID)
	s.mu.Unlock()
	if ss != nil {
		s.broker.Close(ss.p)
	}
}

// DraftOwner is the owner key of a session's drafts.
func DraftOwner(source, sessionID string) string { return source + ":" + sessionID }

// ForgetProfile removes a deleted profile from every client's grant (bumping its epoch when it
// held the profile) and deletes the drafts saved in that profile.
func (s *Server) ForgetProfile(ctx context.Context, profileID string) error {
	return s.forget(ctx, func(g *tb.Grant) bool {
		n := len(g.Profiles)
		g.Profiles = slices.DeleteFunc(g.Profiles, func(p string) bool { return p == profileID })
		return len(g.Profiles) != n
	}, func() error { return s.db.deleteProfileDrafts(ctx, profileID) })
}

// ForgetAccount removes a removed account from every client's explicit account allowlist.
func (s *Server) ForgetAccount(ctx context.Context, accountID string) error {
	return s.forget(ctx, func(g *tb.Grant) bool {
		n := len(g.Accounts)
		g.Accounts = slices.DeleteFunc(g.Accounts, func(a string) bool { return a == accountID })
		return len(g.Accounts) != n
	}, nil)
}

func (s *Server) forget(ctx context.Context, edit func(*tb.Grant) bool, after func() error) error {
	s.clientMu.Lock()
	defer s.clientMu.Unlock()
	cs, err := s.db.clients(ctx, ``)
	if err != nil {
		return err
	}
	changed := false
	for _, c := range cs {
		if !edit(&c.Grant) {
			continue
		}
		c.Epoch++
		if err := s.db.putClient(ctx, c); err != nil {
			return err
		}
		s.invalidate(c.ID)
		s.audit(tb.AuditEntry{Event: tb.AuditGrantChange, Source: tb.SourceMCPClient, SessionID: c.ID, Outcome: "scope_removed"})
		changed = true
	}
	if after != nil {
		if err := after(); err != nil {
			return err
		}
	}
	if changed {
		s.emitClients()
	}
	return nil
}
