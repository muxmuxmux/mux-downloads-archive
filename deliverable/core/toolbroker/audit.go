package toolbroker

import (
	"encoding/json"
	"slices"
	"sync"
	"time"
)

// AuditEvent is the kind of an audit entry.
type AuditEvent string

const (
	AuditCall     AuditEvent = "call"
	AuditProposal AuditEvent = "proposal"
	AuditApproved AuditEvent = "approved"
	AuditDeclined AuditEvent = "declined"
	AuditExpired  AuditEvent = "expired"
	AuditExecuted AuditEvent = "executed"
	// AuditAutoApproved is a change carried out without a card because its group is set to Allow.
	AuditAutoApproved AuditEvent = "auto_approved"
	AuditGrantChange  AuditEvent = "grant_change"
	AuditOpened       AuditEvent = "opened"
	AuditRevoked      AuditEvent = "revoked"
	AuditAuthFailure  AuditEvent = "auth_failure"
)

// AuditEntry is metadata only: no message content, search terms, people's identifiers,
// locations, secrets, headers, payloads or client-supplied labels.
type AuditEntry struct {
	Time      time.Time  `json:"time"`
	Event     AuditEvent `json:"event"`
	Source    Source     `json:"source,omitempty"`
	SessionID string     `json:"session_id,omitempty"` // host-chosen client or session ID
	Tool      string     `json:"tool,omitempty"`
	Outcome   string     `json:"outcome,omitempty"` // "ok" or an error class
	ProfileID string     `json:"profile_id,omitempty"`
	ItemCount int        `json:"item_count,omitempty"`
	Operation string     `json:"operation,omitempty"` // opaque proposal/operation ID
}

// AuditSink receives audit entries. Implementations must not block for long.
type AuditSink interface {
	Append(AuditEntry)
}

// MemoryAudit is a bounded audit ring with an age limit (default 30 days, 10,000 entries).
type MemoryAudit struct {
	mu      sync.Mutex
	entries []AuditEntry
	Max     int
	MaxAge  time.Duration
	// OnAppend, when set, is called after each append outside the lock (persistence hook).
	OnAppend func(AuditEntry)
}

// NewMemoryAudit returns a ring with the default bounds.
func NewMemoryAudit() *MemoryAudit {
	return &MemoryAudit{Max: 10000, MaxAge: 30 * 24 * time.Hour}
}

func (a *MemoryAudit) Append(e AuditEntry) {
	a.mu.Lock()
	a.entries = append(a.entries, e)
	a.pruneLocked(e.Time)
	hook := a.OnAppend
	a.mu.Unlock()
	if hook != nil {
		hook(e)
	}
}

func (a *MemoryAudit) pruneLocked(now time.Time) {
	drop := 0
	if a.Max > 0 && len(a.entries) > a.Max {
		drop = len(a.entries) - a.Max
	}
	for drop < len(a.entries) && a.MaxAge > 0 && now.Sub(a.entries[drop].Time) > a.MaxAge {
		drop++
	}
	if drop > 0 {
		a.entries = append(a.entries[:0:0], a.entries[drop:]...)
	}
}

// Entries returns the newest-last entries, optionally only for one session ID.
func (a *MemoryAudit) Entries(sessionID string) []AuditEntry {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]AuditEntry, 0, len(a.entries))
	for _, e := range a.entries {
		if sessionID == "" || e.SessionID == sessionID {
			out = append(out, e)
		}
	}
	return out
}

// Load replaces the ring with persisted entries.
func (a *MemoryAudit) Load(entries []AuditEntry, now time.Time) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.entries = append([]AuditEntry(nil), entries...)
	a.pruneLocked(now)
}

// ClearSource removes the entries belonging to one source.
func (a *MemoryAudit) ClearSource(source Source) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.entries = slices.DeleteFunc(a.entries, func(e AuditEntry) bool { return e.Source == source })
}

// ActivityPhase is one step in a session's live activity log.
type ActivityPhase string

const (
	PhaseRequest  ActivityPhase = "request"
	PhaseResponse ActivityPhase = "response"
	PhaseProposal ActivityPhase = "proposal" // a proposal changed state
)

// Activity is one live-log event for the trusted host's activity view (the MCP client chat or
// the mux assistant chat). Unlike audit entries it carries validated arguments and delivered results,
// so the host must store it as sensitive, local-only data.
type Activity struct {
	Time       time.Time       `json:"time"`
	Phase      ActivityPhase   `json:"phase"`
	Source     Source          `json:"source"`
	SessionID  string          `json:"session_id"`
	CallID     string          `json:"call_id"`
	Tool       string          `json:"tool"`
	Args       json.RawMessage `json:"args,omitempty"`
	Result     *Result         `json:"result,omitempty"`
	Proposal   *Proposal       `json:"proposal,omitempty"`
	DurationMS int64           `json:"duration_ms,omitempty"`
}

// Observer receives activity events. It runs synchronously on the calling goroutine and must not
// call back into the broker.
type Observer func(Activity)
