package toolbroker

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// Options configure a broker.
type Options struct {
	Now   func() time.Time
	Audit AuditSink
	// Observer receives live activity; nil drops it.
	Observer Observer
	// ProfileGate rejects calls for an inactive or locked profile; nil allows every granted one.
	ProfileGate func(profileID string) error
	// ApprovalTTL is the default lifetime of a pending proposal and of an approval ref.
	ApprovalTTL time.Duration
	// ApprovalWait bounds how long Invoke waits for the user's decision (default 5 minutes).
	ApprovalWait time.Duration
	// AutoBlock, when set, returns why an action in an allowed group still needs the user's tap
	// (a network that forbids automation, an Incognito chat), or "" to let it run. The action then
	// gets a card, or approval_required in a background turn.
	AutoBlock func(src Source, group Group, review *Review) string
	// AutoLimit, when set, returns why an action that would run without a card is over a rate
	// limit (per destination or per day), or "" to let it run. It is checked after AutoBlock and
	// counts the action when it returns "". An interactive action over the limit gets a card; a
	// background action is refused as rate_limited.
	AutoLimit func(src Source, sessionID string, group Group, review *Review) string
}

// Broker is the shared registry, policy and approval state.
type Broker struct {
	opts      Options
	cursorKey []byte

	mu        sync.Mutex
	tools     map[Registry]map[string]*Tool
	sessions  map[string]*session
	proposals map[string]*Proposal
	refs      map[string]string // approval ref -> proposal ID
	waiters   map[string]chan decision
	globalMCP chan struct{}
}

type session struct {
	src     Source
	id      string
	grant   Grant
	epoch   uint64
	limits  Limits
	reads   *bucket
	props   *bucket
	running chan struct{}
	// intent is the host-verified write intent of the current mux assistant turn.
	intent []Scope
	// policy is the live approval settings; SetPolicy changes it without a new epoch.
	policy Policy
	// requests maps a client request ID to its proposal, for idempotent proposal creation.
	requests map[string]string
}

// New returns an empty broker.
func New(opts Options) *Broker {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Audit == nil {
		opts.Audit = NewMemoryAudit()
	}
	if opts.ApprovalTTL <= 0 {
		opts.ApprovalTTL = 10 * time.Minute
	}
	if opts.ApprovalWait <= 0 {
		opts.ApprovalWait = 5 * time.Minute
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		panic(err)
	}
	return &Broker{opts: opts, cursorKey: key,
		tools:    map[Registry]map[string]*Tool{RegistryMux: {}, RegistryPhone: {}},
		sessions: map[string]*session{}, proposals: map[string]*Proposal{}, refs: map[string]string{},
		waiters:   map[string]chan decision{},
		globalMCP: make(chan struct{}, GlobalMCPConcurrency)}
}

// Audit returns the audit sink.
func (b *Broker) Audit() AuditSink { return b.opts.Audit }

// Register adds a tool to reg. The name must start with the registry prefix ("mux." or "phone.").
func (b *Broker) Register(reg Registry, t Tool) error {
	if !strings.HasPrefix(t.Name, string(reg)+".") {
		return fmt.Errorf("tool %q must be named %s.*", t.Name, reg)
	}
	if reg == RegistryPhone && t.Group == "" {
		t.Group = GroupPhone
	}
	// Every tool names its action group, so the user's approval settings cover it.
	if !t.Group.Valid() {
		return fmt.Errorf("tool %q needs an action group, not %q", t.Name, t.Group)
	}
	if t.needsApproval(SourceMuxAI) && (t.Prepare == nil || t.Execute == nil) {
		return fmt.Errorf("tool %q needs Prepare and Execute", t.Name)
	}
	if !t.changes() && t.Run == nil {
		return fmt.Errorf("tool %q needs Run", t.Name)
	}
	if len(t.Input) == 0 {
		t.Input = json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	m, ok := b.tools[reg]
	if !ok {
		return fmt.Errorf("unknown registry %q", reg)
	}
	if _, dup := m[t.Name]; dup {
		return fmt.Errorf("tool %q already registered", t.Name)
	}
	m[t.Name] = &t
	return nil
}

// MustRegister is Register that panics, for static catalogs.
func (b *Broker) MustRegister(reg Registry, t Tool) {
	if err := b.Register(reg, t); err != nil {
		panic(err)
	}
}

// Open starts a session and returns its principal. Only the trusted host calls this.
func (b *Broker) Open(s Session) (Principal, error) {
	if s.ID == "" || registriesFor(s.Source) == nil {
		return Principal{}, errors.New("session needs a known source and an ID")
	}
	if err := checkGrant(s.Source, s.Grant); err != nil {
		return Principal{}, err
	}
	lim := s.Limits.withDefaults(s.Source)
	ss := &session{src: s.Source, id: s.ID, grant: s.Grant.clone(), policy: s.Grant.Policy.Clone(), epoch: 1, limits: lim,
		reads:   newBucket(lim.ReadsPerMinute, lim.ReadBurst),
		props:   newBucket(lim.ProposalsPerMinute, lim.ProposalsPerMinute),
		running: make(chan struct{}, lim.Concurrent), requests: map[string]string{}}
	key := randomID(16)
	b.mu.Lock()
	b.sessions[key] = ss
	b.mu.Unlock()
	b.audit(AuditEntry{Event: AuditOpened, Source: s.Source, SessionID: s.ID, Outcome: "ok"})
	return Principal{key: key, epoch: 1}, nil
}

// checkGrant rejects grants a source can never hold, such as device scopes for an MCP client.
func checkGrant(src Source, g Grant) error {
	for _, sc := range g.Scopes {
		if strings.HasPrefix(string(sc), string(RegistryPhone)+".") && !slices.Contains(registriesFor(src), RegistryPhone) {
			return fmt.Errorf("source %s cannot hold device scope %s", src, sc)
		}
	}
	for _, t := range g.Tools {
		if strings.HasPrefix(t, string(RegistryPhone)+".") && !slices.Contains(registriesFor(src), RegistryPhone) {
			return fmt.Errorf("source %s cannot hold device tool %s", src, t)
		}
	}
	return nil
}

// Update replaces a session's grant. It bumps the epoch, which invalidates the old principal,
// its cursors, and every pending proposal and unused approval.
func (b *Broker) Update(p Principal, g Grant) (Principal, error) {
	b.mu.Lock()
	ss := b.sessions[p.key]
	if ss == nil {
		b.mu.Unlock()
		return Principal{}, Errorf(ErrUnauthorized, "session is closed")
	}
	if err := checkGrant(ss.src, g); err != nil {
		b.mu.Unlock()
		return Principal{}, err
	}
	ss.grant = g.clone()
	ss.policy = g.Policy.Clone()
	ss.epoch++
	ss.intent = nil
	expired := b.expireSessionLocked(p.key, OpCancelled)
	np := Principal{key: p.key, epoch: ss.epoch}
	src, id := ss.src, ss.id
	b.mu.Unlock()
	b.notifyProposals(expired)
	b.audit(AuditEntry{Event: AuditGrantChange, Source: src, SessionID: id, Outcome: "ok"})
	return np, nil
}

// Tools lists every registered tool, for host checks such as "every tool has a group".
func (b *Broker) Tools() []Descriptor {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []Descriptor
	for _, reg := range []Registry{RegistryMux, RegistryPhone} {
		for _, t := range b.tools[reg] {
			out = append(out, Descriptor{Registry: reg, Name: t.Name, Group: t.Group, Scopes: slices.Clone(t.Scopes)})
		}
	}
	return out
}

// Current returns the principal at the session's live epoch, for a host that re-looks up a
// client's principal on each request.
func (b *Broker) Current(sessionKey string) (Principal, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	ss := b.sessions[sessionKey]
	if ss == nil {
		return Principal{}, false
	}
	return Principal{key: sessionKey, epoch: ss.epoch}, true
}

// Close ends a session (revocation, disabled server, end of an agent session). Pending proposals
// are cancelled and approval refs become unusable.
func (b *Broker) Close(p Principal) {
	b.mu.Lock()
	ss := b.sessions[p.key]
	if ss == nil {
		b.mu.Unlock()
		return
	}
	delete(b.sessions, p.key)
	expired := b.expireSessionLocked(p.key, OpCancelled)
	b.mu.Unlock()
	b.notifyProposals(expired)
	b.audit(AuditEntry{Event: AuditRevoked, Source: ss.src, SessionID: ss.id, Outcome: "ok"})
}

// SetIntent records the write intent the host verified for the current mux assistant turn. Approval tools
// whose scopes are not all in the intent cannot create proposals for mux assistant sources. An empty
// intent (a read-only prompt) makes every approval tool unavailable.
func (b *Broker) SetIntent(p Principal, scopes []Scope) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	ss := b.sessions[p.key]
	if ss == nil || ss.epoch != p.epoch {
		return Errorf(ErrUnauthorized, "session is closed or stale")
	}
	ss.intent = slices.Clone(scopes)
	return nil
}

func (b *Broker) audit(e AuditEntry) {
	if e.Time.IsZero() {
		e.Time = b.opts.Now()
	}
	b.opts.Audit.Append(e)
}

func (b *Broker) observe(a Activity) {
	if b.opts.Observer != nil {
		b.opts.Observer(a)
	}
}

// visible reports whether t is listed and callable for ss, ignoring approvals.
func visible(reg Registry, t *Tool, ss *session) bool {
	if !slices.Contains(registriesFor(ss.src), reg) {
		return false
	}
	if t.Interactive && ss.src != SourceMuxAI {
		return false
	}
	d := ss.policy.Decide(t.Group)
	if t.GroupOf == nil && d == DecisionNever {
		return false
	}
	if ss.src == SourceMCPClient && t.GroupOf != nil && len(t.OtherGroups) > 0 && d == DecisionNever {
		if !slices.ContainsFunc(t.OtherGroups, func(group Group) bool { return ss.policy.Decide(group) != DecisionNever }) {
			return false
		}
	}
	// Background turns cannot show cards: they see a change only in a group set to Allow.
	if ss.src == SourceMuxAIBackground && (t.changes() || !t.Annotations.ReadOnly) &&
		(t.GroupOf != nil || d != DecisionAllow || t.Group == GroupDelete || t.AlwaysCard) {
		return false
	}
	if len(ss.grant.Tools) > 0 && !slices.Contains(ss.grant.Tools, t.Name) {
		return false
	}
	for _, sc := range t.Scopes {
		if !ss.grant.HasScope(sc) {
			return false
		}
	}
	return true
}

// lookup returns the live session for p, or an unauthorized error.
func (b *Broker) lookupLocked(p Principal) (*session, *Error) {
	ss := b.sessions[p.key]
	if ss == nil || ss.epoch != p.epoch {
		return nil, Errorf(ErrUnauthorized, "access was revoked or changed; reconnect")
	}
	if !ss.grant.Expires.IsZero() && !b.opts.Now().Before(ss.grant.Expires) {
		return nil, Errorf(ErrUnauthorized, "access expired")
	}
	return ss, nil
}

// List returns the descriptors p may see, sorted by registry and name.
func (b *Broker) List(ctx context.Context, p Principal) ([]Descriptor, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	ss, err := b.lookupLocked(p)
	if err != nil {
		return nil, err
	}
	var out []Descriptor
	for _, reg := range []Registry{RegistryMux, RegistryPhone} {
		for _, t := range b.tools[reg] {
			if !visible(reg, t, ss) {
				continue
			}
			out = append(out, Descriptor{Registry: reg, Name: t.Name, Title: t.Title,
				Description: t.Description, InputSchema: t.Input, OutputSchema: t.Output,
				Annotations: t.Annotations, Scopes: slices.Clone(t.Scopes), Group: t.Group,
				NeedsApproval: t.listedNeedsCard(ss.policy)})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Registry != out[j].Registry {
			return out[i].Registry < out[j].Registry
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

type argHeader struct {
	ProfileID string `json:"profile_id"`
	RequestID string `json:"request_id"`
}

// Invoke runs one tool call for p. Errors are returned inside the result. approvalRef, when set,
// must be a host-minted single-use ref for exactly this principal, tool and arguments.
func (b *Broker) Invoke(ctx context.Context, p Principal, tool string, args json.RawMessage, approvalRef string) *Result {
	return b.call(ctx, p, tool, args, approvalRef, true)
}

// Propose is Invoke without waiting: an action that needs the user's approval returns at once
// with its pending Proposal, for hosts that show the card and resume later with Approve and an
// approval ref (the mux assistant's turn loop). Everything else behaves as Invoke.
func (b *Broker) Propose(ctx context.Context, p Principal, tool string, args json.RawMessage) *Result {
	return b.call(ctx, p, tool, args, "", false)
}

// waitFor returns the wait for a proposal a blocking call just created, or nil.
func waitFor(wait bool, r *Result, t *Tool, c *Call, id string) *pendingWait {
	if !wait || r == nil || r.Proposal == nil || r.Error != nil {
		return nil
	}
	return &pendingWait{t: t, c: c, id: id}
}

// pendingWait is an action waiting for the user's decision after the call released its slots.
type pendingWait struct {
	t  *Tool
	c  *Call
	id string
}

func (b *Broker) call(ctx context.Context, p Principal, tool string, args json.RawMessage, approvalRef string, wait bool) *Result {
	started := b.opts.Now()
	callID := randomID(8)
	res, ss, profile, opID, pw := b.invoke(ctx, p, tool, args, approvalRef, callID, wait)
	if pw != nil {
		// Waiting holds no concurrency slot: the call is idle until the user decides.
		res, opID = b.await(ctx, pw.t, pw.c, pw.id)
	}
	if res.Tool == "" {
		res.Tool = tool
	}
	if ss != nil {
		outcome := "ok"
		if res.Error != nil {
			outcome = string(res.Error.Class)
		}
		b.audit(AuditEntry{Event: AuditCall, Source: ss.src, SessionID: ss.id, Tool: tool,
			Outcome: outcome, ProfileID: profile, ItemCount: res.ItemCount(), Operation: opID})
		b.observe(Activity{Time: b.opts.Now(), Phase: PhaseResponse, Source: ss.src, SessionID: ss.id,
			CallID: callID, Tool: tool, Result: res.redacted(), DurationMS: b.opts.Now().Sub(started).Milliseconds()})
	}
	return res
}

func (b *Broker) invoke(ctx context.Context, p Principal, name string, args json.RawMessage, ref, callID string, wait bool) (res *Result, ssOut *session, profile, opID string, pw *pendingWait) {
	fail := func(e *Error) *Result { return &Result{Tool: name, Error: e} }
	if len(args) == 0 || string(args) == "null" {
		args = json.RawMessage(`{}`)
	}
	var hdr argHeader
	if json.Unmarshal(args, &hdr) != nil {
		return fail(Errorf(ErrInvalidArgument, "arguments must be a JSON object")), nil, "", "", nil
	}

	b.mu.Lock()
	ss, lerr := b.lookupLocked(p)
	if lerr != nil {
		b.mu.Unlock()
		return fail(lerr), nil, "", "", nil
	}
	reg := Registry(name[:max(0, strings.IndexByte(name, '.'))])
	t := b.tools[reg][name]
	if t == nil || !visible(reg, t, ss) {
		b.mu.Unlock()
		// Unknown, out-of-registry and out-of-scope tools are indistinguishable.
		return fail(Errorf(ErrNotFound, "no such tool")), ss, "", "", nil
	}
	grant := ss.grant.clone()
	epoch := ss.epoch
	b.mu.Unlock()

	b.observe(Activity{Time: b.opts.Now(), Phase: PhaseRequest, Source: ss.src, SessionID: ss.id,
		CallID: callID, Tool: name, Args: args})

	if t.Profile == ProfileRequired {
		if hdr.ProfileID == "" {
			return fail(Errorf(ErrInvalidArgument, "profile_id is required")), ss, "", "", nil
		}
		if !grant.HasProfile(hdr.ProfileID) {
			return fail(Errorf(ErrNotFound, "no such profile")), ss, "", "", nil
		}
		if b.opts.ProfileGate != nil {
			if err := b.opts.ProfileGate(hdr.ProfileID); err != nil {
				return fail(AsError(err)), ss, hdr.ProfileID, "", nil
			}
		}
		profile = hdr.ProfileID
	}

	// Concurrency: per session, then globally for MCP clients.
	select {
	case ss.running <- struct{}{}:
		defer func() { <-ss.running }()
	default:
		return fail(Errorf(ErrRateLimited, "too many concurrent calls")), ss, profile, "", nil
	}
	if ss.src == SourceMCPClient {
		select {
		case b.globalMCP <- struct{}{}:
			defer func() { <-b.globalMCP }()
		default:
			return fail(Errorf(ErrTemporarilyUnavailable, "server is busy")), ss, profile, "", nil
		}
	}

	c := &Call{Tool: name, Source: ss.src, SessionID: ss.id, Grant: grant, Profile: profile,
		Args: args, RequestID: hdr.RequestID, b: b, epoch: epoch, key: p.key, now: b.opts.Now()}

	if ref != "" {
		r, op := b.executeRef(ctx, t, c, ref)
		return r, ss, profile, op, nil
	}
	group := t.groupFor(c)
	b.mu.Lock()
	decision := ss.policy.Decide(group)
	b.mu.Unlock()
	// A background turn never deletes by itself, whatever the policy (mux-ai.md "Background AI turns").
	if ss.src == SourceMuxAIBackground && group == GroupDelete && decision == DecisionAllow {
		decision = DecisionAsk
	}
	switch {
	case decision == DecisionNever:
		return fail(Errorf(ErrDenied, "the user blocked %s actions in the approval settings", group)), ss, profile, "", nil
	case t.needsCard(group, decision):
		if ss.src == SourceMuxAIBackground {
			return fail(Errorf(ErrApprovalRequired, "this action needs the user's approval, which a background turn cannot ask for")), ss, profile, "", nil
		}
		r, op := b.propose(ctx, t, c, ss, wait)
		return r, ss, profile, op, waitFor(wait, r, t, c, op)
	case t.changes():
		r, op := b.autoApprove(ctx, t, c, ss, group, wait)
		return r, ss, profile, op, waitFor(wait, r, t, c, op)
	}
	if !ss.reads.take(c.now) {
		return fail(Errorf(ErrRateLimited, "read rate limit reached; retry later")), ss, profile, "", nil
	}
	r, err := safeRun(ctx, t.Run, c)
	if err != nil {
		return fail(AsError(err)), ss, profile, "", nil
	}
	return r, ss, profile, "", nil
}

// autoApprove runs a change in a group the user set to Allow: the same intent, grant and
// revalidation checks as an approved proposal, without a card. It is audited as allowed by setting.
func (b *Broker) autoApprove(ctx context.Context, t *Tool, c *Call, ss *session, group Group, wait bool) (*Result, string) {
	fail := func(e *Error) (*Result, string) { return &Result{Tool: t.Name, Error: e}, "" }
	if e := b.checkIntent(t, c, ss); e != nil {
		return fail(e)
	}
	rv, err := safePrepare(ctx, t, c)
	if err != nil {
		return fail(AsError(err))
	}
	if !c.Grant.ConversationsAllowed(rv.Conversations) {
		return fail(errOutsideConversations())
	}
	if b.opts.AutoBlock != nil {
		if why := b.opts.AutoBlock(ss.src, group, rv); why != "" {
			if ss.src == SourceMuxAIBackground {
				return fail(Errorf(ErrApprovalRequired, "%s", why))
			}
			c.gate = why
			return b.propose(ctx, t, c, ss, wait)
		}
	}
	if b.opts.AutoLimit != nil {
		if why := b.opts.AutoLimit(ss.src, ss.id, group, rv); why != "" {
			if ss.src == SourceMuxAIBackground {
				return fail(Errorf(ErrRateLimited, "%s", why))
			}
			return b.propose(ctx, t, c, ss, wait)
		}
	}
	if !ss.props.take(c.now) {
		return fail(Errorf(ErrRateLimited, "action rate limit reached; retry later"))
	}
	op := "auto_" + randomID(12)
	c.Approved, c.AutoApproved, c.OperationID = true, true, op
	r, err := safeExecute(ctx, t, c, rv)
	outcome := "ok"
	if err != nil {
		r = &Result{Error: AsError(err)}
		outcome = string(r.Error.Class)
	}
	r.Tool = t.Name
	b.audit(AuditEntry{Event: AuditAutoApproved, Source: ss.src, SessionID: ss.id, Tool: t.Name,
		Outcome: outcome, ProfileID: c.Profile, Operation: op})
	return r, op
}

// SetPolicy replaces a session's approval settings. It applies from the next call and keeps the
// session, its cursors and pending proposals: a decision already shown stays the user's to make.
func (b *Broker) SetPolicy(p Principal, pol Policy) error {
	if err := pol.Check(); err != nil {
		return Errorf(ErrInvalidArgument, "%s", err.Error())
	}
	b.mu.Lock()
	ss := b.sessions[p.key]
	if ss == nil {
		b.mu.Unlock()
		return Errorf(ErrUnauthorized, "session is closed")
	}
	ss.policy = pol.Clone()
	ss.grant.Policy = pol.Clone()
	src, id := ss.src, ss.id
	b.mu.Unlock()
	b.audit(AuditEntry{Event: AuditGrantChange, Source: src, SessionID: id, Outcome: "policy"})
	return nil
}

func safeRun(ctx context.Context, f func(context.Context, *Call) (*Result, error), c *Call) (r *Result, err error) {
	defer func() {
		if p := recover(); p != nil {
			r, err = nil, Errorf(ErrInternal, "internal error")
		}
	}()
	r, err = f(ctx, c)
	if err == nil && r == nil {
		r = &Result{}
	}
	if r != nil {
		r.Tool = c.Tool
	}
	return r, err
}
