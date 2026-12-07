// Package muxrules is the mux assistant rules engine (mux-ai.md "Rules"). A rule is a typed, approved
// revision of conditions over a fixed allowlist of event fields and a short list of local actions:
// group notifications, a draft on match, or a background AI turn that posts a card or a draft, or
// replies in the matched chat when the rule's Sends automatically is on (mux-ai.md "Sending from
// background turns"). Nothing in this package sends a message itself, and nothing in it runs a
// script, a regular expression over message text or a model-based match.
package muxrules

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"most/core/muxai"
)

// PolicyVersion is the version of the rule policy an approval was given under. A rule approved
// under another version does not run until the user approves it again.
const PolicyVersion = 1

// The With limits defaults of the Background AI setting (DefaultLimits, mux-ai.md "Background AI
// setting"), and the largest per-rule limits a rule's own spec may carry. A rule at these defaults
// follows the setting; a lower value of its own still applies.
const (
	DefaultDailyRuns          = 20
	MaxDailyRuns              = 20
	DefaultTurnTokens         = 20000
	MaxTurnTokens             = 20000
	MaxTurnCalls              = 3
	DefaultAccountDailyTokens = 200000
	MaxActions                = 3

	CatchUpWindow = time.Hour
	TurnTimeout   = 2 * time.Minute
	LogRetention  = 7 * 24 * time.Hour
	LogMaxEntries = 1000

	maxConditionDepth = 4
	maxConditionNodes = 32
	maxAccounts       = 16
	maxValueLen       = 320
	maxDraftBody      = 4000
	maxPrompt         = 2000
	maxUserRequest    = 4000
	minGroupWindow    = time.Minute
	maxGroupWindow    = 24 * time.Hour
	maxCooldown       = 30 * 24 * time.Hour
	maxExpiry         = 366 * 24 * time.Hour
)

// EventType is the kind of incoming item a rule listens to.
type EventType string

const (
	EventIncomingMail    EventType = "incoming_mail"
	EventIncomingMessage EventType = "incoming_message"
)

// RuleState is the lifecycle of a rule's current revision.
type RuleState string

const (
	// StateAwaitingApproval is an edited revision that has not been approved; it never runs.
	StateAwaitingApproval RuleState = "awaiting_approval"
	StateEnabled          RuleState = "enabled"
	StatePaused           RuleState = "paused"
	// StateCompleted is a one-shot rule that has claimed its one item, whatever the outcome.
	StateCompleted RuleState = "completed"
)

// Field is one approved condition field. There is no field for message text.
type Field string

const (
	FieldAccount          Field = "account"
	FieldSenderAddress    Field = "sender_address"
	FieldSenderProviderID Field = "sender_provider_id"
	FieldConversation     Field = "conversation"
	FieldActiveHours      Field = "active_hours"
)

// ActiveHours is a daily window in a named time zone. End before Start wraps past midnight.
// Days optionally limits it to weekdays (0 = Sunday).
type ActiveHours struct {
	TimeZone string `json:"time_zone"`
	Start    string `json:"start"` // "HH:MM"
	End      string `json:"end"`   // "HH:MM"
	Days     []int  `json:"days,omitempty"`
}

// Condition is an AND/OR predicate tree. A node is exactly one of All, Any, or a leaf comparing
// Field to an exact Value (or, for active_hours, Hours).
type Condition struct {
	All   []Condition  `json:"all,omitempty"`
	Any   []Condition  `json:"any,omitempty"`
	Field Field        `json:"field,omitempty"`
	Value string       `json:"value,omitempty"`
	Hours *ActiveHours `json:"hours,omitempty"`
}

// ActionKind names an action. Overlapping rules act once per kind on the same item.
type ActionKind string

const (
	ActionGroupNotifications ActionKind = "group_notifications"
	ActionDraftOnMatch       ActionKind = "draft_on_match"
	ActionBackgroundTurn     ActionKind = "background_turn"
)

// GroupBy is how grouped notifications collapse.
type GroupBy string

const (
	GroupByAccount      GroupBy = "account"
	GroupByConversation GroupBy = "conversation"
)

// GroupNotifications collapses matching notifications into one group per account or conversation
// over a coalescing window. It needs no model.
type GroupNotifications struct {
	WindowSeconds int     `json:"window_seconds"`
	GroupBy       GroupBy `json:"group_by"`
}

// DraftOnMatch leaves a fixed local draft in the matched conversation. It needs no model.
type DraftOnMatch struct {
	Body string `json:"body"`
}

// BackgroundTurn runs a mux assistant turn on the named provider account that posts a summary card
// or a local draft, and with AutoSend replies in the matched chat.
type BackgroundTurn struct {
	AccountID string `json:"account_id"`
	Prompt    string `json:"prompt"`
	MaxCalls  int    `json:"max_calls,omitempty"`
	MaxTokens int    `json:"max_tokens,omitempty"`
	// UserRequest is the user's own composer message that asked for the rule, stored by the host
	// when the rule is proposed; the model never writes it. It alone decides whether the rule may
	// send (muxai.AsksToSend), as a follow-up's stored instruction does.
	UserRequest string `json:"user_request,omitempty"`
	// AutoSend is the rule's Sends automatically switch. It is on by default when UserRequest asks
	// to reply or send, and can be on only then.
	AutoSend bool `json:"auto_send,omitempty"`
}

// MaySend reports whether the turn's stored request lets it send at all.
func (t BackgroundTurn) MaySend() bool { return muxai.AsksToSend(t.UserRequest) }

// Sends reports whether the turn's runs send without a tap now.
func (t BackgroundTurn) Sends() bool { return t.AutoSend && t.MaySend() }

// Turn returns the spec's background turn, or nil.
func (s Spec) Turn() *BackgroundTurn {
	for _, a := range s.Actions {
		if a.Turn != nil {
			return a.Turn
		}
	}
	return nil
}

// BindRequest sets the host-held fields of the spec's background turn: the user's own request and
// Sends automatically on when that request asks to send. Whatever a proposal carried there is
// replaced.
func (s *Spec) BindRequest(userText string) {
	for _, a := range s.Actions {
		if a.Turn != nil {
			a.Turn.UserRequest = strings.TrimSpace(userText)
			if len(a.Turn.UserRequest) > maxUserRequest {
				a.Turn.UserRequest = ""
			}
			a.Turn.AutoSend = a.Turn.MaySend()
		}
	}
}

// Action is exactly one of its fields.
type Action struct {
	Group *GroupNotifications `json:"group_notifications,omitempty"`
	Draft *DraftOnMatch       `json:"draft_on_match,omitempty"`
	Turn  *BackgroundTurn     `json:"background_turn,omitempty"`
}

// Kind returns the action kind, or "" for an empty or ambiguous action.
func (a Action) Kind() ActionKind {
	n, k := 0, ActionKind("")
	if a.Group != nil {
		n, k = n+1, ActionGroupNotifications
	}
	if a.Draft != nil {
		n, k = n+1, ActionDraftOnMatch
	}
	if a.Turn != nil {
		n, k = n+1, ActionBackgroundTurn
	}
	if n != 1 {
		return ""
	}
	return k
}

// Limits are per-rule caps.
type Limits struct {
	DailyRuns       int `json:"daily_runs,omitempty"`
	CooldownSeconds int `json:"cooldown_seconds,omitempty"`
}

// Spec is every authority-bearing part of a rule except its identity: the event types, the exact
// accounts, the conditions, the actions with their routes and AI budget, the limits and the
// expiry. Changing any of it needs a new approval.
type Spec struct {
	Events    []EventType `json:"events"`
	Accounts  []string    `json:"accounts"`
	When      *Condition  `json:"when,omitempty"`
	Actions   []Action    `json:"actions"`
	Limits    Limits      `json:"limits"`
	OneShot   bool        `json:"one_shot,omitempty"`
	ExpiresAt *time.Time  `json:"expires_at,omitempty"`
}

// Rule is the current revision of a rule and its run state.
type Rule struct {
	ID            string
	Revision      int
	Profile       string
	CreatingTurn  string
	State         RuleState
	Spec          Spec
	CreatedAt     time.Time
	UpdatedAt     time.Time
	NextEligible  time.Time
	ApprovalHash  string // the hash the user approved; empty while awaiting approval
	PolicyVersion int
	LastOutcome   string
	LastRun       time.Time
}

// Hash is the approval hash of the rule's current revision.
func (r Rule) Hash() string { return ApprovalHash(r.Profile, r.Revision, r.Spec) }

// Approved reports whether the stored approval covers exactly this revision under this policy.
func (r Rule) Approved() bool {
	return r.ApprovalHash != "" && r.PolicyVersion == PolicyVersion && r.ApprovalHash == r.Hash()
}

// Expired reports whether the rule's expiry has passed at now.
func (r Rule) Expired(now time.Time) bool {
	return r.Spec.ExpiresAt != nil && !now.Before(*r.Spec.ExpiresAt)
}

// ApprovalHash is the SHA-256 of the canonical JSON of the revision, profile, policy version and
// spec. Map keys are sorted, so equal rules hash equally.
func ApprovalHash(profile string, revision int, spec Spec) string {
	b, _ := json.Marshal(struct {
		Policy   int    `json:"policy"`
		Profile  string `json:"profile"`
		Revision int    `json:"revision"`
		Spec     Spec   `json:"spec"`
	}{PolicyVersion, profile, revision, spec})
	sum := sha256.Sum256(canonical(b))
	return hex.EncodeToString(sum[:])
}

func canonical(b []byte) []byte {
	var v any
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	if d.Decode(&v) != nil {
		return b
	}
	out, _ := json.Marshal(v)
	return out
}

// DecodeSpec decodes a spec strictly: unknown fields (scripts, regexes, prompt matchers) are
// rejected. The result is normalized and validated.
func DecodeSpec(b []byte) (Spec, error) {
	var s Spec
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(&s); err != nil {
		return Spec{}, &ValidationError{Msg: strings.TrimPrefix(err.Error(), "json: ")}
	}
	s.Normalize()
	return s, s.Validate()
}

// ValidationError is a rule outside the allowed shape. Its message names fields, never content.
type ValidationError struct{ Msg string }

func (e *ValidationError) Error() string { return "invalid rule: " + e.Msg }

func invalid(format string, args ...any) error {
	return &ValidationError{Msg: fmt.Sprintf(format, args...)}
}

// Normalize fills defaults and puts the spec in canonical form, so equal rules hash equally.
func (s *Spec) Normalize() {
	slices.Sort(s.Events)
	s.Events = slices.Compact(s.Events)
	for i, a := range s.Accounts {
		s.Accounts[i] = strings.TrimSpace(a)
	}
	slices.Sort(s.Accounts)
	s.Accounts = slices.Compact(s.Accounts)
	if s.When != nil {
		s.When.normalize()
	}
	if s.Limits.DailyRuns == 0 {
		s.Limits.DailyRuns = DefaultDailyRuns
	}
	for _, a := range s.Actions {
		if a.Turn != nil {
			if a.Turn.MaxCalls == 0 {
				a.Turn.MaxCalls = MaxTurnCalls
			}
			if a.Turn.MaxTokens == 0 {
				a.Turn.MaxTokens = DefaultTurnTokens
			}
		}
	}
	slices.SortStableFunc(s.Actions, func(a, b Action) int { return strings.Compare(string(a.Kind()), string(b.Kind())) })
	if s.ExpiresAt != nil {
		t := s.ExpiresAt.UTC().Truncate(time.Second)
		s.ExpiresAt = &t
	}
}

func (c *Condition) normalize() {
	switch c.Field {
	case FieldSenderAddress:
		c.Value = strings.ToLower(strings.TrimSpace(c.Value))
	case FieldAccount, FieldConversation, FieldSenderProviderID:
		c.Value = strings.TrimSpace(c.Value)
	}
	if c.Hours != nil {
		slices.Sort(c.Hours.Days)
		c.Hours.Days = slices.Compact(c.Hours.Days)
	}
	for i := range c.All {
		c.All[i].normalize()
	}
	for i := range c.Any {
		c.Any[i].normalize()
	}
}

// Validate rejects anything outside the allowed shape. Call Normalize first.
func (s Spec) Validate() error {
	if len(s.Events) == 0 {
		return invalid("events: at least one event type is required")
	}
	for _, e := range s.Events {
		if e != EventIncomingMail && e != EventIncomingMessage {
			return invalid("events: unknown event type %q", e)
		}
	}
	if len(s.Accounts) == 0 || len(s.Accounts) > maxAccounts {
		return invalid("accounts: between 1 and %d exact accounts are required", maxAccounts)
	}
	for _, a := range s.Accounts {
		if a == "" || len(a) > maxValueLen {
			return invalid("accounts: empty or overlong account ID")
		}
	}
	if s.When != nil {
		nodes := 0
		if err := s.When.validate(1, &nodes); err != nil {
			return err
		}
	}
	if len(s.Actions) == 0 || len(s.Actions) > MaxActions {
		return invalid("actions: between 1 and %d actions are required", MaxActions)
	}
	seen := map[ActionKind]bool{}
	for _, a := range s.Actions {
		k := a.Kind()
		if k == "" {
			return invalid("actions: each action must be exactly one of group_notifications, draft_on_match, background_turn")
		}
		if seen[k] {
			return invalid("actions: %s appears twice", k)
		}
		seen[k] = true
		if err := a.validate(); err != nil {
			return err
		}
	}
	if s.Limits.DailyRuns < 1 || s.Limits.DailyRuns > MaxDailyRuns {
		return invalid("limits.daily_runs: must be 1 to %d", MaxDailyRuns)
	}
	if s.Limits.CooldownSeconds < 0 || time.Duration(s.Limits.CooldownSeconds)*time.Second > maxCooldown {
		return invalid("limits.cooldown_seconds: out of range")
	}
	if s.OneShot && s.ExpiresAt == nil {
		return invalid("expires_at: a one-shot rule needs an expiry")
	}
	return nil
}

func (a Action) validate() error {
	switch {
	case a.Group != nil:
		w := time.Duration(a.Group.WindowSeconds) * time.Second
		if w < minGroupWindow || w > maxGroupWindow {
			return invalid("group_notifications.window_seconds: must be %d to %d", int(minGroupWindow.Seconds()), int(maxGroupWindow.Seconds()))
		}
		if a.Group.GroupBy != GroupByAccount && a.Group.GroupBy != GroupByConversation {
			return invalid("group_notifications.group_by: must be account or conversation")
		}
	case a.Draft != nil:
		if strings.TrimSpace(a.Draft.Body) == "" || len(a.Draft.Body) > maxDraftBody {
			return invalid("draft_on_match.body: required, at most %d bytes", maxDraftBody)
		}
	case a.Turn != nil:
		if a.Turn.AccountID == "" || len(a.Turn.AccountID) > maxValueLen {
			return invalid("background_turn.account_id: a provider account is required")
		}
		if strings.TrimSpace(a.Turn.Prompt) == "" || len(a.Turn.Prompt) > maxPrompt {
			return invalid("background_turn.prompt: required, at most %d bytes", maxPrompt)
		}
		if a.Turn.MaxCalls < 1 || a.Turn.MaxCalls > MaxTurnCalls {
			return invalid("background_turn.max_calls: must be 1 to %d", MaxTurnCalls)
		}
		if a.Turn.MaxTokens < 1 || a.Turn.MaxTokens > MaxTurnTokens {
			return invalid("background_turn.max_tokens: must be 1 to %d", MaxTurnTokens)
		}
		if len(a.Turn.UserRequest) > maxUserRequest {
			return invalid("background_turn.user_request: at most %d bytes", maxUserRequest)
		}
		if a.Turn.AutoSend && !a.Turn.MaySend() {
			return invalid("background_turn.auto_send: the request that asked for this rule does not ask mux to send")
		}
	}
	return nil
}

func (c Condition) validate(depth int, nodes *int) error {
	*nodes++
	if depth > maxConditionDepth || *nodes > maxConditionNodes {
		return invalid("when: the condition tree is too large")
	}
	kinds := 0
	if c.All != nil {
		kinds++
	}
	if c.Any != nil {
		kinds++
	}
	if c.Field != "" {
		kinds++
	}
	if kinds != 1 {
		return invalid("when: each node must be exactly one of all, any or a field")
	}
	switch {
	case c.All != nil || c.Any != nil:
		kids := c.All
		if c.Any != nil {
			kids = c.Any
		}
		if len(kids) == 0 || c.Value != "" || c.Hours != nil {
			return invalid("when: all/any needs at least one child and nothing else")
		}
		for _, k := range kids {
			if err := k.validate(depth+1, nodes); err != nil {
				return err
			}
		}
	case c.Field == FieldActiveHours:
		if c.Hours == nil || c.Value != "" {
			return invalid("when: active_hours needs hours and no value")
		}
		return c.Hours.validate()
	case c.Field == FieldAccount, c.Field == FieldSenderAddress, c.Field == FieldSenderProviderID, c.Field == FieldConversation:
		if c.Hours != nil || c.Value == "" || len(c.Value) > maxValueLen {
			return invalid("when: %s needs one exact value", c.Field)
		}
		if c.Field == FieldSenderAddress && strings.Count(c.Value, "@") != 1 {
			return invalid("when: sender_address must be one exact address")
		}
		if strings.ContainsAny(c.Value, "*?") {
			return invalid("when: %s takes an exact value, not a pattern", c.Field)
		}
	default:
		return invalid("when: unknown field %q", c.Field)
	}
	return nil
}

func (h ActiveHours) validate() error {
	if _, err := time.LoadLocation(h.TimeZone); err != nil || h.TimeZone == "" {
		return invalid("active_hours.time_zone: unknown time zone")
	}
	s, ok1 := parseClock(h.Start)
	e, ok2 := parseClock(h.End)
	if !ok1 || !ok2 || s == e {
		return invalid("active_hours: start and end must be distinct HH:MM times")
	}
	for _, d := range h.Days {
		if d < 0 || d > 6 {
			return invalid("active_hours.days: weekdays are 0 (Sunday) to 6")
		}
	}
	return nil
}

func parseClock(s string) (int, bool) {
	t, err := time.Parse("15:04", s)
	if err != nil {
		return 0, false
	}
	return t.Hour()*60 + t.Minute(), true
}
