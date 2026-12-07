package muxrules

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Health is a provider account's sign-in health before a background turn.
type Health string

const (
	HealthOK        Health = "ok"
	HealthSignedOut Health = "signed_out"
	HealthLimited   Health = "limited"
	HealthOffline   Health = "offline"
)

// IncognitoFunc reports whether the current global or per-chat Incognito policy is in effect for
// the conversation. Core calls it when a rule is evaluated and again before it acts.
type IncognitoFunc func(ctx context.Context, profile, conversationID string) bool

// HealthFunc reports a provider account's sign-in health.
type HealthFunc func(ctx context.Context, accountID string) Health

// AccountFunc resolves an account in a profile to its network, for proposal review. ok is false
// for an unknown account.
type AccountFunc func(ctx context.Context, profile, accountID string) (network string, ok bool)

// GroupRequest asks the notifier to collapse the matched item into a group. It is local and
// needs no model; mute, lock-screen privacy and Incognito apply as usual.
type GroupRequest struct {
	Profile string
	RuleID  string
	GroupBy GroupBy
	// Key is the account or conversation ID the group is keyed by.
	Key    string
	Window time.Duration
	Event  Event
}

// Notifier groups notifications. The rule takes over the default notification for the item.
type Notifier interface {
	Group(ctx context.Context, req GroupRequest) error
}

// DraftRequest leaves a local draft in the matched conversation. It never sends.
type DraftRequest struct {
	Profile        string
	RuleID         string
	AccountID      string
	ConversationID string
	ReplyToItemID  string
	Body           string
}

// Drafts saves local drafts.
type Drafts interface {
	Save(ctx context.Context, req DraftRequest) error
}

// BackgroundRequest is one background AI turn. The runner opens a broker session with
// SourceMuxAIBackground scoped to ScopeAccounts, gives the model the matched event and its thread
// as data, and posts a card or a local draft. With AutoSend it may also send, bound to the
// matched event's conversation; it never changes a rule or approves anything.
type BackgroundRequest struct {
	Profile       string
	RuleID        string
	Revision      int
	AccountID     string // the provider account that runs the turn
	ScopeAccounts []string
	Prompt        string
	MaxCalls      int
	MaxTokens     int
	Event         Event
	// AutoSend is the rule's Sends automatically, checked against its stored request.
	AutoSend bool
	// UserRequest is the user's own message that asked for the rule.
	UserRequest string
}

// BackgroundResult is the attribution and usage of a background turn.
type BackgroundResult struct {
	Provider string
	Model    string
	Tokens   int
}

// BackgroundRunner runs background turns, wired by the host to muxai.Turn with
// Principal.Background set.
type BackgroundRunner interface {
	Run(ctx context.Context, req BackgroundRequest) (BackgroundResult, error)
}

// ErrUncertain is returned by an action whose effect may or may not have happened. It is logged
// as uncertain and never retried.
var ErrUncertain = errors.New("muxrules: action outcome uncertain")

// Options configure a Service. Store, Incognito and Health are required.
type Options struct {
	Store     Store
	Incognito IncognitoFunc
	Health    HealthFunc
	Accounts  AccountFunc
	Notifier  Notifier
	Drafts    Drafts
	Runner    BackgroundRunner
	Now       func() time.Time
	// Location is the user's time zone for daily budgets; nil is time.Local.
	Location *time.Location
	// Background returns the current Background AI setting (mux-ai.md "Background AI setting").
	// Core reads it on every evaluation and run, so a change applies to the next run. nil is
	// DefaultBackground.
	Background func(ctx context.Context) Background
	// UserText returns the composer text of the live interactive mux turn with this ID, so a rule
	// proposal stores the user's own request (BackgroundTurn.UserRequest). nil, or ok false,
	// stores none, and such a rule never sends.
	UserText func(turnID string) (text string, ok bool)
}

// Service is the rules engine: proposals, the Rules list and the event dispatcher.
type Service struct{ o Options }

// New returns a service.
func New(o Options) (*Service, error) {
	if o.Store == nil || o.Incognito == nil || o.Health == nil {
		return nil, errors.New("muxrules: Store, Incognito and Health are required")
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Location == nil {
		o.Location = time.Local
	}
	return &Service{o: o}, nil
}

// background is the setting now. One that does not validate is the default.
func (s *Service) background(ctx context.Context) Background {
	if s.o.Background == nil {
		return DefaultBackground()
	}
	b := s.o.Background(ctx)
	if b.Validate() != nil {
		return DefaultBackground()
	}
	return b
}

// Background is the current Background AI setting.
func (s *Service) Background(ctx context.Context) Background { return s.background(ctx) }

func newRuleID() string {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return "rule_" + hex.EncodeToString(b)
}

// RuleProposal is the typed proposal the model fills through mux.propose_rule. RuleID, when set,
// proposes a new revision of an existing rule.
type RuleProposal struct {
	RuleID string `json:"rule_id,omitempty"`
	Spec
}

// Review is what the user approves: a host-written summary and the exact rule.
type Review struct {
	Summary  string
	Detail   json.RawMessage
	RuleID   string // empty for a new rule
	Revision int
	Hash     string
	Spec     Spec
}

type reviewDetail struct {
	RuleID       string `json:"rule_id,omitempty"`
	Revision     int    `json:"revision"`
	Profile      string `json:"profile"`
	Spec         Spec   `json:"spec"`
	ApprovalHash string `json:"approval_hash"`
}

// AccountAllowed reports whether a caller's grant covers an account on a network.
type AccountAllowed func(network, account string) bool

// ReviewProposal validates a proposal for profile and returns the exact review. It has no side
// effect. allowed, when set, limits the accounts to the caller's grant.
func (s *Service) ReviewProposal(ctx context.Context, profile string, p RuleProposal, allowed AccountAllowed) (Review, error) {
	if profile == "" {
		return Review{}, invalid("profile is required")
	}
	spec := p.Spec
	spec.Normalize()
	if err := spec.Validate(); err != nil {
		return Review{}, err
	}
	now := s.o.Now()
	if spec.ExpiresAt != nil && (!spec.ExpiresAt.After(now) || spec.ExpiresAt.Sub(now) > maxExpiry) {
		return Review{}, invalid("expires_at: must be in the future and within a year")
	}
	check := func(id string) error {
		network := ""
		if s.o.Accounts != nil {
			n, ok := s.o.Accounts(ctx, profile, id)
			if !ok {
				return invalid("accounts: unknown account")
			}
			network = n
		}
		if allowed != nil && !allowed(network, id) {
			return invalid("accounts: account is outside this session's grant")
		}
		return nil
	}
	for _, id := range spec.Accounts {
		if err := check(id); err != nil {
			return Review{}, err
		}
	}
	for _, a := range spec.Actions {
		if a.Turn != nil {
			if err := check(a.Turn.AccountID); err != nil {
				return Review{}, err
			}
		}
	}
	rev := 1
	if p.RuleID != "" {
		cur, err := s.o.Store.Rule(ctx, p.RuleID)
		if err != nil || cur.Profile != profile {
			return Review{}, invalid("rule_id: no such rule")
		}
		rev = cur.Revision + 1
	}
	return s.review(profile, p.RuleID, rev, spec), nil
}

func (s *Service) review(profile, ruleID string, rev int, spec Spec) Review {
	hash := ApprovalHash(profile, rev, spec)
	d, _ := json.Marshal(reviewDetail{RuleID: ruleID, Revision: rev, Profile: profile, Spec: spec, ApprovalHash: hash})
	verb := "New rule"
	if ruleID != "" {
		verb = fmt.Sprintf("Rule revision %d", rev)
	}
	return Review{Summary: verb + ": " + Describe(spec), Detail: d, RuleID: ruleID, Revision: rev, Hash: hash, Spec: spec}
}

// ReviewRule is the review card for a rule's current revision, for a revision awaiting approval.
func (s *Service) ReviewRule(r Rule) Review { return s.review(r.Profile, r.ID, r.Revision, r.Spec) }

// Describe is the host-written one-line description of a spec.
func Describe(spec Spec) string {
	var events []string
	for _, e := range spec.Events {
		switch e {
		case EventIncomingMail:
			events = append(events, "new mail")
		case EventIncomingMessage:
			events = append(events, "new messages")
		}
	}
	var acts []string
	for _, a := range spec.Actions {
		switch {
		case a.Group != nil:
			acts = append(acts, fmt.Sprintf("group notifications by %s every %s", a.Group.GroupBy,
				time.Duration(a.Group.WindowSeconds)*time.Second))
		case a.Draft != nil:
			acts = append(acts, "leave a draft")
		case a.Turn != nil:
			// A rule at the default limits follows the Background AI setting; lower ones are its own.
			act := "run a background AI turn (within the Background AI limits)"
			if a.Turn.MaxCalls < MaxTurnCalls || a.Turn.MaxTokens < DefaultTurnTokens {
				act = fmt.Sprintf("run a background AI turn (up to %d calls, %d tokens)", a.Turn.MaxCalls, a.Turn.MaxTokens)
			}
			if a.Turn.Sends() {
				act += " that sends replies automatically in the matched chat"
			}
			acts = append(acts, act)
		}
	}
	freq := "recurring"
	if spec.Limits.DailyRuns < DefaultDailyRuns {
		freq = fmt.Sprintf("recurring, up to %d runs a day", spec.Limits.DailyRuns)
	}
	if spec.OneShot {
		freq = "once"
	}
	if spec.ExpiresAt != nil {
		freq += ", until " + spec.ExpiresAt.Format(time.RFC3339)
	}
	cond := ""
	if spec.When != nil {
		cond = " matching conditions"
	}
	return fmt.Sprintf("on %s in %d account(s)%s, %s (%s)", strings.Join(events, " or "), len(spec.Accounts),
		cond, strings.Join(acts, "; "), freq)
}

// SaveApproved saves an approved proposal as enabled at the reviewed revision. The caller must
// pass the review the user approved; a rule that changed since is ErrConflict.
func (s *Service) SaveApproved(ctx context.Context, profile, creatingTurn string, rv Review) (Rule, error) {
	now := s.o.Now()
	r := Rule{ID: rv.RuleID, Revision: rv.Revision, Profile: profile, CreatingTurn: creatingTurn,
		State: StateEnabled, Spec: rv.Spec, CreatedAt: now, UpdatedAt: now, PolicyVersion: PolicyVersion}
	r.ApprovalHash = r.Hash()
	if r.ApprovalHash != rv.Hash {
		return Rule{}, ErrConflict
	}
	prev := 0
	if r.ID == "" {
		r.ID = newRuleID()
	} else {
		prev = rv.Revision - 1
	}
	if err := s.o.Store.SaveRule(ctx, r, prev); err != nil {
		return Rule{}, err
	}
	if prev != 0 {
		return s.o.Store.Rule(ctx, r.ID)
	}
	return r, nil
}

// Edit replaces a rule's spec from the Rules list. Any change creates an inactive revision
// awaiting approval; the rule does not run until Approve.
func (s *Service) Edit(ctx context.Context, id string, spec Spec) (Rule, error) {
	cur, err := s.o.Store.Rule(ctx, id)
	if err != nil {
		return Rule{}, err
	}
	// The user's request and the switch are host-held: an edit keeps them as they are.
	if t, prev := spec.Turn(), cur.Spec.Turn(); t != nil {
		t.UserRequest, t.AutoSend = "", false
		if prev != nil {
			t.UserRequest, t.AutoSend = prev.UserRequest, prev.AutoSend
		}
	}
	spec.Normalize()
	if err := spec.Validate(); err != nil {
		return Rule{}, err
	}
	if ApprovalHash(cur.Profile, cur.Revision, spec) == cur.Hash() {
		return cur, nil
	}
	next := cur
	next.Revision, next.Spec, next.State, next.ApprovalHash = cur.Revision+1, spec, StateAwaitingApproval, ""
	next.UpdatedAt = s.o.Now()
	if err := s.o.Store.SaveRule(ctx, next, cur.Revision); err != nil {
		return Rule{}, err
	}
	return next, nil
}

// SetAutoSend is the user's Sends automatically switch on a rule in the Rules list. It changes
// only that switch, at once and at the same revision: the tap is the user's own, so a rule whose
// approval covered its revision stays approved. Turning it on needs a stored request that asks
// mux to send.
func (s *Service) SetAutoSend(ctx context.Context, id string, on bool) (Rule, error) {
	cur, err := s.o.Store.Rule(ctx, id)
	if err != nil {
		return Rule{}, err
	}
	t := cur.Spec.Turn()
	if t == nil {
		return Rule{}, invalid("auto_send: this rule runs no background turn")
	}
	if on && !t.MaySend() {
		return Rule{}, invalid("auto_send: the request that asked for this rule does not ask mux to send")
	}
	if t.AutoSend == on {
		return cur, nil
	}
	approved := cur.Approved()
	t.AutoSend = on
	if approved {
		cur.ApprovalHash = cur.Hash()
	}
	cur.UpdatedAt = s.o.Now()
	if err := s.o.Store.SaveRule(ctx, cur, cur.Revision); err != nil {
		return Rule{}, err
	}
	return cur, nil
}

// Approve is the user's approval of a revision awaiting approval, from its review card. hash
// must be the hash the card showed.
func (s *Service) Approve(ctx context.Context, id string, revision int, hash string) (Rule, error) {
	cur, err := s.o.Store.Rule(ctx, id)
	if err != nil {
		return Rule{}, err
	}
	// An edited revision, or one approved under an older policy, can be approved again.
	if cur.Revision != revision || (cur.State != StateAwaitingApproval && cur.Approved()) || cur.Hash() != hash {
		return Rule{}, ErrConflict
	}
	cur.State, cur.ApprovalHash, cur.PolicyVersion, cur.UpdatedAt = StateEnabled, hash, PolicyVersion, s.o.Now()
	cur.NextEligible = time.Time{}
	if err := s.o.Store.SaveRule(ctx, cur, revision); err != nil {
		return Rule{}, err
	}
	return cur, nil
}

// Pause pauses an enabled rule.
func (s *Service) Pause(ctx context.Context, id string) error {
	cur, err := s.o.Store.Rule(ctx, id)
	if err != nil {
		return err
	}
	return s.o.Store.SetState(ctx, id, cur.Revision, []RuleState{StateEnabled}, StatePaused, s.o.Now())
}

// Resume re-enables a paused rule whose approval still covers its revision.
func (s *Service) Resume(ctx context.Context, id string) error {
	cur, err := s.o.Store.Rule(ctx, id)
	if err != nil {
		return err
	}
	if !cur.Approved() {
		return ErrConflict
	}
	return s.o.Store.SetState(ctx, id, cur.Revision, []RuleState{StatePaused}, StateEnabled, s.o.Now())
}

// Delete removes a rule.
func (s *Service) Delete(ctx context.Context, id string) error { return s.o.Store.DeleteRule(ctx, id) }

// PauseAll pauses or resumes every rule of a profile.
func (s *Service) PauseAll(ctx context.Context, profile string, paused bool) error {
	return s.o.Store.SetGlobalPaused(ctx, profile, paused)
}

// AllPaused reports whether every rule of a profile is paused.
func (s *Service) AllPaused(ctx context.Context, profile string) (bool, error) {
	return s.o.Store.GlobalPaused(ctx, profile)
}

// RuleView is one row of the Rules list.
type RuleView struct {
	Rule
	// Display is the state to show: the stored state, or "expired" or "needs_approval".
	// NextEligible is zero when the rule can match now.
	Display string
	// Hash is the approval hash of the current revision, which Approve takes for a revision
	// awaiting approval.
	Hash string
	// MaySend is whether the user's request for the rule asks mux to send, so the Sends
	// automatically switch may be on; AutoSend is whether it is.
	MaySend  bool
	AutoSend bool
}

// List returns the Rules list for a profile: state, next eligible match and last outcome.
func (s *Service) List(ctx context.Context, profile string) ([]RuleView, error) {
	rules, err := s.o.Store.Rules(ctx, profile)
	if err != nil {
		return nil, err
	}
	now := s.o.Now()
	out := make([]RuleView, 0, len(rules))
	for _, r := range rules {
		v := RuleView{Rule: r, Display: string(r.State), Hash: r.Hash()}
		if t := r.Spec.Turn(); t != nil {
			v.MaySend, v.AutoSend = t.MaySend(), t.Sends()
		}
		switch {
		case r.Expired(now):
			v.Display = "expired"
		case r.State != StateAwaitingApproval && !r.Approved():
			v.Display = "needs_approval"
		}
		if !r.NextEligible.After(now) {
			v.NextEligible = time.Time{}
		}
		out = append(out, v)
	}
	return out, nil
}

// Log returns the newest run log entries for a profile.
func (s *Service) Log(ctx context.Context, profile string, limit int) ([]LogEntry, error) {
	return s.o.Store.Log(ctx, profile, limit)
}

// ClearLog clears a profile's run log.
func (s *Service) ClearLog(ctx context.Context, profile string) error {
	return s.o.Store.ClearLog(ctx, profile)
}

// Prune applies run log retention: 7 days or 1,000 entries, whichever is smaller.
func (s *Service) Prune(ctx context.Context) error {
	return s.o.Store.Prune(ctx, s.o.Now(), LogMaxEntries)
}

// Preview tests a rule against a synthetic event from the Rules list, without claiming,
// reserving or acting. Live is forced on, so only the conditions decide.
func (s *Service) Preview(ctx context.Context, id string, ev Event) (bool, error) {
	r, err := s.o.Store.Rule(ctx, id)
	if err != nil {
		return false, err
	}
	ev.Live = true
	ev.Profile = r.Profile
	return r.Spec.Matches(ev), nil
}

// runBudget is a Store that can reserve background runs no rule claims and report usage (SQLStore).
type runBudget interface {
	ReserveRun(ctx context.Context, day, scope, key string, dailyRuns int, account string, tokens, accountDaily int) (string, error)
	SettleRun(ctx context.Context, day, account string, reserved, used int) error
	Usage(ctx context.Context, day string) (Usage, error)
}

// Reservation is a background run's reserved budget and its per-run bounds. Reason is set, and
// nothing reserved, when the run may not start: a daily limit is used up, or Background AI is off.
type Reservation struct {
	Day     string
	Account string
	Tokens  int
	Run     RunBounds
	Reason  string
}

// ReasonOff is the reason a run does not start while Background AI is Off.
const ReasonOff = "background_ai_off"

// ReserveRun reserves a background run outside the rules, such as a scheduled follow-up's, under
// the Background AI setting (mux-ai.md "Background AI setting"). With limits it takes one of the
// daily runs for scope and key and the run's tokens from the provider account's daily budget. No
// limits reserves nothing but still counts the run. Off refuses it.
func (s *Service) ReserveRun(ctx context.Context, scope, key, account string) (Reservation, error) {
	rb, ok := s.o.Store.(runBudget)
	if !ok {
		return Reservation{}, errors.New("muxrules: the store cannot reserve runs")
	}
	bg := s.background(ctx)
	r := Reservation{Day: s.today(), Account: account, Run: bg.Run()}
	if bg.Mode == ModeOff {
		r.Reason = ReasonOff
		return r, nil
	}
	dailyRuns, tokens, accountDaily := 0, 0, 0
	if bg.Budgeted() {
		dailyRuns, tokens, accountDaily = bg.Limits.DailyRuns, r.Run.Tokens, bg.Limits.AccountDailyTokens
	}
	reason, err := rb.ReserveRun(ctx, r.Day, scope, key, dailyRuns, account, tokens, accountDaily)
	if err != nil {
		return Reservation{}, err
	}
	if reason != "" {
		r.Reason = reason
		return r, nil
	}
	r.Tokens = tokens
	return r, nil
}

// SettleRun records what a run used: it gives back the unused part of a reservation, and counts the
// tokens of a run that reserved none.
func (s *Service) SettleRun(ctx context.Context, r Reservation, used int) error {
	rb, ok := s.o.Store.(runBudget)
	if !ok || r.Reason != "" || (r.Tokens == 0 && used <= 0) {
		return nil
	}
	return rb.SettleRun(ctx, r.Day, r.Account, r.Tokens, used)
}

// Usage is today's background use: each provider account's tokens and each rule's and follow-up's
// runs.
func (s *Service) Usage(ctx context.Context) (Usage, error) {
	rb, ok := s.o.Store.(runBudget)
	if !ok {
		return Usage{Day: s.today()}, nil
	}
	return rb.Usage(ctx, s.today())
}

// today is the budget day in the user's time zone.
func (s *Service) today() string { return s.o.Now().In(s.o.Location).Format(time.DateOnly) }
