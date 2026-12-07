package mcpserver

import (
	"context"
	"errors"
	"time"

	tb "most/core/toolbroker"
)

// Proposals lists a client's proposals for its chat's approval cards.
func (s *Server) Proposals(clientID string) []*ProposalView {
	s.mu.Lock()
	ss := s.sessions[clientID]
	s.mu.Unlock()
	out := []*ProposalView{}
	if ss == nil {
		return out
	}
	for _, p := range s.broker.Proposals(ss.p.SessionKey()) {
		out = append(out, proposalView(p))
	}
	return out
}

// ApproveProposal is the user's fresh approval in a client's chat. It mints the single-use
// approval and runs the action through the tool's trusted Execute path.
func (s *Server) ApproveProposal(ctx context.Context, operationID string) (*tb.Result, error) {
	p, ok := s.broker.Proposal(operationID)
	if !ok || p.Source != tb.SourceMCPClient {
		return nil, errors.New("no such proposal")
	}
	ref, err := s.broker.Approve(operationID)
	if err != nil {
		return nil, err
	}
	var res *tb.Result
	if ref != "" {
		// No call is waiting (the client went away): carry the approved action out here.
		res = s.broker.ExecuteApproved(ctx, ref)
	}
	return res, nil
}

// DeclineProposal is the user's decline in a client's chat.
func (s *Server) DeclineProposal(operationID string) error {
	p, ok := s.broker.Proposal(operationID)
	if !ok || p.Source != tb.SourceMCPClient {
		return errors.New("no such proposal")
	}
	return s.broker.Decline(operationID)
}

// Activity pages a client's chat entries, newest first.
func (s *Server) Activity(ctx context.Context, clientID string, before int64, limit int) ([]*Entry, error) {
	return s.db.Entries(ctx, clientID, before, limit)
}

// ClearActivity clears a client's chat.
func (s *Server) ClearActivity(ctx context.Context, clientID string) error {
	return s.db.ClearEntries(ctx, clientID)
}

// Audit returns MCP audit entries, newest last.
func (s *Server) Audit() []tb.AuditEntry {
	out := []tb.AuditEntry{}
	if s.auditR == nil {
		return out
	}
	for _, e := range s.auditR.Entries("") {
		if e.Source == tb.SourceMCPClient {
			out = append(out, e)
		}
	}
	return out
}

// ClearAudit clears the audit.
func (s *Server) ClearAudit(ctx context.Context) error {
	if err := s.db.clearAudit(ctx); err != nil {
		return err
	}
	if s.auditR != nil {
		s.auditR.ClearSource(tb.SourceMCPClient)
	}
	return nil
}

// ClientSummary is a client's Inbox row (mcp-server.md "Client activity chats"). Its preview names
// the last tool or state only; it never carries arguments, results or text from other people.
type ClientSummary struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	Last    time.Time `json:"last"`
	Preview string    `json:"preview"`
	Pending int       `json:"pending"`
	Revoked bool      `json:"revoked"`
}

// ClientSummaries lists the clients that have connected at least once.
func (s *Server) ClientSummaries(ctx context.Context) ([]ClientSummary, error) {
	cs, err := s.Clients(ctx)
	if err != nil {
		return nil, err
	}
	var out []ClientSummary
	for _, c := range cs {
		es, err := s.db.Entries(ctx, c.ID, 0, 1)
		if err != nil {
			return nil, err
		}
		if len(es) == 0 {
			continue
		}
		e := es[0]
		sum := ClientSummary{ID: c.ID, Name: c.Name, Last: e.Time, Revoked: c.Revoked, Preview: summaryLine(e)}
		for _, p := range s.Proposals(c.ID) {
			if p.State == tb.OpPending {
				sum.Pending++
			}
		}
		if sum.Pending > 0 {
			sum.Preview = "Waiting for your review"
		}
		out = append(out, sum)
	}
	return out, nil
}

func summaryLine(e *Entry) string {
	switch e.Kind {
	case "connected":
		return "Connected"
	case "request", "response":
		if e.Error != nil {
			return e.Tool + " failed"
		}
		return "Used " + e.Tool
	case "proposal":
		if e.Proposal != nil {
			return "Proposal " + string(e.Proposal.State)
		}
	}
	return "Activity"
}
