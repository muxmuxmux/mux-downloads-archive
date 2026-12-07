package phonetools

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	tb "most/core/toolbroker"
)

// Outcome is how the native host ends a device request (phone-tools.md "Outcomes"). Every value
// except OK is also a toolbroker error class.
type Outcome string

const (
	OK                 Outcome = "ok"
	Unavailable        Outcome = Outcome(tb.ErrUnavailable)
	PermissionMissing  Outcome = Outcome(tb.ErrPermissionMissing)
	ForegroundRequired Outcome = Outcome(tb.ErrForegroundRequired)
	Denied             Outcome = Outcome(tb.ErrDenied)
	Cancelled          Outcome = Outcome(tb.ErrCancelled)
	Busy               Outcome = Outcome(tb.ErrBusy)
	Timeout            Outcome = Outcome(tb.ErrTimeout)
)

var hostOutcomes = map[Outcome]bool{
	OK: true, Unavailable: true, PermissionMissing: true, ForegroundRequired: true,
	Denied: true, Cancelled: true, Busy: true, Timeout: true,
}

// Egress is where a session's tool results go: the model and provider of the mux assistant session.
type Egress struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
	OnDevice bool   `json:"on_device"`
}

// Decision tells the mux assistant engine the user's answer to a phone approval card. When Approved,
// the engine repeats the exact call with Ref.
type Decision struct {
	SessionID  string
	ProposalID string
	Approved   bool
	Ref        string
}

// MaxQueued is how many device requests may wait behind the active one.
const MaxQueued = 4

// Options configures a Device. Zero values use the defaults.
type Options struct {
	// Emit publishes an event to the native host (core-api.md "Phone tool bridge").
	Emit func(map[string]any)
	Now  func() time.Time
	// Deadline overrides every request's deadline; tests use it.
	Deadline time.Duration
}

type card struct {
	id      string
	session string
	tool    string
	args    json.RawMessage
	review  tb.Review
	expires time.Time
	timer   *time.Timer
}

type request struct {
	id      string
	session string
	tool    *Tool
	args    map[string]any
	egress  *Egress
	// review asks the host to show a value and its destination before sending it.
	review   bool
	deadline time.Duration
	timer    *time.Timer
	done     chan devResult
}

type devResult struct {
	outcome Outcome
	data    map[string]any
	message string
}

// Device runs phone tools on this device's native host, one request at a time, and shows their
// approval cards one at a time.
type Device struct {
	mu         sync.Mutex
	opts       Options
	out        []map[string]any
	decisions  []Decision
	broker     *tb.Broker
	egress     func(sessionID string) (Egress, bool)
	onDecision func(Decision)
	caps       map[string]bool
	visible    bool
	unlocked   bool
	active     *request
	queue      []*request
	cards      []*card
	shown      *card
}

// New returns a device with no capabilities until the host reports them.
func New(opts Options) *Device {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	return &Device{opts: opts, caps: map[string]bool{}}
}

func newID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// unlock releases the lock, then publishes queued events and decisions outside it.
func (d *Device) unlock() {
	out, decisions, cb := d.out, d.decisions, d.onDecision
	d.out, d.decisions = nil, nil
	d.mu.Unlock()
	if d.opts.Emit != nil {
		for _, e := range out {
			d.opts.Emit(e)
		}
	}
	if cb != nil {
		for _, dc := range decisions {
			cb(dc)
		}
	}
}

func (d *Device) foreground() bool { return d.visible && d.unlocked }

// SetEgress sets how the device learns a session's model destination, shown on approval cards.
func (d *Device) SetEgress(f func(sessionID string) (Egress, bool)) {
	d.mu.Lock()
	defer d.unlock()
	d.egress = f
}

// OnDecision sets the engine's callback for approval decisions.
func (d *Device) OnDecision(f func(Decision)) {
	d.mu.Lock()
	defer d.unlock()
	d.onDecision = f
}

// Register adds every phone tool to the broker's private phone registry. Session tools need their
// scope in the session's grant; per-use tools also need a fresh approval of each exact call.
func (d *Device) Register(b *tb.Broker) error {
	d.mu.Lock()
	d.broker = b
	d.mu.Unlock()
	for _, t := range catalog {
		t := t
		bt := tb.Tool{
			Name: t.Name, Title: t.Title, Description: t.Description, Input: json.RawMessage(t.Schema),
			Scopes: []tb.Scope{tb.Scope(t.Scope())}, Profile: tb.ProfileNone, Interactive: true,
			Annotations: tb.Annotations{ReadOnly: t.Class == ResultCoarse, Idempotent: t.Class == ResultCoarse},
		}
		if t.PerUse {
			bt.Approval = tb.ApprovalAlways
			bt.Prepare = func(_ context.Context, c *tb.Call) (*tb.Review, error) { return d.prepare(t, c) }
			bt.Execute = func(ctx context.Context, c *tb.Call, _ *tb.Review) (*tb.Result, error) {
				return d.execute(ctx, t, c)
			}
		} else {
			bt.Run = func(ctx context.Context, c *tb.Call) (*tb.Result, error) { return d.execute(ctx, t, c) }
		}
		if err := b.Register(tb.RegistryPhone, bt); err != nil {
			return err
		}
	}
	return nil
}

// Supported returns the tools the native host can run now, for narrowing a session's grant.
func (d *Device) Supported() []string {
	d.mu.Lock()
	defer d.unlock()
	var out []string
	for _, t := range catalog {
		if d.caps[t.Name] {
			out = append(out, t.Name)
		}
	}
	return out
}

func (d *Device) parse(t *Tool, raw json.RawMessage) (map[string]any, error) {
	args, err := t.parse(raw)
	if err != nil {
		return nil, tb.Errorf(tb.ErrInvalidArgument, "%s", err.Error())
	}
	return args, nil
}

// prepare builds the approval card's exact review. It has no side effect.
func (d *Device) prepare(t *Tool, c *tb.Call) (*tb.Review, error) {
	args, err := d.parse(t, c.Args)
	if err != nil {
		return nil, err
	}
	d.mu.Lock()
	supported, fg, egressFor := d.caps[t.Name], d.foreground(), d.egress
	d.unlock()
	if !supported {
		return nil, tb.Errorf(tb.ErrUnavailable, "not supported on this device")
	}
	if t.Foreground && !fg {
		return nil, tb.Errorf(tb.ErrForegroundRequired, "ask the user to open mux")
	}
	detail := map[string]any{"tool": t.Name, "args": args, "result_class": t.Class}
	summary := t.Title
	if t.Class == ResultValue {
		if egressFor == nil {
			return nil, tb.Errorf(tb.ErrUnavailable, "this session has no model destination")
		}
		e, ok := egressFor(c.SessionID)
		if !ok || e.Provider == "" || e.Model == "" {
			return nil, tb.Errorf(tb.ErrUnavailable, "this session has no model destination")
		}
		detail["destination"] = e
		where := e.Provider + " " + e.Model
		if e.OnDevice {
			where += " on this device"
		}
		summary = fmt.Sprintf("%s, then send it to %s after you check it", t.Title, where)
	}
	data, _ := json.Marshal(detail)
	return &tb.Review{Summary: summary, Detail: data, ResultClass: string(t.Class)}, nil
}

// execute runs one approved (or session-granted) call on the native host.
func (d *Device) execute(ctx context.Context, t *Tool, c *tb.Call) (*tb.Result, error) {
	args, err := d.parse(t, c.Args)
	if err != nil {
		return nil, err
	}
	var egress *Egress
	if t.Class == ResultValue {
		d.mu.Lock()
		f := d.egress
		d.unlock()
		if f == nil {
			return nil, tb.Errorf(tb.ErrUnavailable, "this session has no model destination")
		}
		e, ok := f(c.SessionID)
		if !ok {
			return nil, tb.Errorf(tb.ErrUnavailable, "this session has no model destination")
		}
		egress = &e
	}
	// Under Allow (the default) the user's request is the consent: no card and no send review.
	// Under Ask the user already allowed the call and also checks the value before it is sent.
	review := t.Class == ResultValue && !c.AutoApproved
	r := d.dispatch(ctx, c.SessionID, t, args, egress, review)
	if r.outcome != OK {
		return nil, tb.Errorf(tb.ErrorClass(r.outcome), "%s", r.message)
	}
	res := &tb.Result{}
	// A user-approved value is for the current turn only: the broker keeps it out of activity and
	// stored outcomes, and the engine out of history, compaction and logs.
	res.Sensitive = t.Class == ResultValue && carriesValue(r.data)
	if err := res.SetData(r.data); err != nil {
		return nil, tb.Errorf(tb.ErrInternal, "internal error")
	}
	return res, nil
}

// carriesValue reports whether a value-class result holds the value itself rather than a receipt.
func carriesValue(data map[string]any) bool {
	for _, k := range []string{"latitude", "text", "value", "images"} {
		if _, ok := data[k]; ok {
			return true
		}
	}
	return false
}

// dispatch queues a device request and waits for it to end.
func (d *Device) dispatch(ctx context.Context, session string, t *Tool, args map[string]any, egress *Egress, review bool) devResult {
	d.mu.Lock()
	if !d.caps[t.Name] {
		d.unlock()
		return devResult{outcome: Unavailable, message: "not supported on this device"}
	}
	if t.Foreground && !d.foreground() {
		d.unlock()
		return devResult{outcome: ForegroundRequired, message: "ask the user to open mux"}
	}
	q := &request{id: newID(), session: session, tool: t, args: args, egress: egress, review: review, done: make(chan devResult, 1)}
	q.deadline = time.Duration(t.deadline(args)) * time.Millisecond
	if d.opts.Deadline > 0 {
		q.deadline = d.opts.Deadline
	}
	switch {
	case d.active == nil:
		d.startLocked(q)
	case len(d.queue) >= MaxQueued:
		d.unlock()
		return devResult{outcome: Busy, message: "another device request is running"}
	default:
		d.queue = append(d.queue, q)
	}
	d.unlock()
	select {
	case r := <-q.done:
		return r
	case <-ctx.Done():
		d.mu.Lock()
		d.finishLocked(q, devResult{outcome: Cancelled, message: "the call was cancelled"}, "cancelled")
		d.unlock()
		return <-q.done
	}
}

func (d *Device) startLocked(q *request) {
	d.active = q
	if q.tool.Foreground && !d.foreground() {
		d.finishLocked(q, devResult{outcome: ForegroundRequired, message: "ask the user to open mux"}, "")
		return
	}
	id := q.id
	q.timer = time.AfterFunc(q.deadline, func() {
		d.mu.Lock()
		defer d.unlock()
		if d.active != nil && d.active.id == id {
			d.finishLocked(d.active, devResult{outcome: Timeout, message: "the device did not answer in time"}, "timeout")
		}
	})
	evt := map[string]any{
		"type": "phone.request", "request_id": q.id, "session_id": q.session, "tool": q.tool.Name,
		"args": q.args, "deadline_ms": q.deadline.Milliseconds(), "result_class": q.tool.Class,
	}
	if q.egress != nil {
		evt["egress"] = q.egress
		evt["review"] = q.review
	}
	d.out = append(d.out, evt)
}

// finishLocked ends q. When q had reached the host and cancelReason is set, the host is told to
// stop and release what it holds.
func (d *Device) finishLocked(q *request, r devResult, cancelReason string) {
	if d.active == q {
		d.active = nil
		if q.timer != nil {
			q.timer.Stop()
		}
		if cancelReason != "" {
			d.out = append(d.out, map[string]any{"type": "phone.cancel", "request_id": q.id, "reason": cancelReason})
		}
	} else {
		found := false
		for i, w := range d.queue {
			if w == q {
				d.queue = append(d.queue[:i], d.queue[i+1:]...)
				found = true
				break
			}
		}
		if !found {
			return
		}
	}
	q.done <- r
	for d.active == nil && len(d.queue) > 0 {
		next := d.queue[0]
		d.queue = d.queue[1:]
		d.startLocked(next)
	}
}

// Complete is the host's answer to a phone.request. It returns false and changes nothing for an
// unknown, finished or expired request.
func (d *Device) Complete(requestID string, outcome Outcome, raw json.RawMessage) bool {
	d.mu.Lock()
	defer d.unlock()
	q := d.active
	if q == nil || q.id != requestID {
		return false
	}
	if !hostOutcomes[outcome] {
		outcome = Unavailable
	}
	if q.tool.Foreground && !d.foreground() {
		d.finishLocked(q, devResult{outcome: Cancelled, message: "mux left the foreground"}, "")
		return true
	}
	r := devResult{outcome: outcome}
	if outcome == OK {
		r.data = q.tool.filterResult(raw)
		if q.tool.fix != nil {
			q.tool.fix(q.args, r.data)
		}
	} else {
		r.message = hostMessage(outcome)
	}
	d.finishLocked(q, r, "")
	return true
}

func hostMessage(o Outcome) string {
	switch o {
	case PermissionMissing:
		return "the device permission for this is not granted"
	case ForegroundRequired:
		return "ask the user to open mux"
	case Denied:
		return "the user declined"
	case Cancelled:
		return "the request was cancelled"
	case Busy:
		return "the device is busy"
	case Timeout:
		return "the device did not answer in time"
	}
	return "not available on this device"
}

// CancelSession stops a session's device work and drops its cards. The engine calls it when the
// session ends or its grant changes.
func (d *Device) CancelSession(sessionID string) {
	d.mu.Lock()
	defer d.unlock()
	for _, q := range append([]*request{d.active}, d.queue...) {
		if q != nil && q.session == sessionID {
			d.finishLocked(q, devResult{outcome: Cancelled, message: "the session ended"}, "session_ended")
		}
	}
	for _, c := range append([]*card(nil), d.cards...) {
		if c.session == sessionID {
			d.dropCardLocked(c.id)
		}
	}
	d.showLocked()
}

// SetCapabilities records the tools this host supports. Unknown names are ignored.
func (d *Device) SetCapabilities(names []string) {
	d.mu.Lock()
	defer d.unlock()
	d.caps = map[string]bool{}
	for _, n := range names {
		if _, ok := byName[n]; ok {
			d.caps[n] = true
		}
	}
}

// SetHostState records whether the app is visible and the device unlocked. Leaving the foreground
// cancels foreground work and hides the approval card until the user returns.
func (d *Device) SetHostState(visible, unlocked bool) {
	d.mu.Lock()
	defer d.unlock()
	d.visible, d.unlocked = visible, unlocked
	if d.foreground() {
		d.showLocked()
		return
	}
	for _, q := range append([]*request{d.active}, d.queue...) {
		if q != nil && q.tool.Foreground {
			d.finishLocked(q, devResult{outcome: Cancelled, message: "mux left the foreground"}, "background")
		}
	}
	if d.shown != nil {
		d.out = append(d.out, map[string]any{"type": "phone.approval.closed", "proposal_id": d.shown.id})
		d.shown = nil
	}
}

// Observe follows the broker's proposal activity for phone tools. Core adds it as a broker
// observer; it never calls back into the broker.
func (d *Device) Observe(a tb.Activity) {
	p := a.Proposal
	if a.Phase != tb.PhaseProposal || p == nil || !strings.HasPrefix(p.Tool, "phone.") {
		return
	}
	d.mu.Lock()
	defer d.unlock()
	if p.State != tb.OpPending {
		d.dropCardLocked(p.ID)
		d.showLocked()
		return
	}
	for _, c := range d.cards {
		if c.id == p.ID {
			return
		}
	}
	d.cards = append(d.cards, &card{id: p.ID, session: p.SessionID, tool: p.Tool, args: p.Args,
		review: p.Review, expires: p.Expires})
	d.showLocked()
}

func (d *Device) dropCardLocked(id string) {
	for i, c := range d.cards {
		if c.id == id {
			d.cards = append(d.cards[:i], d.cards[i+1:]...)
			break
		}
	}
	if d.shown != nil && d.shown.id == id {
		if d.shown.timer != nil {
			d.shown.timer.Stop()
		}
		d.out = append(d.out, map[string]any{"type": "phone.approval.closed", "proposal_id": id})
		d.shown = nil
	}
}

// showLocked shows the oldest open card while the app is in the foreground.
func (d *Device) showLocked() {
	now := d.opts.Now()
	for d.shown == nil && d.foreground() && len(d.cards) > 0 {
		c := d.cards[0]
		if !now.Before(c.expires) {
			d.cards = d.cards[1:]
			continue
		}
		d.shown = c
		id := c.id
		c.timer = time.AfterFunc(c.expires.Sub(now), func() {
			d.mu.Lock()
			defer d.unlock()
			d.dropCardLocked(id)
			d.showLocked()
		})
		t := byName[c.tool]
		var args map[string]any
		if t != nil {
			args, _ = t.parse(c.args)
		}
		d.out = append(d.out, map[string]any{
			"type": "phone.approval", "proposal_id": c.id, "session_id": c.session, "tool": c.tool,
			"title": titles[c.tool], "args": args, "summary": c.review.Summary, "detail": c.review.Detail,
			"result_class": c.review.ResultClass, "expires_at": c.expires.UnixMilli(),
		})
	}
}

// DecideApproval records the user's tap on the shown card. Only the app's native approval UI
// calls it, and an approval only counts while the app is visible and unlocked.
func (d *Device) DecideApproval(proposalID string, approve bool) bool {
	d.mu.Lock()
	c, b := d.shown, d.broker
	if c == nil || c.id != proposalID || b == nil || approve && !d.foreground() {
		d.unlock()
		return false
	}
	d.dropCardLocked(c.id)
	d.unlock()

	dc := Decision{SessionID: c.session, ProposalID: c.id}
	if approve {
		if ref, err := b.Approve(c.id); err == nil {
			dc.Approved, dc.Ref = true, ref
		}
	} else {
		_ = b.Decline(c.id)
	}
	d.mu.Lock()
	d.decisions = append(d.decisions, dc)
	d.showLocked()
	d.unlock()
	return true
}
