package muxai

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strings"
)

// ToolClass is what calling a tool does.
type ToolClass string

const (
	ClassRead  ToolClass = "read"  // scoped, receipt-free reads
	ClassDraft ToolClass = "draft" // local drafts; needs intent and approval
	ClassWrite ToolClass = "write" // proposals for sends, calendar and chat actions, rules
)

// ToolDescriptor describes one registry tool. Action names the intent an approval must match
// ("drafts.write", "chat.send", "email.send", "calendar.create", "rule.create").
type ToolDescriptor struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Schema      json.RawMessage `json:"schema"`
	Class       ToolClass       `json:"class"`
	// AutoApproved is a change in an action group the user set to Allow: the intent check still
	// applies, then it runs without a card (mux-ai.md "Approval settings").
	AutoApproved bool   `json:"auto_approved,omitempty"`
	Action       string `json:"action,omitempty"`
	// Device tools (Phone/Mac) run only in interactive turns.
	Device bool `json:"device,omitempty"`
	// Sequential keeps a read out of concurrent batches: it records something for the run
	// (mux.needs_tap) rather than plainly reading.
	Sequential bool `json:"sequential,omitempty"`
}

// ConcurrentRead reports whether a call to this tool may run alongside other reads from the same
// model response: a plain read that needs no approval, is no device tool and is not an allowed
// change (mux-ai.md "Several calls in one response").
func (d ToolDescriptor) ConcurrentRead() bool {
	return d.Class == ClassRead && !d.Device && !d.AutoApproved && !d.Sequential
}

// NeedsApproval: drafts, writes and every device tool (per-use consent, phone-mcp.md) need a
// single-use approval in the mux assistant chat, and only within the turn's intent scope.
func (d ToolDescriptor) NeedsApproval() bool { return d.Class != ClassRead || d.Device }

// Principal is issued by Core for one turn. The model cannot set or change it.
type Principal struct {
	Profile    string
	Account    string // the provider account running the turn
	TurnID     string
	Epoch      int64 // grant revocation epoch
	Background bool
	Intent     IntentScope
	// Grants lists read domains and action grants by name ("chats", "messages", "email",
	// "drafts.write"...). Registries check them at discovery and on every call.
	Grants map[string]bool
}

// ApprovalRef is the single-use host approval passed to Invoke for a write.
type ApprovalRef struct {
	ID       string
	ArgsHash string
}

// ToolResult is a registry result. Data is the structured result with per-record provenance.
// Restricted results (Phone values, credentials) never enter history: the Store keeps Receipt,
// and Data is used only for the rest of the turn that produced it.
type ToolResult struct {
	Data       json.RawMessage `json:"data,omitempty"`
	Receipt    json.RawMessage `json:"receipt,omitempty"`
	Restricted bool            `json:"restricted,omitempty"`
	ErrorClass string          `json:"error_class,omitempty"`
	// ErrorMessage is the broker's host-written reason for ErrorClass. It is for the host's own
	// cards and never reaches the model or the history.
	ErrorMessage string `json:"-"`
	// Pending is set when an action the user's settings allow still needs their tap (a network
	// that forbids automation, an Incognito chat): the call did nothing yet, and the loop shows
	// the card for this proposal (mux-ai.md "Approval settings").
	Pending *Proposal `json:"-"`
}

// Registry is the shared broker surface (mux-mcp-server.md): List filters by the principal's
// scopes; Invoke rechecks live grants and object policy on every call.
type Registry interface {
	List(ctx context.Context, p Principal) ([]ToolDescriptor, error)
	Invoke(ctx context.Context, p Principal, name string, args json.RawMessage, approval *ApprovalRef) (ToolResult, error)
}

// Registries joins the Mux and Phone/Mac registries. Names must be unique across them.
type Registries []Registry

func (rs Registries) List(ctx context.Context, p Principal) ([]ToolDescriptor, map[string]Registry, error) {
	var all []ToolDescriptor
	owner := map[string]Registry{}
	for _, r := range rs {
		ds, err := r.List(ctx, p)
		if err != nil {
			return nil, nil, err
		}
		for _, d := range ds {
			if _, dup := owner[d.Name]; dup {
				continue
			}
			owner[d.Name] = r
			all = append(all, d)
		}
	}
	sort.Slice(all, func(i, j int) bool { return all[i].Name < all[j].Name })
	return all, owner, nil
}

// ArgsHash canonicalizes JSON arguments and hashes them, so an approval binds the exact values.
func ArgsHash(args json.RawMessage) string {
	var v any
	if json.Unmarshal(args, &v) != nil {
		sum := sha256.Sum256(args)
		return hex.EncodeToString(sum[:])
	}
	b, _ := json.Marshal(v) // map keys are sorted by encoding/json
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// offered filters descriptors to what this turn may see: background turns get read tools and
// changes in groups the user set to Allow, without device tools. Interactive turns see every tool; a call outside the turn's intent
// scope still needs the user's tap on a card that says they did not ask for it.
func offered(ds []ToolDescriptor, p Principal) []ToolDescriptor {
	var out []ToolDescriptor
	for _, d := range ds {
		if strings.HasPrefix(d.Name, "mux.history_") || d.Name == pseudoCard || d.Name == pseudoQuoted {
			continue
		}
		// Background turns get reads and the changes the user set to Allow, never device tools.
		if p.Background && (d.Device || (d.Class != ClassRead && !d.AutoApproved)) {
			continue
		}
		out = append(out, d)
	}
	return out
}
