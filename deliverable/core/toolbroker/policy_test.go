package toolbroker

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestDefaultPolicyAllowsReadsLocalChangesAndPhoneAndAsksForTheRest(t *testing.T) {
	var p Policy
	for _, g := range Groups {
		want := DecisionAsk
		if g == GroupRead || g == GroupLocal || g == GroupPhone {
			want = DecisionAllow
		}
		if got := p.Decide(g); got != want {
			t.Errorf("%s = %s, want %s", g, got, want)
		}
	}
	if (Policy{}).Decide("") != DecisionAsk || (Policy{"bogus": DecisionAllow}).Decide("bogus") != DecisionAsk {
		t.Fatal("an unknown group must ask")
	}
	if err := (Policy{GroupSend: "sometimes"}).Check(); err == nil {
		t.Fatal("bad decision accepted")
	}
}

func TestAllowRunsChangesWithoutACardAndAudits(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	g := fullGrant
	g.Policy = Policy{GroupSend: DecisionAllow}
	p, _ := f.b.Open(Session{Source: SourceMCPClient, ID: "c1", Grant: g})
	r := f.b.Propose(ctx, p, "mux.send_message", json.RawMessage(`{"profile_id":"p1","body":"hi"}`))
	if r.Error != nil || r.Proposal != nil || len(f.sent) != 1 {
		t.Fatalf("allowed send = %+v sent=%d", r, len(f.sent))
	}
	found := false
	for _, e := range f.audit.Entries("c1") {
		if e.Event == AuditAutoApproved && e.Tool == "mux.send_message" && e.Outcome == "ok" && strings.HasPrefix(e.Operation, "auto_") {
			found = true
		}
	}
	if !found {
		t.Fatalf("no auto_approved audit: %+v", f.audit.Entries("c1"))
	}
	ds, _ := f.b.List(ctx, p)
	for _, d := range ds {
		if d.Name == "mux.send_message" && (d.NeedsApproval || d.Group != GroupSend) {
			t.Fatalf("descriptor = %+v", d)
		}
	}
}

func TestAllowNeverWidensMuxAIIntent(t *testing.T) {
	f := newFixture(t)
	g := fullGrant
	g.Policy = Policy{GroupSend: DecisionAllow}
	p, _ := f.b.Open(Session{Source: SourceMuxAI, ID: "turn", Grant: g})
	r := f.b.Propose(context.Background(), p, "mux.send_message", json.RawMessage(`{"profile_id":"p1","body":"hi"}`))
	if r.Error == nil || r.Error.Class != ErrApprovalRequired || len(f.sent) != 0 {
		t.Fatalf("out-of-intent allowed send = %+v", r)
	}
	_ = f.b.SetIntent(p, []Scope{ScopeChatSend})
	if r := f.b.Propose(context.Background(), p, "mux.send_message", json.RawMessage(`{"profile_id":"p1","body":"hi"}`)); r.Error != nil || len(f.sent) != 1 {
		t.Fatalf("in-intent allowed send = %+v", r)
	}
}

func TestNeverHidesAndRefuses(t *testing.T) {
	f := newFixture(t)
	g := fullGrant
	g.Policy = Policy{GroupSend: DecisionNever, GroupRead: DecisionNever}
	p, _ := f.b.Open(Session{Source: SourceMCPClient, ID: "c1", Grant: g})
	ds, _ := f.b.List(context.Background(), p)
	if len(ds) != 0 {
		t.Fatalf("listed under Never: %s", names(ds))
	}
	r := f.b.Propose(context.Background(), p, "mux.list_chats", json.RawMessage(`{"profile_id":"p1"}`))
	if r.Error == nil {
		t.Fatal("blocked read ran")
	}
}

func TestAskForReadsShowsAGenericCard(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	g := fullGrant
	g.Policy = Policy{GroupRead: DecisionAsk}
	p, _ := f.b.Open(Session{Source: SourceMCPClient, ID: "c1", Grant: g, Limits: Limits{ProposalsPerMinute: 60, MaxPending: 5}})
	args := json.RawMessage(`{"profile_id":"p1"}`)
	r := f.b.Propose(ctx, p, "mux.list_chats", args)
	if r.Proposal == nil || r.Proposal.Group != GroupRead || len(r.Records) != 0 {
		t.Fatalf("read under Ask = %+v", r)
	}
	ref, _ := f.b.Approve(r.Proposal.ID)
	if out := f.b.ExecuteApproved(ctx, ref); out.Error != nil || len(out.Records) != 1 {
		t.Fatalf("approved read = %+v", out)
	}
}

func TestPolicyChangeKeepsTheSessionAndPendingCards(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	p, _ := f.b.Open(Session{Source: SourceMCPClient, ID: "c1", Grant: fullGrant})
	r := f.b.Propose(ctx, p, "mux.send_message", json.RawMessage(`{"profile_id":"p1","body":"a"}`))
	if r.Proposal == nil {
		t.Fatal("no card under the default Ask")
	}
	if err := f.b.SetPolicy(p, Policy{GroupSend: DecisionAllow}); err != nil {
		t.Fatal(err)
	}
	if op, _ := f.b.Proposal(r.Proposal.ID); op.State != OpPending {
		t.Fatalf("pending card = %s", op.State)
	}
	if x := f.b.Propose(ctx, p, "mux.send_message", json.RawMessage(`{"profile_id":"p1","body":"b"}`)); x.Error != nil || x.Proposal != nil || len(f.sent) != 1 {
		t.Fatalf("next call = %+v", x)
	}
	if err := f.b.SetPolicy(p, Policy{"nope": DecisionAllow}); err == nil {
		t.Fatal("unknown group accepted")
	}
}

func TestBackgroundTurnsSeeOnlyAllowedChanges(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	bg, _ := f.b.Open(Session{Source: SourceMuxAIBackground, ID: "rule", Grant: fullGrant})
	ds, _ := f.b.List(ctx, bg)
	if strings.Contains(names(ds), "send_message") {
		t.Fatal("background saw a change under Ask")
	}
	g := fullGrant
	g.Policy = Policy{GroupSend: DecisionAllow}
	bg2, _ := f.b.Open(Session{Source: SourceMuxAIBackground, ID: "rule2", Grant: g})
	ds, _ = f.b.List(ctx, bg2)
	if !strings.Contains(names(ds), "send_message") {
		t.Fatalf("background missing an allowed change: %s", names(ds))
	}
	if r := f.b.Propose(ctx, bg2, "mux.send_message", json.RawMessage(`{"profile_id":"p1","body":"hi"}`)); r.Error != nil || len(f.sent) != 1 {
		t.Fatalf("background allowed send = %+v", r)
	}
	// Phone tools stay out of background turns whatever the policy.
	g.Policy[GroupPhone] = DecisionAllow
	g.Scopes = append(g.Scopes, "phone.battery")
	bg3, _ := f.b.Open(Session{Source: SourceMuxAIBackground, ID: "rule3", Grant: g})
	if r := f.b.Propose(ctx, bg3, "phone.battery.get", nil); r.Error == nil {
		t.Fatal("background reached a phone tool")
	}
}

func TestPhoneSessionReadsNeedNoCardUnderAsk(t *testing.T) {
	f := newFixture(t)
	p, _ := f.b.Open(Session{Source: SourceMuxAI, ID: "t", Grant: Grant{Scopes: []Scope{"phone.battery"}}})
	if r := f.b.Propose(context.Background(), p, "phone.battery.get", nil); r.Error != nil || r.Proposal != nil {
		t.Fatalf("battery under Ask = %+v", r)
	}
}

func TestEveryMuxToolMustNameItsGroup(t *testing.T) {
	b := New(Options{})
	err := b.Register(RegistryMux, Tool{Name: "mux.x", Description: "x",
		Run: func(context.Context, *Call) (*Result, error) { return &Result{}, nil }})
	if err == nil {
		t.Fatal("a mux tool without a group registered")
	}
	if err := b.Register(RegistryPhone, Tool{Name: "phone.x", Description: "x",
		Run: func(context.Context, *Call) (*Result, error) { return &Result{}, nil }}); err != nil {
		t.Fatalf("phone tools default to the phone group: %v", err)
	}
	for _, d := range b.Tools() {
		if d.Name == "phone.x" && d.Group != GroupPhone {
			t.Fatalf("phone group = %q", d.Group)
		}
	}
}

func TestAutoBlockSendsAnAllowedActionToACard(t *testing.T) {
	f := newFixture(t)
	f.b.opts.AutoBlock = func(_ Source, g Group, rv *Review) string {
		if g == GroupSend {
			return "Discord needs your tap for every send"
		}
		return ""
	}
	g := fullGrant
	g.Policy = Policy{GroupSend: DecisionAllow}
	p, _ := f.b.Open(Session{Source: SourceMCPClient, ID: "c1", Grant: g})
	r := f.b.Propose(context.Background(), p, "mux.send_message", json.RawMessage(`{"profile_id":"p1","body":"hi"}`))
	if r.Proposal == nil || len(f.sent) != 0 {
		t.Fatalf("blocked allow = %+v", r)
	}
	bg, _ := f.b.Open(Session{Source: SourceMuxAIBackground, ID: "rule", Grant: g})
	if x := f.b.Propose(context.Background(), bg, "mux.send_message", json.RawMessage(`{"profile_id":"p1","body":"hi"}`)); x.Error == nil ||
		x.Error.Class != ErrApprovalRequired || !strings.Contains(x.Error.Message, "Discord") || len(f.sent) != 0 {
		t.Fatalf("background blocked allow = %+v", x)
	}
}

// waitCard returns a session's pending proposal once a blocking Invoke created it.
func waitCard(t *testing.T, b *Broker, key string) *Proposal {
	t.Helper()
	for i := 0; i < 500; i++ {
		for _, p := range b.Proposals(key) {
			if p.State == OpPending {
				return p
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("no card")
	return nil
}

func TestDirectActionsUnderEachDecision(t *testing.T) {
	ctx := context.Background()
	args := json.RawMessage(`{"profile_id":"p1","body":"hi"}`)

	// Allow: runs at once with the real outcome.
	f := newFixture(t)
	g := fullGrant
	g.Policy = Policy{GroupSend: DecisionAllow}
	p, _ := f.b.Open(Session{Source: SourceMCPClient, ID: "allow", Grant: g})
	if r := f.b.Invoke(ctx, p, "mux.send_message", args, ""); r.Error != nil || r.Proposal != nil || len(f.sent) != 1 {
		t.Fatalf("allow = %+v", r)
	}

	// Ask: blocks until approved, then sends and returns the outcome without a proposal.
	f = newFixture(t)
	p, _ = f.b.Open(Session{Source: SourceMCPClient, ID: "ask", Grant: fullGrant})
	done := make(chan *Result, 1)
	go func() { done <- f.b.Invoke(ctx, p, "mux.send_message", args, "") }()
	card := waitCard(t, f.b, p.SessionKey())
	select {
	case <-done:
		t.Fatal("returned before the decision")
	case <-time.After(50 * time.Millisecond):
	}
	if ref, err := f.b.Approve(card.ID); err != nil || ref != "" {
		t.Fatalf("approve with a waiter = %q %v", ref, err)
	}
	if r := <-done; r.Error != nil || r.Proposal != nil || len(f.sent) != 1 {
		t.Fatalf("approved = %+v sent=%d", r, len(f.sent))
	}

	// Decline: returns denied and does nothing.
	f = newFixture(t)
	p, _ = f.b.Open(Session{Source: SourceMCPClient, ID: "decline", Grant: fullGrant})
	go func() { done <- f.b.Invoke(ctx, p, "mux.send_message", args, "") }()
	card = waitCard(t, f.b, p.SessionKey())
	_ = f.b.Decline(card.ID)
	if r := <-done; r.Error == nil || r.Error.Class != ErrDenied || len(f.sent) != 0 {
		t.Fatalf("declined = %+v", r)
	}

	// Ban-risk destination: Allow still waits for a card.
	f = newFixture(t)
	f.b.opts.AutoBlock = func(Source, Group, *Review) string { return "Discord needs your tap" }
	p, _ = f.b.Open(Session{Source: SourceMCPClient, ID: "banrisk", Grant: g})
	go func() { done <- f.b.Invoke(ctx, p, "mux.send_message", args, "") }()
	card = waitCard(t, f.b, p.SessionKey())
	if len(f.sent) != 0 {
		t.Fatal("sent without the tap")
	}
	_, _ = f.b.Approve(card.ID)
	if r := <-done; r.Error != nil || len(f.sent) != 1 {
		t.Fatalf("ban-risk after tap = %+v", r)
	}
}

func TestProposeReturnsAtOnceForCardHosts(t *testing.T) {
	f := newFixture(t)
	p, _ := f.b.Open(Session{Source: SourceMuxAI, ID: "turn", Grant: fullGrant})
	_ = f.b.SetIntent(p, []Scope{ScopeChatSend})
	r := f.b.Propose(context.Background(), p, "mux.send_message", json.RawMessage(`{"profile_id":"p1","body":"hi"}`))
	if r.Proposal == nil || !strings.Contains(string(r.Data), "waiting_for_user") || strings.Contains(string(r.Data), "Nothing was sent") {
		t.Fatalf("propose = %+v %s", r, r.Data)
	}
	ref, err := f.b.Approve(r.Proposal.ID)
	if err != nil || ref == "" {
		t.Fatalf("approve without a waiter = %q %v", ref, err)
	}
	if x := f.b.Invoke(context.Background(), p, "mux.send_message", json.RawMessage(`{"profile_id":"p1","body":"hi"}`), ref); x.Error != nil || len(f.sent) != 1 {
		t.Fatalf("resume = %+v", x)
	}
}

func TestAllowedDeviceCallsAreMarkedAutoApproved(t *testing.T) {
	f := newFixture(t)
	var seen *Call
	f.b.MustRegister(RegistryPhone, Tool{Name: "phone.tts.speak", Description: "speak", Profile: ProfileNone, Interactive: true,
		Scopes: []Scope{"phone.tts"}, Approval: ApprovalAlways,
		Prepare: func(ctx context.Context, c *Call) (*Review, error) { return &Review{Summary: "Read aloud"}, nil },
		Execute: func(ctx context.Context, c *Call, r *Review) (*Result, error) { seen = c; return &Result{}, nil }})
	p, _ := f.b.Open(Session{Source: SourceMuxAI, ID: "t", Grant: Grant{Scopes: []Scope{"phone.tts"}}})
	_ = f.b.SetIntent(p, []Scope{"phone.tts"})
	r := f.b.Invoke(context.Background(), p, "phone.tts.speak", nil, "")
	if r.Error != nil || r.Proposal != nil || seen == nil || !seen.AutoApproved || !seen.Approved {
		t.Fatalf("read aloud under the default = %+v call=%+v", r, seen)
	}
}

func TestBackgroundNeverDeletesByItself(t *testing.T) {
	f := newFixture(t)
	f.b.MustRegister(RegistryMux, Tool{Name: "mux.delete_thing", Description: "delete", Group: GroupDelete,
		Scopes: []Scope{ScopeChats}, Approval: ApprovalAlways,
		Prepare: func(context.Context, *Call) (*Review, error) { return &Review{Summary: "Delete"}, nil },
		Execute: func(context.Context, *Call, *Review) (*Result, error) { t.Fatal("deleted unattended"); return nil, nil }})
	g := fullGrant
	g.Policy = Policy{GroupDelete: DecisionAllow}
	bg, _ := f.b.Open(Session{Source: SourceMuxAIBackground, ID: "rule", Grant: g})
	ds, _ := f.b.List(context.Background(), bg)
	if strings.Contains(names(ds), "delete_thing") {
		t.Fatal("background offered a delete")
	}
	if r := f.b.Invoke(context.Background(), bg, "mux.delete_thing", json.RawMessage(`{"profile_id":"p1"}`), ""); r.Error == nil {
		t.Fatal("background deleted")
	}
}

func TestAutoLimitCardsInteractiveAndRefusesBackground(t *testing.T) {
	f := newFixture(t)
	var seen []Source
	f.b.opts.AutoLimit = func(src Source, _ string, g Group, _ *Review) string {
		seen = append(seen, src)
		if len(seen) > 1 {
			return "3 sends to this chat in the last hour"
		}
		return ""
	}
	g := fullGrant
	g.Policy = Policy{GroupSend: DecisionAllow}
	bg, _ := f.b.Open(Session{Source: SourceMuxAIBackground, ID: "rule", Grant: g})
	args := json.RawMessage(`{"profile_id":"p1","body":"hi"}`)
	if r := f.b.Invoke(context.Background(), bg, "mux.send_message", args, ""); r.Error != nil || len(f.sent) != 1 {
		t.Fatalf("first background send = %+v", r)
	}
	if r := f.b.Invoke(context.Background(), bg, "mux.send_message", args, ""); r.Error == nil || r.Error.Class != ErrRateLimited || len(f.sent) != 1 {
		t.Fatalf("over-limit background send = %+v", r)
	}
	ai, _ := f.b.Open(Session{Source: SourceMCPClient, ID: "c1", Grant: g})
	if r := f.b.Propose(context.Background(), ai, "mux.send_message", args); r.Proposal == nil || len(f.sent) != 1 {
		t.Fatalf("over-limit interactive send did not ask: %+v", r)
	}
	if seen[0] != SourceMuxAIBackground {
		t.Fatalf("hook source = %v", seen)
	}
}

func TestAlwaysCardIgnoresAllow(t *testing.T) {
	f := newFixture(t)
	ran := 0
	f.b.MustRegister(RegistryMux, Tool{Name: "mux.report", Description: "report", Group: GroupSend, AlwaysCard: true,
		Scopes: []Scope{ScopeChats}, Approval: ApprovalAlways,
		Input:   json.RawMessage(`{"type":"object","properties":{"profile_id":{"type":"string"}}}`),
		Prepare: func(context.Context, *Call) (*Review, error) { return &Review{Summary: "Send a report"}, nil },
		Execute: func(context.Context, *Call, *Review) (*Result, error) { ran++; return &Result{}, nil }})
	g := fullGrant
	g.Policy = Policy{GroupSend: DecisionAllow}
	p, _ := f.b.Open(Session{Source: SourceMCPClient, ID: "c1", Grant: g})
	ds, _ := f.b.List(context.Background(), p)
	for _, d := range ds {
		if d.Name == "mux.report" && !d.NeedsApproval {
			t.Fatal("listed without approval under Allow")
		}
	}
	r := f.b.Propose(context.Background(), p, "mux.report", json.RawMessage(`{"profile_id":"p1"}`))
	if r.Proposal == nil || ran != 0 {
		t.Fatalf("Allow skipped the card: %+v ran=%d", r, ran)
	}
	if !r.Proposal.AlwaysCard || r.Proposal.Group != "" {
		t.Fatalf("the card must offer no Always allow: %+v", r.Proposal)
	}
	// A background turn, which cannot show cards, never sees it, even under Allow.
	bg, _ := f.b.Open(Session{Source: SourceMuxAIBackground, ID: "bg", Grant: g0(g)})
	bds, _ := f.b.List(context.Background(), bg)
	for _, d := range bds {
		if d.Name == "mux.report" {
			t.Fatal("listed to a background turn")
		}
	}
	g.Policy = Policy{GroupSend: DecisionNever}
	p2, _ := f.b.Open(Session{Source: SourceMCPClient, ID: "c2", Grant: g})
	if r := f.b.Propose(context.Background(), p2, "mux.report", json.RawMessage(`{"profile_id":"p1"}`)); r.Error == nil {
		t.Fatal("Never did not block it")
	}
}

// g0 is the grant with Send set to Allow, for a background session.
func g0(g Grant) Grant {
	g.Policy = Policy{GroupSend: DecisionAllow}
	return g
}

// A tool whose group depends on the call is listed as needing no card when every group it can
// fall in is allowed, so an Allow-all assistant reacts without a card; a delete still asks when
// Delete does.
func TestGroupOfToolHonoursAllowAll(t *testing.T) {
	f := newFixture(t)
	ran := 0
	f.b.MustRegister(RegistryMux, Tool{Name: "mux.msg_action", Description: "react or delete", Group: GroupOrganize,
		OtherGroups: []Group{GroupDelete}, Scopes: []Scope{ScopeChats}, Approval: ApprovalAlways,
		GroupOf: func(c *Call) Group {
			if strings.Contains(string(c.Args), "delete") {
				return GroupDelete
			}
			return GroupOrganize
		},
		Prepare: func(context.Context, *Call) (*Review, error) { return &Review{Summary: "act"}, nil },
		Execute: func(context.Context, *Call, *Review) (*Result, error) { ran++; return &Result{}, nil }})
	listed := func(pol Policy) bool {
		g := fullGrant
		g.Policy = pol
		p, _ := f.b.Open(Session{Source: SourceMuxAI, ID: "t-" + string(pol.Decide(GroupDelete)), Grant: g})
		ds, _ := f.b.List(context.Background(), p)
		for _, d := range ds {
			if d.Name == "mux.msg_action" {
				return d.NeedsApproval
			}
		}
		t.Fatal("tool not listed")
		return false
	}
	if listed(Policy{GroupOrganize: DecisionAllow, GroupDelete: DecisionAllow}) {
		t.Fatal("listed as needing a card under Allow for every group it can fall in")
	}
	if !listed(Policy{GroupOrganize: DecisionAllow, GroupDelete: DecisionAsk}) {
		t.Fatal("not listed as needing a card while Delete asks")
	}
	g := fullGrant
	g.Policy = Policy{GroupOrganize: DecisionAllow, GroupDelete: DecisionAsk}
	p, _ := f.b.Open(Session{Source: SourceMCPClient, ID: "c", Grant: g})
	if r := f.b.Propose(context.Background(), p, "mux.msg_action", json.RawMessage(`{"profile_id":"p1","action":"react"}`)); r.Proposal != nil || ran != 1 {
		t.Fatalf("allowed reaction = %+v ran=%d", r, ran)
	}
	if r := f.b.Propose(context.Background(), p, "mux.msg_action", json.RawMessage(`{"profile_id":"p1","action":"delete"}`)); r.Proposal == nil || ran != 1 {
		t.Fatalf("delete under Ask = %+v ran=%d", r, ran)
	}
}
