package mcpserver

import (
	"context"
	"encoding/json"
	"regexp"
	"time"

	tb "most/core/toolbroker"
)

const (
	activityMaxAge      = 7 * 24 * time.Hour
	activityClientBytes = 2 << 20
	activityResultBytes = 32 << 10
)

// Entry is one line of a client's activity chat (mcp-server.md "Client activity chats"). It is
// sensitive: it carries validated arguments and delivered results.
type Entry struct {
	ID         int64           `json:"id"`
	ClientID   string          `json:"client_id"`
	Time       time.Time       `json:"time"`
	Kind       string          `json:"kind"` // connected, disconnected, request, response, proposal, status
	CallID     string          `json:"call_id,omitempty"`
	Tool       string          `json:"tool,omitempty"`
	Args       json.RawMessage `json:"args,omitempty"`
	Result     json.RawMessage `json:"result,omitempty"`
	Truncated  bool            `json:"truncated,omitempty"`
	Error      *tb.Error       `json:"error,omitempty"`
	Proposal   *ProposalView   `json:"proposal,omitempty"`
	Status     string          `json:"status,omitempty"`
	DurationMS int64           `json:"duration_ms,omitempty"`
}

// ProposalView is a proposal as the approval card shows it.
type ProposalView struct {
	ID      string          `json:"operation_id"`
	Tool    string          `json:"tool"`
	Group   tb.Group        `json:"group"`
	State   tb.OpState      `json:"state"`
	Summary string          `json:"summary"`
	Detail  json.RawMessage `json:"detail,omitempty"`
	Profile string          `json:"profile_id,omitempty"`
	Expires time.Time       `json:"expires"`
	Error   *tb.Error       `json:"error,omitempty"`
	// Reason describes the safety rule that requires review for an allowed action.
	Reason string `json:"reason,omitempty"`
}

func proposalView(p *tb.Proposal) *ProposalView {
	v := &ProposalView{ID: p.ID, Tool: wireName(p.Tool), Group: p.CardGroup(), State: p.State, Summary: p.Review.Summary,
		Detail: redactJSON(p.Review.Detail), Profile: p.Profile, Expires: p.Expires, Reason: p.Reason}
	if p.Outcome != nil {
		v.Error = p.Outcome.Error
	}
	return v
}

var secretKey = regexp.MustCompile(`(?i)(token|secret|password|passwd|authorization|credential|cookie|api[_-]?key|bearer)`)

// redactJSON replaces values under secret-looking keys.
func redactJSON(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return raw
	}
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return nil
	}
	var walk func(any) any
	walk = func(x any) any {
		switch t := x.(type) {
		case map[string]any:
			for k, val := range t {
				if secretKey.MatchString(k) {
					t[k] = "[redacted]"
				} else {
					t[k] = walk(val)
				}
			}
		case []any:
			for i := range t {
				t[i] = walk(t[i])
			}
		}
		return x
	}
	b, _ := json.Marshal(walk(v))
	return b
}

// entryFor turns broker activity into a stored entry.
func entryFor(a tb.Activity) *Entry {
	e := &Entry{ClientID: a.SessionID, Time: a.Time, CallID: a.CallID, Tool: wireName(a.Tool), DurationMS: a.DurationMS}
	switch a.Phase {
	case tb.PhaseRequest:
		e.Kind = "request"
		e.Args = redactJSON(a.Args)
	case tb.PhaseResponse:
		e.Kind = "response"
		if a.Result != nil {
			e.Error = a.Result.Error
			res := *a.Result
			res.Error = nil
			b, _ := json.Marshal(res)
			b = redactJSON(b)
			if len(b) > activityResultBytes {
				e.Truncated = true
				b, _ = json.Marshal(map[string]any{"truncated": true, "bytes": len(b), "records": len(res.Records)})
			}
			e.Result = b
		}
	case tb.PhaseProposal:
		e.Kind = "proposal"
		if a.Proposal != nil {
			e.Proposal = proposalView(a.Proposal)
			e.Status = string(a.Proposal.State)
		}
	default:
		return nil
	}
	return e
}

func (d *DB) addEntry(ctx context.Context, e *Entry, now time.Time) error {
	b, err := json.Marshal(e)
	if err != nil {
		return err
	}
	res, err := d.sql.ExecContext(ctx, `INSERT INTO mcp_activity (client_id, ts, entry_json, bytes) VALUES (?, ?, ?, ?)`,
		e.ClientID, timeMS(e.Time), string(b), len(b))
	if err != nil {
		return err
	}
	e.ID, _ = res.LastInsertId()
	return d.pruneActivity(ctx, e.ClientID, now)
}

// pruneActivity keeps 7 days and at most 2 MB per client.
func (d *DB) pruneActivity(ctx context.Context, clientID string, now time.Time) error {
	if _, err := d.sql.ExecContext(ctx, `DELETE FROM mcp_activity WHERE client_id = ? AND ts < ?`,
		clientID, now.Add(-activityMaxAge).UnixMilli()); err != nil {
		return err
	}
	_, err := d.sql.ExecContext(ctx, `DELETE FROM mcp_activity WHERE client_id = ? AND id < (
		SELECT COALESCE(MIN(id), 0) FROM (
			SELECT id, SUM(bytes) OVER (ORDER BY id DESC) AS running FROM mcp_activity WHERE client_id = ?
		) WHERE running <= ?)`, clientID, clientID, activityClientBytes)
	return err
}

// Entries pages a client's activity, newest first, before the given entry ID (0 = newest).
func (d *DB) Entries(ctx context.Context, clientID string, before int64, limit int) ([]*Entry, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	if before <= 0 {
		before = 1<<62 - 1
	}
	rows, err := d.sql.QueryContext(ctx, `SELECT id, entry_json FROM mcp_activity WHERE client_id = ? AND id < ?
		ORDER BY id DESC LIMIT ?`, clientID, before, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Entry{}
	for rows.Next() {
		var id int64
		var raw string
		if err := rows.Scan(&id, &raw); err != nil {
			return nil, err
		}
		var e Entry
		if json.Unmarshal([]byte(raw), &e) == nil {
			e.ID = id
			out = append(out, &e)
		}
	}
	return out, rows.Err()
}

// ClearEntries removes a client's activity.
func (d *DB) ClearEntries(ctx context.Context, clientID string) error {
	_, err := d.sql.ExecContext(ctx, `DELETE FROM mcp_activity WHERE client_id = ?`, clientID)
	return err
}

// ---- audit persistence ----

func (d *DB) appendAudit(ctx context.Context, e tb.AuditEntry) error {
	b, _ := json.Marshal(e)
	if _, err := d.sql.ExecContext(ctx, `INSERT INTO mcp_audit (ts, entry_json) VALUES (?, ?)`, timeMS(e.Time), string(b)); err != nil {
		return err
	}
	_, err := d.sql.ExecContext(ctx, `DELETE FROM mcp_audit WHERE ts < ? OR id <= (SELECT MAX(id) FROM mcp_audit) - 10000`,
		e.Time.Add(-30*24*time.Hour).UnixMilli())
	return err
}

func (d *DB) loadAudit(ctx context.Context) ([]tb.AuditEntry, error) {
	rows, err := d.sql.QueryContext(ctx, `SELECT entry_json FROM mcp_audit ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []tb.AuditEntry
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var e tb.AuditEntry
		if json.Unmarshal([]byte(raw), &e) == nil {
			out = append(out, e)
		}
	}
	return out, rows.Err()
}

func (d *DB) clearAudit(ctx context.Context) error {
	_, err := d.sql.ExecContext(ctx, `DELETE FROM mcp_audit`)
	return err
}
