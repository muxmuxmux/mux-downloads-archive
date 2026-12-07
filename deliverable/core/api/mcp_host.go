package api

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"most/core/mcpserver"
	"most/core/store"
	tb "most/core/toolbroker"
)

// mcpHost is Core's trusted-host state for the MCP server (mcp-server.md).
type mcpHost struct {
	mu    sync.Mutex
	audit *tb.MemoryAudit
	// observers receive broker activity: the MCP server's client chats and the mux assistant.
	observers []func(tb.Activity)
	server    *mcpserver.Server
	db        *mcpserver.DB
	openErr   error
	closed    bool
	// visible is the app's on-screen state (app.visible); background is set while the host runs
	// Background access (Android's ongoing notification, the running Mac app).
	visible    bool
	background bool
	// sendText replaces the composer send path in tests.
	sendText func(convID int64, profileID, text, replyTo string) (*store.Item, error)
	// emailSenders and sendEmail replace the verified senders and the compose path in tests.
	emailSenders func(profileID string) ([]emailAccountInfo, error)
	sendEmail    func(ctx context.Context, e *emailDetail) (*store.Item, error)
	// sendFeedback replaces the feedback report's email send in tests.
	sendFeedback func(ctx context.Context, accountID, subject string, rep *feedbackReport) (*store.Item, error)
	// feedback holds built feedback reports between the card and the tap, by exact call.
	feedback map[string]*feedbackReport
	// messageAction replaces react, edit and delete in tests.
	messageAction func(action string, convID int64, nativeID, value string) error
	features      func(convID int64) (*Features, error)
	sendBlast     func(groupID int64, body string) (int64, error)
	calendarWrite func(w calendarWrite) (calendarWriteDone, error)
	calendarWaits map[string]chan calendarWriteDone
	saveBlast     func(p blastGroupParams) (int64, error)
	// availMu serializes availability changes so the last one wins.
	availMu sync.Mutex
}

func (c *Core) mcpAuditSink() tb.AuditSink {
	c.mcp.mu.Lock()
	defer c.mcp.mu.Unlock()
	if c.mcp.audit == nil {
		c.mcp.audit = tb.NewMemoryAudit()
	}
	return c.mcp.audit
}

// AddBrokerObserver registers a trusted host observer of broker activity.
func (c *Core) AddBrokerObserver(f func(tb.Activity)) {
	c.mcp.mu.Lock()
	c.mcp.observers = append(c.mcp.observers, f)
	c.mcp.mu.Unlock()
}

func (c *Core) mcpObserve(a tb.Activity) {
	c.mcp.mu.Lock()
	obs := append([]func(tb.Activity){}, c.mcp.observers...)
	srv := c.mcp.server
	c.mcp.mu.Unlock()
	if srv != nil {
		srv.Observe(a)
	}
	for _, f := range obs {
		f(a)
	}
}

// mcpServer opens the MCP server state on first use. The listener stays closed until the user
// turns the server on and the host reports that it may serve.
func (c *Core) mcpServer() (*mcpserver.Server, error) {
	c.mcp.mu.Lock()
	defer c.mcp.mu.Unlock()
	if c.mcp.closed {
		return nil, errors.New("Core is shutting down")
	}
	if c.mcp.server != nil || c.mcp.openErr != nil {
		return c.mcp.server, c.mcp.openErr
	}
	if c.secrets == nil {
		return nil, errors.New("the secret store is not open")
	}
	mcpserver.Instructions = MCPServerInstructions
	db, err := mcpserver.OpenDB(c.ctx, "sqlite3-fk-wal", filepath.Join(c.cfg.DataDir, "mcp.db"))
	if err != nil {
		c.mcp.openErr = err
		return nil, err
	}
	if c.mcp.audit == nil {
		c.mcp.audit = tb.NewMemoryAudit()
	}
	srv, err := mcpserver.New(c.ctx, mcpserver.Options{Broker: c.broker, DB: db, Secrets: c.secrets, Audit: c.mcp.audit,
		Now: c.now, Version: Version,
		Emit: func(kind string, payload any) {
			c.publish(map[string]any{"type": kind, "data": payload})
			// The client rows in the Inbox follow connections, proposals and client changes.
			e, _ := payload.(*mcpserver.Entry)
			if kind == "mcp.proposal" || kind == "mcp.clients" || (e != nil && e.Kind == "connected") {
				c.publishHubChanged()
			}
		},
		Logf: func(format string, args ...any) { c.log.Info().Msgf(format, args...) }})
	if err != nil {
		_ = db.Close()
		c.mcp.openErr = err
		return nil, err
	}
	c.mcp.server, c.mcp.db = srv, db
	return srv, nil
}

// mcpAvailabilityChanged recomputes whether the server may serve: while the app is visible, or
// with Background access while the host's background mode runs (mcp-server.md "Availability").
// It opens the server state only when it already exists on disk.
func (c *Core) mcpAvailabilityChanged() {
	c.mcp.availMu.Lock()
	defer c.mcp.availMu.Unlock()
	c.mcp.mu.Lock()
	srv, visible, bg, closed := c.mcp.server, c.mcp.visible, c.mcp.background, c.mcp.closed
	c.mcp.mu.Unlock()
	if closed {
		return
	}
	if srv == nil {
		if _, err := os.Stat(filepath.Join(c.cfg.DataDir, "mcp.db")); err != nil {
			return
		}
		var err error
		if srv, err = c.mcpServer(); err != nil {
			return
		}
	}
	cfg := srv.Config()
	srv.SetActive(visible || (cfg.Availability == "background" && bg))
}

// mcpSetVisible records app.visible for the MCP server.
func (c *Core) mcpSetVisible(visible bool) {
	c.mcp.mu.Lock()
	c.mcp.visible = visible
	c.mcp.mu.Unlock()
	go c.mcpAvailabilityChanged()
}

// mcpForget drops a deleted profile or removed account from MCP grants and drafts. It touches
// the server state only when it exists.
func (c *Core) mcpForget(profileID, accountID string) {
	if _, err := os.Stat(filepath.Join(c.cfg.DataDir, "mcp.db")); err != nil {
		return
	}
	srv, err := c.mcpServer()
	if err != nil {
		return
	}
	if profileID != "" {
		if err := srv.ForgetProfile(c.ctx, profileID); err != nil {
			c.log.Warn().Err(err).Msg("MCP grants kept a deleted profile")
		}
	}
	if accountID != "" {
		if err := srv.ForgetAccount(c.ctx, accountID); err != nil {
			c.log.Warn().Err(err).Msg("MCP grants kept a removed account")
		}
	}
}

// MCPClientThreadKind is the Inbox row kind of an MCP client's activity chat. Its thread ID is
// "mcp:<client ID>"; it is not a Store thread, so pins, labels, archive and search never see it.
const MCPClientThreadKind = "mcp_client"

// withMCPClientThreads adds each connected MCP client's chat to the unfiltered Inbox, after the
// pinned rows, in activity order (mcp-server.md "Client activity chats").
func (c *Core) withMCPClientThreads(ctx context.Context, f store.HubFilter, threads []*store.Thread) []*store.Thread {
	if !f.IsHubList() || len(f.Networks)+len(f.AccountIDs)+len(f.Kinds)+len(f.LabelIDs)+len(f.Repos)+len(f.Spaces)+len(f.TrackingTypes) > 0 ||
		f.MutedOnly || f.MentionsOnly || f.HasDraft {
		return threads
	}
	if _, err := os.Stat(filepath.Join(c.cfg.DataDir, "mcp.db")); err != nil {
		return threads
	}
	srv, err := c.mcpServer()
	if err != nil {
		return threads
	}
	sums, err := srv.ClientSummaries(ctx)
	if err != nil || len(sums) == 0 {
		return threads
	}
	var rows []*store.Thread
	for _, s := range sums {
		if f.UnreadOnly && s.Pending == 0 {
			continue
		}
		rows = append(rows, &store.Thread{ID: "mcp:" + s.ID, Kind: MCPClientThreadKind, Title: s.Name,
			Networks: []string{}, AccountIDs: []string{}, ConversationIDs: []int64{},
			LastActivityTS: s.Last.UnixMilli(), UnreadCount: s.Pending, Preview: s.Preview})
	}
	sort.SliceStable(rows, func(a, b int) bool { return rows[a].LastActivityTS > rows[b].LastActivityTS })
	out := make([]*store.Thread, 0, len(threads)+len(rows))
	i := 0
	for i < len(threads) && threads[i].Pinned {
		out = append(out, threads[i])
		i++
	}
	rest := threads[i:]
	for len(rest) > 0 || len(rows) > 0 {
		switch {
		case len(rows) == 0:
			out, rest = append(out, rest...), nil
		case len(rest) == 0 || (!rest[0].Muted && rows[0].LastActivityTS >= rest[0].LastActivityTS) || rest[0].Muted:
			out, rows = append(out, rows[0]), rows[1:]
		default:
			out, rest = append(out, rest[0]), rest[1:]
		}
	}
	return out
}

// closeMCP stops the listener and closes the server database (Core shutdown).
func (c *Core) closeMCP() {
	c.mcp.mu.Lock()
	srv, db := c.mcp.server, c.mcp.db
	c.mcp.server, c.mcp.db, c.mcp.closed = nil, nil, true
	c.mcp.mu.Unlock()
	if srv != nil {
		srv.Close()
	}
	if db != nil {
		_ = db.Close()
	}
}

// handleMCP serves the trusted app's mcp.* methods. MCP clients never reach Core RPC.
func (c *Core) handleMCP(method string, params json.RawMessage) (any, bool, error) {
	if !strings.HasPrefix(method, "mcp.") {
		return nil, false, nil
	}
	if method == "mcp.background" {
		// Recorded before opening anything: a host reports its background mode even when the
		// server was never set up, and that must not create the server's state.
		p, err := parse[struct {
			Running bool `json:"running"`
		}](params)
		if err != nil {
			return nil, true, err
		}
		c.mcp.mu.Lock()
		c.mcp.background = p.Running
		c.mcp.mu.Unlock()
		c.mcpAvailabilityChanged()
		return map[string]bool{"running": p.Running}, true, nil
	}
	if method == "mcp.calendar.write_done" {
		d, err := parse[calendarWriteDone](params)
		if err != nil {
			return nil, true, err
		}
		return map[string]bool{"delivered": c.mcpCalendarWriteDone(d)}, true, nil
	}
	srv, err := c.mcpServer()
	if err != nil {
		return nil, true, err
	}
	ctx := c.ctx
	switch method {
	case "mcp.status":
		return srv.Status(), true, nil
	case "mcp.configure":
		cfg, err := parse[mcpserver.Config](params)
		if err != nil {
			return nil, true, err
		}
		if _, err := srv.Apply(ctx, cfg); err != nil {
			return srv.Status(), true, err
		}
		c.mcpAvailabilityChanged()
		return srv.Status(), true, nil
	case "mcp.interfaces":
		ifs, err := mcpserver.Interfaces()
		return ifs, true, err
	case "mcp.clients":
		cs, err := srv.Clients(ctx)
		return cs, true, err
	case "mcp.client.add":
		req, err := parse[mcpserver.AddClientRequest](params)
		if err != nil {
			return nil, true, err
		}
		cl, cred, err := srv.AddClient(ctx, req)
		if err != nil {
			return nil, true, err
		}
		return map[string]any{"client": cl, "credential": cred}, true, nil
	case "mcp.client.update":
		req, err := parse[mcpserver.UpdateClientRequest](params)
		if err != nil {
			return nil, true, err
		}
		cl, err := srv.UpdateClient(ctx, req)
		return cl, true, err
	case "mcp.client.rotate", "mcp.client.revoke", "mcp.client.delete", "mcp.activity.clear", "mcp.proposals":
		p, err := parse[struct {
			ID string `json:"id"`
		}](params)
		if err != nil {
			return nil, true, err
		}
		switch method {
		case "mcp.client.rotate":
			cred, err := srv.RotateClient(ctx, p.ID)
			return map[string]any{"credential": cred}, true, err
		case "mcp.client.revoke":
			return nil, true, srv.RevokeClient(ctx, p.ID)
		case "mcp.client.delete":
			return nil, true, srv.DeleteClient(ctx, p.ID)
		case "mcp.activity.clear":
			return nil, true, srv.ClearActivity(ctx, p.ID)
		default:
			return srv.Proposals(p.ID), true, nil
		}
	case "mcp.activity":
		p, err := parse[struct {
			ID     string `json:"id"`
			Before int64  `json:"before"`
			Limit  int    `json:"limit"`
		}](params)
		if err != nil {
			return nil, true, err
		}
		es, err := srv.Activity(ctx, p.ID, p.Before, p.Limit)
		return es, true, err
	case "mcp.proposal.approve", "mcp.proposal.decline":
		p, err := parse[struct {
			OperationID string `json:"operation_id"`
		}](params)
		if err != nil {
			return nil, true, err
		}
		if method == "mcp.proposal.decline" {
			return nil, true, srv.DeclineProposal(p.OperationID)
		}
		res, err := srv.ApproveProposal(context.WithoutCancel(ctx), p.OperationID)
		return res, true, err
	case "mcp.client.policy":
		p, err := parse[struct {
			ID       string      `json:"id"`
			Group    tb.Group    `json:"group"`
			Groups   []tb.Group  `json:"groups"`
			Decision tb.Decision `json:"decision"`
		}](params)
		if err != nil {
			return nil, true, err
		}
		if p.Group != "" && len(p.Groups) == 0 {
			p.Groups = []tb.Group{p.Group}
		}
		cl, err := srv.SetClientPolicies(ctx, p.ID, p.Groups, p.Decision)
		if err != nil {
			return nil, true, err
		}
		return map[string]any{"client": cl, "policy": mcpserver.EffectivePolicy(cl.Grant.Policy)}, true, nil
	case "mcp.oauth.pending":
		return srv.PendingOAuth(), true, nil
	case "mcp.oauth.decide":
		p, err := parse[struct {
			ID      string `json:"id"`
			Approve bool   `json:"approve"`
			mcpserver.AddClientRequest
		}](params)
		if err != nil {
			return nil, true, err
		}
		cl, err := srv.DecideOAuth(ctx, p.ID, p.Approve, p.AddClientRequest)
		return cl, true, err
	case "mcp.audit":
		return srv.Audit(), true, nil
	case "mcp.audit.clear":
		return nil, true, srv.ClearAudit(ctx)
	case "mcp.cert.export":
		pem, fp, err := srv.CertificatePEM()
		return map[string]string{"pem": pem, "fingerprint": fp}, true, err
	}
	return nil, true, errors.New("unknown method " + method)
}
