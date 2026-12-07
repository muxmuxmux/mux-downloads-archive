package toolbroker

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"
)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

type fixture struct {
	b      *Broker
	clk    *clock
	audit  *MemoryAudit
	acts   []Activity
	sent   []string
	target string // what Prepare resolves the route to; changing it makes a review stale
}

func newFixture(t *testing.T) *fixture {
	f := &fixture{clk: &clock{t: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)}, audit: NewMemoryAudit(), target: "alice"}
	f.b = New(Options{Now: f.clk.now, Audit: f.audit, Observer: func(a Activity) { f.acts = append(f.acts, a) }})
	f.b.MustRegister(RegistryMux, Tool{Name: "mux.list_chats", Description: "list", Scopes: []Scope{ScopeChats}, Group: GroupRead,
		Annotations: Annotations{ReadOnly: true},
		Run: func(ctx context.Context, c *Call) (*Result, error) {
			var in struct {
				ProfileID string `json:"profile_id"`
				Page
			}
			if err := c.Decode(&in); err != nil {
				return nil, err
			}
			start := 0
			if in.Cursor != "" {
				if err := c.OpenCursor(in.Cursor, &start); err != nil {
					return nil, err
				}
			}
			r := &Result{Records: []Record{{Trust: TrustUntrusted, Kind: "message", Body: "hi", ItemID: "i1"}}}
			r.NextCursor, _ = c.SealCursor(start + 1)
			_ = r.SetData(map[string]int{"start": start})
			return r, nil
		}})
	f.b.MustRegister(RegistryMux, Tool{Name: "mux.list_profiles", Description: "profiles", Profile: ProfileNone, Group: GroupRead,
		Annotations: Annotations{ReadOnly: true},
		Run:         func(ctx context.Context, c *Call) (*Result, error) { return &Result{}, nil }})
	f.b.MustRegister(RegistryMux, Tool{Name: "mux.send_message", Description: "send", Group: GroupSend,
		Scopes: []Scope{ScopeChats, ScopeChatSend}, Approval: ApprovalAlways,
		Prepare: func(ctx context.Context, c *Call) (*Review, error) {
			var in struct {
				ProfileID string `json:"profile_id"`
				RequestID string `json:"request_id"`
				Body      string `json:"body"`
			}
			if err := c.Decode(&in); err != nil {
				return nil, err
			}
			d, _ := json.Marshal(map[string]string{"to": f.target, "body": in.Body})
			return &Review{Summary: "Send to " + f.target, Detail: d}, nil
		},
		Execute: func(ctx context.Context, c *Call, r *Review) (*Result, error) {
			if !c.Approved {
				panic("executed without approval")
			}
			f.sent = append(f.sent, string(r.Detail))
			return &Result{}, nil
		}})
	f.b.MustRegister(RegistryPhone, Tool{Name: "phone.battery.get", Description: "battery", Profile: ProfileNone,
		Scopes: []Scope{"phone.battery"}, Interactive: true, Annotations: Annotations{ReadOnly: true},
		Run: func(ctx context.Context, c *Call) (*Result, error) { return &Result{}, nil }})
	return f
}

var fullGrant = Grant{Profiles: []string{"p1"}, AllAccounts: true, Scopes: []Scope{ScopeChats, ScopeChatSend}}

func names(ds []Descriptor) string {
	var s []string
	for _, d := range ds {
		s = append(s, d.Name)
	}
	return strings.Join(s, ",")
}

func TestMCPClientNeverReachesPhoneTools(t *testing.T) {
	f := newFixture(t)
	if _, err := f.b.Open(Session{Source: SourceMCPClient, ID: "c1", Grant: Grant{Scopes: []Scope{"phone.battery"}}}); err == nil {
		t.Fatal("MCP client was granted a device scope")
	}
	if _, err := f.b.Open(Session{Source: SourceMCPClient, ID: "c1", Grant: Grant{Tools: []string{"phone.battery.get"}}}); err == nil {
		t.Fatal("MCP client was granted a device tool")
	}
	p, err := f.b.Open(Session{Source: SourceMCPClient, ID: "c1", Grant: fullGrant})
	if err != nil {
		t.Fatal(err)
	}
	ds, _ := f.b.List(context.Background(), p)
	if strings.Contains(names(ds), "phone.") {
		t.Fatalf("phone tool listed: %s", names(ds))
	}
	r := f.b.Propose(context.Background(), p, "phone.battery.get", nil)
	if r.Error == nil || r.Error.Class != ErrNotFound {
		t.Fatalf("phone invoke = %+v", r.Error)
	}
	if _, err := f.b.Update(p, Grant{Scopes: []Scope{"phone.battery"}}); err == nil {
		t.Fatal("update granted a device scope")
	}

	ai, _ := f.b.Open(Session{Source: SourceMuxAI, ID: "s1", Grant: Grant{Scopes: []Scope{"phone.battery"}}})
	if r := f.b.Propose(context.Background(), ai, "phone.battery.get", nil); r.Error != nil {
		t.Fatalf("mux assistant phone call failed: %v", r.Error)
	}
	bg, _ := f.b.Open(Session{Source: SourceMuxAIBackground, ID: "r1", Grant: Grant{Scopes: []Scope{"phone.battery"}}})
	if r := f.b.Propose(context.Background(), bg, "phone.battery.get", nil); r.Error == nil {
		t.Fatal("background turn reached a device tool")
	}
}

func TestListFiltersByScopeAndSource(t *testing.T) {
	f := newFixture(t)
	p, _ := f.b.Open(Session{Source: SourceMCPClient, ID: "c1", Grant: Grant{Profiles: []string{"p1"}, Scopes: []Scope{ScopeChats}}})
	ds, _ := f.b.List(context.Background(), p)
	if got := names(ds); got != "mux.list_chats,mux.list_profiles" {
		t.Fatalf("list = %s", got)
	}
	bg, _ := f.b.Open(Session{Source: SourceMuxAIBackground, ID: "r1", Grant: fullGrant})
	ds, _ = f.b.List(context.Background(), bg)
	if strings.Contains(names(ds), "review_") {
		t.Fatalf("background sees writes: %s", names(ds))
	}
	r := f.b.Propose(context.Background(), p, "mux.send_message", json.RawMessage(`{"profile_id":"p1"}`))
	if r.Error == nil || r.Error.Class != ErrNotFound {
		t.Fatalf("ungranted tool = %+v", r.Error)
	}
}

func TestProfileEnforcement(t *testing.T) {
	f := newFixture(t)
	p, _ := f.b.Open(Session{Source: SourceMCPClient, ID: "c1", Grant: fullGrant})
	ctx := context.Background()
	if r := f.b.Propose(ctx, p, "mux.list_chats", nil); r.Error == nil || r.Error.Class != ErrInvalidArgument {
		t.Fatalf("missing profile = %+v", r.Error)
	}
	if r := f.b.Propose(ctx, p, "mux.list_chats", json.RawMessage(`{"profile_id":"p2"}`)); r.Error == nil || r.Error.Class != ErrNotFound {
		t.Fatalf("other profile = %+v", r.Error)
	}
	if r := f.b.Propose(ctx, p, "mux.list_chats", json.RawMessage(`{"profile_id":"p1","bogus":1}`)); r.Error == nil || r.Error.Class != ErrInvalidArgument {
		t.Fatalf("unknown arg = %+v", r.Error)
	}
	if r := f.b.Propose(ctx, p, "mux.list_chats", json.RawMessage(`{"profile_id":"p1"}`)); r.Error != nil {
		t.Fatal(r.Error)
	}
}

func TestEpochAndRevocation(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	p, _ := f.b.Open(Session{Source: SourceMCPClient, ID: "c1", Grant: fullGrant})
	r := f.b.Propose(ctx, p, "mux.list_chats", json.RawMessage(`{"profile_id":"p1"}`))
	cursor := r.NextCursor
	p2, err := f.b.Update(p, fullGrant)
	if err != nil {
		t.Fatal(err)
	}
	if r := f.b.Propose(ctx, p, "mux.list_chats", json.RawMessage(`{"profile_id":"p1"}`)); r.Error == nil || r.Error.Class != ErrUnauthorized {
		t.Fatalf("stale principal = %+v", r.Error)
	}
	if r := f.b.Propose(ctx, p2, "mux.list_chats", json.RawMessage(`{"profile_id":"p1","cursor":"`+cursor+`"}`)); r.Error == nil || r.Error.Class != ErrInvalidArgument {
		t.Fatalf("old-epoch cursor accepted: %+v", r.Error)
	}
	f.b.Close(p2)
	if _, err := f.b.List(ctx, p2); err == nil {
		t.Fatal("closed session listed")
	}

	exp, _ := f.b.Open(Session{Source: SourceMCPClient, ID: "c2", Grant: Grant{Profiles: []string{"p1"}, Scopes: []Scope{ScopeChats}, Expires: f.clk.now().Add(time.Hour)}})
	f.clk.add(time.Hour)
	if r := f.b.Propose(ctx, exp, "mux.list_chats", json.RawMessage(`{"profile_id":"p1"}`)); r.Error == nil || r.Error.Class != ErrUnauthorized {
		t.Fatalf("expired grant = %+v", r.Error)
	}
}

func TestCursorBinding(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	grant := Grant{Profiles: []string{"p1", "p2"}, AllAccounts: true, Scopes: []Scope{ScopeChats}}
	p, _ := f.b.Open(Session{Source: SourceMCPClient, ID: "c1", Grant: grant})
	other, _ := f.b.Open(Session{Source: SourceMCPClient, ID: "c2", Grant: grant})
	r := f.b.Propose(ctx, p, "mux.list_chats", json.RawMessage(`{"profile_id":"p1"}`))
	next := f.b.Propose(ctx, p, "mux.list_chats", json.RawMessage(`{"profile_id":"p1","cursor":"`+r.NextCursor+`"}`))
	if next.Error != nil || string(next.Data) != `{"start":1}` {
		t.Fatalf("continue = %s %+v", next.Data, next.Error)
	}
	for _, tc := range []struct {
		p    Principal
		args string
	}{
		{other, `{"profile_id":"p1","cursor":"` + r.NextCursor + `"}`},
		{p, `{"profile_id":"p2","cursor":"` + r.NextCursor + `"}`},
		{p, `{"profile_id":"p1","cursor":"` + r.NextCursor + `x"}`},
	} {
		if got := f.b.Propose(ctx, tc.p, "mux.list_chats", json.RawMessage(tc.args)); got.Error == nil {
			t.Fatalf("cursor reused across binding: %s", tc.args)
		}
	}
	f.clk.add(cursorTTL + time.Second)
	if got := f.b.Propose(ctx, p, "mux.list_chats", json.RawMessage(`{"profile_id":"p1","cursor":"`+r.NextCursor+`"}`)); got.Error == nil {
		t.Fatal("expired cursor accepted")
	}
}

func TestReviewedWriteFlow(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	p, _ := f.b.Open(Session{Source: SourceMCPClient, ID: "c1", Grant: fullGrant})
	args := json.RawMessage(`{"profile_id":"p1","body":"hello","request_id":"r1"}`)
	r := f.b.Propose(ctx, p, "mux.send_message", args)
	if r.Error != nil || r.Proposal == nil || r.Proposal.State != OpPending {
		t.Fatalf("proposal = %+v", r)
	}
	if len(f.sent) != 0 {
		t.Fatal("proposal sent something")
	}
	// Idempotent retry returns the same operation; a changed payload under the same ID fails.
	again := f.b.Propose(ctx, p, "mux.send_message", args)
	if again.Proposal == nil || again.Proposal.ID != r.Proposal.ID {
		t.Fatalf("retry created a new proposal: %+v", again)
	}
	if ch := f.b.Propose(ctx, p, "mux.send_message", json.RawMessage(`{"profile_id":"p1","body":"other","request_id":"r1"}`)); ch.Error == nil {
		t.Fatal("changed payload accepted under the same request ID")
	}
	// A client cannot use a made-up ref.
	if x := f.b.Invoke(ctx, p, "mux.send_message", args, "ar_forged"); x.Error == nil || len(f.sent) != 0 {
		t.Fatal("forged approval executed")
	}
	ref, err := f.b.Approve(r.Proposal.ID)
	if err != nil {
		t.Fatal(err)
	}
	out := f.b.ExecuteApproved(ctx, ref)
	if out.Error != nil || len(f.sent) != 1 {
		t.Fatalf("execute = %+v sent=%v", out.Error, f.sent)
	}
	if again := f.b.ExecuteApproved(ctx, ref); again.Error == nil || len(f.sent) != 1 {
		t.Fatal("approval ref reused")
	}
	op, err := f.b.Operation(p, r.Proposal.ID)
	if err != nil || op.State != OpExecuted {
		t.Fatalf("operation = %+v %v", op, err)
	}
	other, _ := f.b.Open(Session{Source: SourceMCPClient, ID: "c2", Grant: fullGrant})
	if _, err := f.b.Operation(other, r.Proposal.ID); err == nil {
		t.Fatal("another client read the operation")
	}
	for _, e := range f.audit.Entries("") {
		b, _ := json.Marshal(e)
		if strings.Contains(string(b), "hello") || strings.Contains(string(b), "alice") {
			t.Fatalf("audit leaked content: %s", b)
		}
	}
}

func TestReviewInvalidation(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	p, _ := f.b.Open(Session{Source: SourceMCPClient, ID: "c1", Grant: fullGrant})
	propose := func(body string) string {
		r := f.b.Propose(ctx, p, "mux.send_message", json.RawMessage(`{"profile_id":"p1","body":"`+body+`"}`))
		if r.Proposal == nil {
			t.Fatalf("no proposal: %+v", r.Error)
		}
		return r.Proposal.ID
	}
	// Stale: the resolved route changes between review and execution.
	id := propose("a")
	ref, _ := f.b.Approve(id)
	f.target = "mallory"
	if r := f.b.ExecuteApproved(ctx, ref); r.Error == nil || r.Error.Class != ErrStaleReview || len(f.sent) != 0 {
		t.Fatalf("stale review executed: %+v", r.Error)
	}
	f.target = "alice"
	// Decline.
	id = propose("b")
	if err := f.b.Decline(id); err != nil {
		t.Fatal(err)
	}
	if _, err := f.b.Approve(id); err == nil {
		t.Fatal("approved a declined proposal")
	}
	// Expiry.
	id = propose("c")
	f.clk.add(11 * time.Minute)
	if _, err := f.b.Approve(id); err == nil {
		t.Fatal("approved an expired proposal")
	}
	// Grant change cancels pending and approved proposals.
	f.clk.add(time.Minute) // refill the proposal bucket
	id = propose("d")
	ref, _ = f.b.Approve(id)
	p2, _ := f.b.Update(p, fullGrant)
	if r := f.b.ExecuteApproved(ctx, ref); r.Error == nil || len(f.sent) != 0 {
		t.Fatal("approval survived a grant change")
	}
	if op, _ := f.b.Operation(p2, id); op.State != OpCancelled {
		t.Fatalf("state = %s", op.State)
	}
}

func TestProposalLimits(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	p, _ := f.b.Open(Session{Source: SourceMCPClient, ID: "c1", Grant: fullGrant})
	for i, want := range []bool{true, true, false} {
		r := f.b.Propose(ctx, p, "mux.send_message", json.RawMessage(`{"profile_id":"p1","body":"x"}`))
		if (r.Proposal != nil) != want {
			t.Fatalf("proposal %d = %+v", i, r.Error)
		}
	}
}

func TestReadRateLimit(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	p, _ := f.b.Open(Session{Source: SourceMCPClient, ID: "c1", Grant: fullGrant})
	limited := 0
	for range 12 {
		if r := f.b.Propose(ctx, p, "mux.list_profiles", nil); r.Error != nil && r.Error.Class == ErrRateLimited {
			limited++
		}
	}
	if limited != 2 {
		t.Fatalf("limited = %d, want 2 (burst 10)", limited)
	}
	f.clk.add(2 * time.Second)
	if r := f.b.Propose(ctx, p, "mux.list_profiles", nil); r.Error != nil {
		t.Fatal("bucket did not refill")
	}
}

func TestMuxAIWritesNeedIntentAndApproval(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	p, _ := f.b.Open(Session{Source: SourceMuxAI, ID: "turn1", Grant: fullGrant})
	args := json.RawMessage(`{"profile_id":"p1","body":"hi"}`)
	r := f.b.Propose(ctx, p, "mux.send_message", args)
	if r.Error == nil || r.Error.Class != ErrApprovalRequired || r.Proposal != nil {
		t.Fatalf("read-only turn produced a proposal: %+v", r)
	}
	if err := f.b.SetIntent(p, []Scope{ScopeChatSend}); err != nil {
		t.Fatal(err)
	}
	r = f.b.Propose(ctx, p, "mux.send_message", args)
	if r.Proposal == nil {
		t.Fatalf("no proposal: %+v", r.Error)
	}
	ref, _ := f.b.Approve(r.Proposal.ID)
	if x := f.b.Invoke(ctx, p, "mux.send_message", json.RawMessage(`{"profile_id":"p1","body":"changed"}`), ref); x.Error == nil {
		t.Fatal("approval bound to other args executed")
	}
	// The failed attempt consumed the ref.
	if x := f.b.Invoke(ctx, p, "mux.send_message", args, ref); x.Error == nil || len(f.sent) != 0 {
		t.Fatal("ref was reusable after a mismatched attempt")
	}
	r = f.b.Propose(ctx, p, "mux.send_message", args)
	ref, _ = f.b.Approve(r.Proposal.ID)
	if x := f.b.Invoke(ctx, p, "mux.send_message", args, ref); x.Error != nil || len(f.sent) != 1 {
		t.Fatalf("approved call failed: %+v", x.Error)
	}
}

func TestActivityCarriesArgsButAuditDoesNot(t *testing.T) {
	f := newFixture(t)
	p, _ := f.b.Open(Session{Source: SourceMCPClient, ID: "c1", Grant: fullGrant})
	f.b.Propose(context.Background(), p, "mux.list_chats", json.RawMessage(`{"profile_id":"p1","limit":3}`))
	var req, resp bool
	for _, a := range f.acts {
		req = req || (a.Phase == PhaseRequest && strings.Contains(string(a.Args), `"limit":3`))
		resp = resp || (a.Phase == PhaseResponse && a.Result != nil && len(a.Result.Records) == 1)
	}
	if !req || !resp {
		t.Fatalf("activity = %+v", f.acts)
	}
	es := f.audit.Entries("c1")
	last := es[len(es)-1]
	if last.Event != AuditCall || last.Tool != "mux.list_chats" || last.ItemCount != 1 || last.ProfileID != "p1" {
		t.Fatalf("audit = %+v", last)
	}
}

func TestAuditBounds(t *testing.T) {
	a := &MemoryAudit{Max: 3, MaxAge: time.Hour}
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := range 5 {
		a.Append(AuditEntry{Time: t0.Add(time.Duration(i) * time.Minute)})
	}
	if n := len(a.Entries("")); n != 3 {
		t.Fatalf("len = %d", n)
	}
	a.Append(AuditEntry{Time: t0.Add(2 * time.Hour)})
	if n := len(a.Entries("")); n != 1 {
		t.Fatalf("aged len = %d", n)
	}
}

func TestSensitiveResultsStayOutOfActivityAndOutcomes(t *testing.T) {
	f := newFixture(t)
	f.b.MustRegister(RegistryPhone, Tool{Name: "phone.location.current", Description: "loc", Profile: ProfileNone, Interactive: true,
		Scopes: []Scope{"phone.location"}, Approval: ApprovalAlways,
		Prepare: func(ctx context.Context, c *Call) (*Review, error) {
			return &Review{Summary: "Share location once"}, nil
		},
		Execute: func(ctx context.Context, c *Call, r *Review) (*Result, error) {
			out := &Result{Sensitive: true}
			_ = out.SetData(map[string]float64{"lat": 45.42, "lng": -75.69})
			return out, nil
		}})
	// The phone card is the path under test, so this session asks for phone tools.
	p, _ := f.b.Open(Session{Source: SourceMuxAI, ID: "t1", Grant: Grant{Scopes: []Scope{"phone.location"},
		Policy: Policy{GroupPhone: DecisionAsk}}})
	_ = f.b.SetIntent(p, []Scope{"phone.location"})
	r := f.b.Propose(context.Background(), p, "phone.location.current", nil)
	ref, _ := f.b.Approve(r.Proposal.ID)
	out := f.b.Invoke(context.Background(), p, "phone.location.current", nil, ref)
	if out.Error != nil || !strings.Contains(string(out.Data), "45.42") {
		t.Fatalf("caller lost the value: %+v", out)
	}
	for _, a := range f.acts {
		b, _ := json.Marshal(a)
		if strings.Contains(string(b), "45.42") {
			t.Fatalf("activity leaked: %s", b)
		}
	}
	if op, _ := f.b.Proposal(r.Proposal.ID); op.Outcome == nil || len(op.Outcome.Data) != 0 || !op.Outcome.Sensitive {
		t.Fatalf("stored outcome = %+v", op.Outcome)
	}
}
