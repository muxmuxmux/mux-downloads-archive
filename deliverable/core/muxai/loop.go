package muxai

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode"

	"most/core/toolbroker"
)

// Session is the host-owned conversation state. The loop reloads it before every model call, so
// the Store stays the source of truth.
type Session interface {
	Items(ctx context.Context) ([]Item, error)
	Append(ctx context.Context, it Item) error
}

// Approval is a pending single-use approval, bound to the turn, the call, the argument hash, the
// account, the grant epoch and an expiry.
type Approval struct {
	ID        string          `json:"id"`
	TurnID    string          `json:"turn_id"`
	CallID    string          `json:"call_id"`
	Tool      string          `json:"tool"`
	Action    string          `json:"action"`
	Args      json.RawMessage `json:"args"`
	ArgsHash  string          `json:"args_hash"`
	Account   string          `json:"account"`
	Profile   string          `json:"profile"`
	Epoch     int64           `json:"epoch"`
	ExpiresAt time.Time       `json:"expires_at"`
	// Device approvals are decided on the device tool's own native card, which mints the ref
	// itself; the host passes it back in ExternalRef.
	Device      bool   `json:"device,omitempty"`
	ExternalRef string `json:"-"`
	// Proposal is the registry's reviewable proposal, when the registry creates one.
	Proposal *Proposal `json:"proposal,omitempty"`
}

// Decision is the user's answer on an approval card.
type Decision string

const (
	Approve Decision = "approve"
	Decline Decision = "decline"
)

// Status is how a turn run ended.
type Status string

const (
	StatusCompleted Status = "completed"
	StatusAwaiting  Status = "awaiting_approval"
	StatusCancelled Status = "cancelled"
	StatusFailed    Status = "failed"
	StatusCapped    Status = "capped"
)

// Hooks receive streaming events for the UI. All are optional.
type Hooks struct {
	// OnDelta is the next text of the reply that will be stored under history ID itemID.
	OnDelta func(itemID, text string)
	// OnStatus is each change of the turn's live state; Run and Resume end with StateIdle, or
	// StateApproval when the turn waits for an approval.
	OnStatus     func(s TurnStatus)
	OnToolCall   func(it Item)
	OnToolResult func(it Item)
	OnApproval   func(a Approval)
	// OnUnrequested reports a call refused because the user's words did not ask for it: the
	// tool, the action it needed and the actions the turn's intent has. No message text.
	OnUnrequested func(tool, action string, intent []string)
}

// Turn configures one turn.
type Turn struct {
	Principal    Principal
	Provider     Provider
	Model        string
	ContextLimit int // tokens; 0 = 128k
	MaxOutput    int
	MaxCalls     int // model calls per run, at most InteractiveMaxCalls; 0 = 20 (3 for a background turn)
	MaxTokens    int // total tokens per run; 0 = unlimited
	Instructions string
	Registries   Registries
	Session      Session
	Hooks        Hooks
	// Eligible reports whether an item may go to this account's model under its egress policy.
	// Nil allows every non-hidden item.
	Eligible func(Item) bool
	// Estimator calibrates payload estimates; shared across turns of a conversation.
	Estimator *Estimator
	// LoadAttachment reads an attached file for a request. Nil sends every attached file as
	// unreadable; locations need no loading.
	LoadAttachment AttachmentLoader
	// ApprovalTTL bounds a pending approval. 0 = 10 minutes.
	ApprovalTTL time.Duration
	Now         func() time.Time
	// Zone is the device's time zone. When set, every model call's instructions end with the
	// current local date and time (NowLine), computed fresh for that call and never stored.
	Zone func() *time.Location

	// replyID is the history ID the next reply text is stored under. It is named before the
	// text streams, so the app keys the streaming bubble and the stored item alike, and it
	// survives a wait for approval.
	replyID string
}

// nextReplyID is the history ID the next reply text is stored under.
func (t *Turn) nextReplyID() string {
	if t.replyID == "" {
		t.replyID = newID("msg_")
	}
	return t.replyID
}

func (t *Turn) status(state, tool string, args []byte) {
	if t.Hooks.OnStatus == nil {
		return
	}
	id := ""
	if state != StateIdle {
		// An idle turn has no next reply.
		id = t.nextReplyID()
	}
	t.Hooks.OnStatus(TurnStatus{State: state, ItemID: id, Tool: tool, Args: args})
}

// finish reports the turn's last state: waiting for an approval, or idle.
func (t *Turn) finish(r Result) Result {
	if r.Status == StatusAwaiting {
		t.status(StateApproval, "", nil)
	} else {
		t.status(StateIdle, "", nil)
	}
	return r
}

// Result is the outcome of Run or Resume.
type Result struct {
	Status   Status
	Pending  *Approval
	Usage    Usage
	Calls    int
	Err      error
	Provider string
	Model    string
}

const defaultContextLimit = 128000

func (t *Turn) now() time.Time {
	if t.Now != nil {
		return t.Now()
	}
	return time.Now()
}

// instructions are the host instructions for one model call: the turn's own, then the current
// local date and time when the host gave a zone.
func (t *Turn) instructions() string {
	if t.Zone == nil {
		return t.Instructions
	}
	return t.Instructions + "\n\n" + NowLine(t.now(), t.Zone())
}

// NowLine names the current local date, weekday, time and zone with its UTC offset, for example
// "Now: Thursday, 2026-12-03 08:00 (America/Toronto, UTC-05:00)." It is host-written and goes in
// the instructions, never in a user item, so it cannot widen a turn's intent.
func NowLine(now time.Time, loc *time.Location) string {
	if loc == nil {
		loc = time.UTC
	}
	n := now.In(loc)
	return fmt.Sprintf("Now: %s, %s (%s, UTC%s). Read today, tomorrow and other relative dates in this time zone.",
		n.Weekday(), n.Format("2006-01-02 15:04"), loc.String(), n.Format("-07:00"))
}

// InteractiveMaxCalls and InteractiveTimeout bound one interactive reply. No background run goes
// past them, whatever the Background AI setting (mux-ai.md "Background AI setting").
const (
	InteractiveMaxCalls = 20
	InteractiveTimeout  = 10 * time.Minute
)

func (t *Turn) maxCalls() int {
	switch {
	case t.MaxCalls > 0:
		return min(t.MaxCalls, InteractiveMaxCalls)
	case t.Principal.Background:
		return 3
	default:
		// Searching takes several broadening steps before an answer.
		return InteractiveMaxCalls
	}
}

func newID(prefix string) string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return prefix + hex.EncodeToString(b)
}

// Run starts a turn after the host has appended the trusted user item to the session.
func (t *Turn) Run(ctx context.Context) Result {
	return t.finish(t.loop(ctx, nil))
}

// Resume continues a turn after the user decided on its pending approval. The host passes the
// stored approval and the decision; a binding mismatch, expiry or revocation resolves the call
// without a side effect.
func (t *Turn) Resume(ctx context.Context, a Approval, d Decision) Result {
	return t.finish(t.loop(ctx, &resumeState{approval: a, decision: d}))
}

type resumeState struct {
	approval Approval
	decision Decision
}

// loopState is the per-run in-memory overlay: restricted results the model may see for the rest
// of this run, keyed by call ID.
type loopState struct {
	restricted map[string]json.RawMessage
	usage      Usage
	calls      int
	provider   string
	model      string
}

func (t *Turn) loop(ctx context.Context, rs *resumeState) Result {
	st := &loopState{restricted: map[string]json.RawMessage{}}
	res := func(s Status, err error, pending *Approval) Result {
		return Result{Status: s, Err: err, Pending: pending, Usage: st.usage, Calls: st.calls,
			Provider: st.provider, Model: st.model}
	}
	if strings.TrimSpace(t.Model) == "" {
		// A provider answers an empty model with a bare 400; say what is missing instead.
		return res(StatusFailed, &ProviderError{Class: ErrBadRequest, Code: "model_missing",
			Message: "No model is chosen for this mux assistant account. Choose one in its settings."}, nil)
	}
	if t.Estimator == nil {
		t.Estimator = &Estimator{}
	}
	descs, owners, err := t.Registries.List(ctx, t.Principal)
	if err != nil {
		return res(StatusFailed, err, nil)
	}
	byName := map[string]ToolDescriptor{}
	for _, d := range descs {
		byName[d.Name] = d
	}
	tools := offered(descs, t.Principal)

	if rs != nil {
		if err := t.resolveApproval(ctx, st, rs, byName, owners); err != nil {
			return res(StatusFailed, err, nil)
		}
	}
	// Answer calls left open by a previous run (crash, restart) before the next model call.
	if p, err := t.runOpenCalls(ctx, st, byName, owners); err != nil || p != nil {
		if errors.Is(err, context.Canceled) {
			return t.cancelled(st)
		}
		if p != nil {
			return res(StatusAwaiting, nil, p)
		}
		return res(StatusFailed, err, nil)
	}

	ctxRetries := 0
	emptyRetries := 0
	for {
		if st.calls >= t.maxCalls() {
			return res(StatusCapped, fmt.Errorf("the turn reached its limit of %d model calls", t.maxCalls()), nil)
		}
		if t.MaxTokens > 0 && st.usage.InputTokens+st.usage.OutputTokens >= t.MaxTokens {
			return res(StatusCapped, fmt.Errorf("the turn reached its token budget"), nil)
		}
		items, err := t.Session.Items(ctx)
		if err != nil {
			return res(StatusFailed, err, nil)
		}
		payload, err := t.payload(ctx, st, items, tools, false)
		if err != nil {
			if ctx.Err() != nil {
				return t.cancelled(st)
			}
			return res(StatusFailed, err, nil)
		}
		payload = prepareAttachments(ctx, t.Provider, payload, t.LoadAttachment)
		instructions := t.instructions()
		req := Request{Instructions: instructions, Items: payload, Tools: wireTools(tools),
			Model: t.Model, MaxOutput: t.MaxOutput}
		var text []byte
		var calls []Event
		var done Event
		st.calls++
		replyID := t.nextReplyID()
		t.status(StateThinking, "", nil)
		err = t.Provider.Stream(ctx, req, func(ev Event) {
			switch ev.Type {
			case EventTextDelta:
				if len(text) == 0 && ev.Text != "" {
					t.status(StateTyping, "", nil)
				}
				text = append(text, ev.Text...)
				if t.Hooks.OnDelta != nil {
					t.Hooks.OnDelta(replyID, ev.Text)
				}
			case EventToolCall:
				calls = append(calls, ev)
			case EventDone:
				done = ev
			}
		})
		if err != nil {
			if ctx.Err() != nil {
				if len(text) > 0 {
					_ = t.appendAssistant(context.WithoutCancel(ctx), string(text), Event{}, true)
				}
				return t.cancelled(st)
			}
			if IsClass(err, ErrContextLength) && ctxRetries < 2 {
				ctxRetries++
				if _, cerr := t.payload(ctx, st, items, tools, true); cerr != nil {
					return res(StatusFailed, cerr, nil)
				}
				continue
			}
			return res(StatusFailed, err, nil)
		}
		st.usage.add(done.Usage)
		t.Estimator.Observe(estimateBytes(instructions, payload, tools), done.Usage.InputTokens)
		st.provider = t.Provider.Name()
		st.model = done.Model
		if len(text) == 0 && len(calls) == 0 {
			if emptyRetries < 1 {
				emptyRetries++
				continue
			}
			return res(StatusFailed, errors.New("the model returned an empty reply"), nil)
		}
		if len(text) > 0 {
			if err := t.appendAssistant(ctx, string(text), done, false); err != nil {
				return res(StatusFailed, err, nil)
			}
		}
		if len(calls) == 0 {
			return res(StatusCompleted, nil, nil)
		}
		for i, c := range calls {
			it := Item{ID: newID("call_"), Kind: KindToolCall, Trust: TrustModelOutput, CallID: c.CallID,
				Tool: c.Tool, Args: c.Args, AccountID: t.Principal.Account, Provider: t.Provider.Name(),
				Model: done.Model, ModelWithheld: done.Model == ""}
			if i == 0 && len(text) == 0 {
				// A call that wrote no reply keeps its usage on its first tool call.
				it.Usage = usageOf(done)
			}
			if it.CallID == "" {
				it.CallID = newID("c_")
			}
			if err := t.Session.Append(ctx, it); err != nil {
				return res(StatusFailed, err, nil)
			}
			if t.Hooks.OnToolCall != nil {
				t.Hooks.OnToolCall(it)
			}
		}
		p, err := t.runOpenCalls(ctx, st, byName, owners)
		if errors.Is(err, context.Canceled) || ctx.Err() != nil {
			return t.cancelled(st)
		}
		if err != nil {
			return res(StatusFailed, err, nil)
		}
		if p != nil {
			return res(StatusAwaiting, nil, p)
		}
	}
}

func wireTools(ds []ToolDescriptor) []ToolSpec {
	out := make([]ToolSpec, 0, len(ds))
	for _, d := range ds {
		out = append(out, ToolSpec{Name: wireName(d.Name), Description: d.Description, Parameters: d.Schema})
	}
	return out
}

func (t *Turn) appendAssistant(ctx context.Context, text string, done Event, partial bool) error {
	id := t.nextReplyID()
	// The next reply text, after this one's tool calls, gets a new ID.
	t.replyID = ""
	it := Item{ID: id, Kind: KindAssistant, Trust: TrustModelOutput, Text: text,
		AccountID: t.Principal.Account, Provider: t.Provider.Name(), Model: done.Model,
		ModelWithheld: done.Model == "", Usage: usageOf(done)}
	if partial {
		it.Text += "\n\n(cancelled)"
	}
	return t.Session.Append(ctx, it)
}

// usageOf is a model call's reported usage, or nil when the provider reported none.
func usageOf(done Event) *Usage {
	if !done.Usage.reported() {
		return nil
	}
	u := done.Usage.withTotal()
	return &u
}

// cancelled writes a synthetic result for every call that has none, so the next turn's payload
// is well-formed and no call is left to run later.
func (t *Turn) cancelled(st *loopState) Result {
	ctx := context.Background()
	items, err := t.Session.Items(ctx)
	if err == nil {
		for _, c := range openCalls(items) {
			_ = t.Session.Append(ctx, syntheticResult(c, "cancelled", "The user cancelled this call. Nothing was done."))
		}
	}
	return Result{Status: StatusCancelled, Usage: st.usage, Calls: st.calls, Provider: st.provider, Model: st.model}
}

func syntheticResult(call Item, class, msg string) Item {
	b, _ := json.Marshal(map[string]string{"status": class, "message": msg})
	return Item{ID: newID("res_"), Kind: KindToolResult, Trust: TrustUntrustedData, CallID: call.CallID,
		Tool: call.Tool, Result: b, IsError: true, Synthetic: true}
}

// openCalls returns tool calls in history order that have no result yet.
func openCalls(items []Item) []Item {
	answered := map[string]bool{}
	for _, it := range items {
		if it.Kind == KindToolResult {
			answered[it.CallID] = true
		}
	}
	var open []Item
	for _, it := range items {
		if it.Kind == KindToolCall && !answered[it.CallID] {
			open = append(open, it)
		}
	}
	return open
}

// MaxConcurrentReads bounds the reads of one model response that run at once.
const MaxConcurrentReads = 4

// runOpenCalls executes open calls in order. A run of consecutive plain reads executes
// concurrently and stores its results in call order. A call that needs approval stops the run and
// returns its pending approval; later calls stay open until the run resumes.
func (t *Turn) runOpenCalls(ctx context.Context, st *loopState, byName map[string]ToolDescriptor,
	owners map[string]Registry) (*Approval, error) {
	items, err := t.Session.Items(ctx)
	if err != nil {
		return nil, err
	}
	open := openCalls(items)
	concurrent := func(c Item) bool {
		d, ok := byName[c.Tool]
		return ok && owners[c.Tool] != nil && d.ConcurrentRead()
	}
	for i := 0; i < len(open); i++ {
		call := open[i]
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if concurrent(call) {
			j := i + 1
			for j < len(open) && concurrent(open[j]) {
				j++
			}
			if j-i > 1 {
				p, err := t.runReads(ctx, st, open[i:j], byName, owners)
				if err != nil || p != nil {
					return p, err
				}
				i = j - 1
				continue
			}
		}
		d, ok := byName[call.Tool]
		reg := owners[call.Tool]
		switch {
		case !ok || reg == nil:
			if err := t.Session.Append(ctx, syntheticResult(call, "unknown_tool", "No such tool.")); err != nil {
				return nil, err
			}
			continue
		case t.Principal.Background && (d.Device || (d.Class != ClassRead && !d.AutoApproved)):
			if err := t.Session.Append(ctx, syntheticResult(call, "not_permitted",
				"Background turns can only read.")); err != nil {
				return nil, err
			}
			continue
		case d.NeedsApproval() && !t.Principal.Intent.Allows(d.Action):
			// Outside what the user asked for: refused with no proposal and no approval card.
			// A note the user cannot act on says what the mux assistant wanted; only the user's next
			// message can ask for it (mux-ai.md "Prompt-injection safety").
			if err := t.Session.Append(ctx, syntheticResult(call, "approval_required",
				"The user's message did not ask for this action in words mux recognises, so it did not run and no "+
					"approval was offered. Do not say that mux blocked or refused the user. In one short sentence, "+
					"offer to do it if they ask directly, for example \"read it aloud\" or \"send it\".")); err != nil {
				return nil, err
			}
			if t.Hooks.OnUnrequested != nil {
				t.Hooks.OnUnrequested(call.Tool, d.Action, t.Principal.Intent.Keys())
			}
			note := Item{ID: newID("note_"), Kind: KindCard, Trust: TrustHostCard,
				Text: "mux wanted to " + actionPhrase(d) + ". Reply to ask for it if you want it."}
			note.Result, _ = json.Marshal(map[string]string{"card": "unrequested", "tool": call.Tool})
			if err := t.Session.Append(ctx, note); err != nil {
				return nil, err
			}
			continue
		case d.NeedsApproval() && !d.AutoApproved:
			a := Approval{ID: newID("apr_"), TurnID: t.Principal.TurnID, CallID: call.CallID, Tool: call.Tool,
				Action: d.Action, Args: call.Args, ArgsHash: ArgsHash(call.Args), Account: t.Principal.Account,
				Profile: t.Principal.Profile, Epoch: t.Principal.Epoch, ExpiresAt: t.now().Add(t.approvalTTL()),
				Device: d.Device}
			if pr, ok := reg.(Proposer); ok {
				prop, err := pr.Propose(ctx, t.Principal, call.Tool, call.Args)
				if err != nil {
					msg := "The approval card could not be created. Nothing was sent or changed."
					var te *toolbroker.Error
					if errors.As(err, &te) && te.Class == toolbroker.ErrInvalidArgument && te.Message != "" {
						// The host's own words about the arguments, so the model can fix the call or
						// ask the user (mux.send_feedback lists the accounts that can send). They reach
						// the model, so invalid_argument messages must be host-written and never carry
						// third-party content; the text is still flattened to one line and capped.
						msg = "The approval card could not be created: " + hostErrorText(te.Message) + ". Nothing was sent or changed."
					}
					if err := t.Session.Append(ctx, syntheticResult(call, errorClassOf(err), msg)); err != nil {
						return nil, err
					}
					continue
				}
				a.Proposal = &prop
			}
			if t.Hooks.OnApproval != nil {
				t.Hooks.OnApproval(a)
			}
			return &a, nil
		}
		t.status(StateTool, call.Tool, call.Args)
		r, err := reg.Invoke(ctx, t.Principal, call.Tool, call.Args, nil)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			r = ToolResult{ErrorClass: "temporarily_unavailable"}
		}
		if r.Pending != nil {
			if p, err := t.pending(ctx, call, d, reg, r); err != nil || p != nil {
				return p, err
			}
			continue
		}
		if err := t.storeResult(ctx, st, call, r); err != nil {
			return nil, err
		}
	}
	return nil, nil
}

// pending handles a call the registry answered with a proposal: allowed by the user's settings,
// but this one still needs their tap (a network that forbids automation, an Incognito chat). An
// interactive turn shows the same card as an Ask action; a background turn records that nothing
// was done. A nil approval means the call has its result.
func (t *Turn) pending(ctx context.Context, call Item, d ToolDescriptor, reg Registry, r ToolResult) (*Approval, error) {
	pr, _ := reg.(Proposer)
	if t.Principal.Background || pr == nil {
		if pr != nil {
			_ = pr.Decline(r.Pending.ID)
		}
		return nil, t.Session.Append(ctx, syntheticResult(call, "approval_required",
			"This action needs the user's tap, so it was not done."))
	}
	a := Approval{ID: newID("apr_"), TurnID: t.Principal.TurnID, CallID: call.CallID, Tool: call.Tool,
		Action: d.Action, Args: call.Args, ArgsHash: ArgsHash(call.Args), Account: t.Principal.Account,
		Profile: t.Principal.Profile, Epoch: t.Principal.Epoch, ExpiresAt: t.now().Add(t.approvalTTL()),
		Proposal: r.Pending}
	if t.Hooks.OnApproval != nil {
		t.Hooks.OnApproval(a)
	}
	return &a, nil
}

// runReads runs plain reads concurrently, at most MaxConcurrentReads at a time, then stores their
// results one by one in call order, so the Session and the loop state are only touched here. A
// cancelled turn stores nothing: the caller gives every open call its cancelled result.
func (t *Turn) runReads(ctx context.Context, st *loopState, calls []Item, byName map[string]ToolDescriptor,
	owners map[string]Registry) (*Approval, error) {
	// One status for the batch: the first read's label, never its arguments.
	t.status(StateTool, calls[0].Tool, nil)
	results := make([]ToolResult, len(calls))
	errs := make([]error, len(calls))
	sem := make(chan struct{}, MaxConcurrentReads)
	var wg sync.WaitGroup
	for k, call := range calls {
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				errs[k] = ctx.Err()
				return
			}
			defer func() { <-sem }()
			results[k], errs[k] = owners[call.Tool].Invoke(ctx, t.Principal, call.Tool, call.Args, nil)
		}()
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	for k, call := range calls {
		r := results[k]
		if errs[k] != nil {
			r = ToolResult{ErrorClass: "temporarily_unavailable"}
		}
		if r.Pending != nil {
			// A read the user's settings send to a card. The reads after it stay open and run
			// again when the turn resumes; reads change nothing.
			if p, err := t.pending(ctx, call, byName[call.Tool], owners[call.Tool], r); err != nil || p != nil {
				return p, err
			}
			continue
		}
		if err := t.storeResult(ctx, st, call, r); err != nil {
			return nil, err
		}
	}
	return nil, nil
}

func (t *Turn) approvalTTL() time.Duration {
	if t.ApprovalTTL > 0 {
		return t.ApprovalTTL
	}
	return 10 * time.Minute
}

func (t *Turn) storeResult(ctx context.Context, st *loopState, call Item, r ToolResult) error {
	it := Item{ID: newID("res_"), Kind: KindToolResult, Trust: TrustUntrustedData, CallID: call.CallID, Tool: call.Tool}
	switch {
	case r.ErrorClass != "":
		it.IsError = true
		it.Result, _ = json.Marshal(map[string]string{"status": r.ErrorClass})
	case r.Restricted:
		st.restricted[call.CallID] = r.Data
		it.Result = r.Receipt
		if len(it.Result) == 0 {
			it.Result = json.RawMessage(`{"status":"done","restricted":true}`)
		}
	default:
		it.Result = r.Data
	}
	if err := t.Session.Append(ctx, it); err != nil {
		return err
	}
	if t.Hooks.OnToolResult != nil {
		t.Hooks.OnToolResult(it)
	}
	return nil
}

// resolveApproval checks the decision against the stored approval and the live principal, then
// invokes the call once or writes a declined result. The host deletes the approval after this
// returns, whatever the outcome, so it is single-use.
func (t *Turn) resolveApproval(ctx context.Context, st *loopState, rs *resumeState, byName map[string]ToolDescriptor,
	owners map[string]Registry) error {
	a := rs.approval
	items, err := t.Session.Items(ctx)
	if err != nil {
		return err
	}
	var call *Item
	for _, c := range openCalls(items) {
		if c.CallID == a.CallID {
			c := c
			call = &c
		}
	}
	if call == nil {
		return nil // already resolved
	}
	pr, _ := owners[call.Tool].(Proposer)
	reject := func(class, msg string) error {
		if pr != nil && a.Proposal != nil && !a.Device {
			_ = pr.Decline(a.Proposal.ID)
		}
		return t.Session.Append(ctx, syntheticResult(*call, class, msg))
	}
	switch {
	case rs.decision != Approve:
		return reject("declined", "The user declined. Nothing was done.")
	case t.now().After(a.ExpiresAt):
		return reject("expired", "The approval expired. Nothing was done.")
	case a.TurnID != t.Principal.TurnID || a.Account != t.Principal.Account || a.Profile != t.Principal.Profile:
		return reject("stale_review", "The approval does not match this turn. Nothing was done.")
	case a.Epoch != t.Principal.Epoch:
		return reject("stale_review", "Access changed since the approval card was shown. Nothing was done.")
	case a.Tool != call.Tool || a.ArgsHash != ArgsHash(call.Args):
		return reject("stale_review", "The action changed since the approval card was shown. Nothing was done.")
	}
	d, ok := byName[call.Tool]
	reg := owners[call.Tool]
	requested := t.Principal.Intent.Allows(d.Action)
	if !ok || reg == nil || t.Principal.Background || !requested ||
		a.Device != d.Device {
		return reject("not_permitted", "This action is no longer permitted. Nothing was done.")
	}
	ref := ApprovalRef{ID: a.ID, ArgsHash: a.ArgsHash}
	switch {
	case a.Device && a.ExternalRef != "":
		ref.ID = a.ExternalRef
	case a.Device:
		return reject("stale_review", "The device approval is missing. Nothing was done.")
	case pr != nil:
		if a.Proposal == nil {
			return reject("stale_review", "The approval is missing. Nothing was done.")
		}
		brokerRef, err := pr.Approve(a.Proposal.ID)
		if err != nil {
			return t.Session.Append(ctx, syntheticResult(*call, "stale_review", "The approval is no longer valid. Nothing was done."))
		}
		ref.ID = brokerRef
	}
	t.status(StateTool, call.Tool, call.Args)
	r, err := reg.Invoke(ctx, t.Principal, call.Tool, call.Args, &ref)
	if err != nil {
		r = ToolResult{ErrorClass: "unknown_outcome"}
	}
	return t.storeResult(ctx, st, *call, r)
}

// errorClassOf returns a typed broker error class, or "internal".
func errorClassOf(err error) string {
	var te *toolbroker.Error
	if errors.As(err, &te) {
		return string(te.Class)
	}
	return "internal"
}

// CloseOpenCalls answers every call that has no result with a synthetic one, for a host that
// restarted while a turn was running or waiting on an approval. Nothing runs later.
func CloseOpenCalls(ctx context.Context, s Session, class, msg string) error {
	items, err := s.Items(ctx)
	if err != nil {
		return err
	}
	for _, c := range openCalls(items) {
		if err := s.Append(ctx, syntheticResult(c, class, msg)); err != nil {
			return err
		}
	}
	return nil
}

// actionPhrase names an action for the note shown when the mux assistant wanted something the user did not
// ask for. It never quotes the call's arguments, which may carry injected text.
func actionPhrase(d ToolDescriptor) string {
	switch {
	case d.Device:
		return "use a device tool (" + d.Name + ")"
	case strings.HasPrefix(d.Action, "email"):
		return "send an email"
	case strings.HasPrefix(d.Action, "chat"):
		return "send or change something in a chat"
	case strings.HasPrefix(d.Action, "drafts"):
		return "save a draft"
	case strings.HasPrefix(d.Action, "calendar"):
		return "change your calendar"
	case strings.HasPrefix(d.Action, "rule"):
		return "create a rule"
	case strings.HasPrefix(d.Action, "feedback"):
		return "send a feedback report"
	case strings.HasPrefix(d.Action, "blasts"):
		return "prepare a broadcast"
	}
	return "use " + d.Name
}

// hostErrorMax caps a host error message passed to the model.
const hostErrorMax = 300

// hostErrorText is a host error message as the model may see it: control characters and line breaks
// become spaces, runs of spaces collapse, and the text is cut to hostErrorMax runes.
func hostErrorText(s string) string {
	var b strings.Builder
	space := false
	for _, r := range s {
		if r < 0x20 || r == 0x7f || r == 0x2028 || r == 0x2029 || unicode.IsSpace(r) {
			if !space && b.Len() > 0 {
				b.WriteByte(' ')
			}
			space = true
			continue
		}
		if unicode.Is(unicode.Cc, r) || unicode.Is(unicode.Cf, r) {
			continue
		}
		space = false
		b.WriteRune(r)
	}
	out := strings.TrimSpace(b.String())
	if r := []rune(out); len(r) > hostErrorMax {
		out = string(r[:hostErrorMax-1]) + "…"
	}
	return out
}
