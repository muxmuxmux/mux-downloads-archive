package toolbroker

import (
	"context"
	"encoding/json"
	"time"
)

// ProfileMode says whether a tool is profile-scoped.
type ProfileMode int

const (
	// ProfileRequired tools take an explicit "profile_id" argument that must be granted.
	ProfileRequired ProfileMode = iota
	// ProfileNone tools omit the profile (list_profiles, search_docs, device tools).
	ProfileNone
)

// ApprovalMode says when a tool's effect needs a human approval bound to the exact call.
type ApprovalMode int

const (
	// ApprovalNone runs immediately (reads).
	ApprovalNone ApprovalMode = iota
	// ApprovalAlways creates a proposal; only a host-minted approval ref executes it. Action tools
	// and per-use device tools use this.
	ApprovalAlways
	// ApprovalAgent runs immediately for an MCP client (inside its grant) but needs approval for
	// mux assistant sources (draft mutations, mux-ai.md "Tools and approvals").
	ApprovalAgent
)

// Annotations are MCP tool hints. Authorization never depends on them.
type Annotations struct {
	ReadOnly    bool `json:"readOnlyHint"`
	Destructive bool `json:"destructiveHint"`
	Idempotent  bool `json:"idempotentHint"`
	OpenWorld   bool `json:"openWorldHint"`
}

// Review is the exact action a human approves. The broker digests Detail together with the
// normalized arguments; a re-prepare that yields a different digest is a stale review.
type Review struct {
	// Summary is host-written one-line text for the approval card ("Send to Alice on Signal").
	Summary string `json:"summary"`
	// Detail is the structured exact destination, account, audience and content to render.
	Detail json.RawMessage `json:"detail,omitempty"`
	// ResultClass is the class of result the approval permits (e.g. "receipt", "coarse").
	ResultClass string `json:"result_class,omitempty"`
	// TTL overrides the default approval expiry.
	TTL time.Duration `json:"-"`
	// Networks and Conversations name the provider destinations the action reaches, so the host
	// can require a card for them even in a group the user allowed (Options.AutoBlock).
	Networks      []string `json:"-"`
	Conversations []string `json:"-"`
}

// Tool is one registered tool.
type Tool struct {
	Name        string // "mux.search", "phone.battery.get"
	Title       string
	Description string
	// Input and Output are JSON Schemas. Input must be an object schema.
	Input  json.RawMessage
	Output json.RawMessage
	// Scopes are all required, in addition to the registry being reachable by the source.
	Scopes      []Scope
	Profile     ProfileMode
	Approval    ApprovalMode
	Annotations Annotations
	// Interactive tools need a foreground interactive session (device handlers); background
	// sources never see them.
	Interactive bool
	// AlwaysCard shows the approval card even in a group the user set to Allow; Allow and
	// "Always allow" never skip it (mux-ai.md "Tools and approvals": feedback reports).
	AlwaysCard bool
	// CardReason is the host's sentence for why an AlwaysCard tool's card shows under Allow.
	CardReason string

	// Group is the action group the user's approval settings decide for this tool. GroupOf, when
	// set, names the group of a specific call (a message action that deletes is GroupDelete).
	Group   Group
	GroupOf func(c *Call) Group
	// OtherGroups lists every group GroupOf can return besides Group. A listed tool needs a card
	// only when one of them asks; without the list, a GroupOf tool is always listed as needing one.
	OtherGroups []Group

	// ActionScopes optionally names the action grants a specific call needs, for tools whose
	// action depends on an argument. They must be granted, and for the mux assistant they must be in the
	// turn's verified intent.
	ActionScopes func(c *Call) []Scope

	// Run handles ApprovalNone tools, and ApprovalAgent tools for MCP clients.
	Run func(ctx context.Context, c *Call) (*Result, error)
	// Prepare validates an approval tool's call and returns the exact review. It must have no
	// side effect. It runs again right before Execute to revalidate.
	Prepare func(ctx context.Context, c *Call) (*Review, error)
	// Execute performs an approved effect. It is called with c.Approved set.
	Execute func(ctx context.Context, c *Call, r *Review) (*Result, error)
}

func (t *Tool) needsApproval(s Source) bool {
	switch t.Approval {
	case ApprovalAlways:
		return true
	case ApprovalAgent:
		return s != SourceMCPClient
	}
	return false
}

// Descriptor is the listed form of a tool.
type Descriptor struct {
	Registry     Registry        `json:"registry"`
	Name         string          `json:"name"`
	Title        string          `json:"title,omitempty"`
	Description  string          `json:"description"`
	InputSchema  json.RawMessage `json:"inputSchema"`
	OutputSchema json.RawMessage `json:"outputSchema,omitempty"`
	Annotations  Annotations     `json:"annotations"`
	Scopes       []Scope         `json:"scopes,omitempty"`
	// NeedsApproval says a call creates a proposal the user must approve in Mux.
	NeedsApproval bool `json:"needsApproval,omitempty"`
	// Group is the tool's action group.
	Group Group `json:"group"`
}
