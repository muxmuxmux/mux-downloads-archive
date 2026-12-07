package muxai

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"most/core/toolbroker"
)

// gateRegistry's reads block until `want` of them are in flight at once, so a test proves they
// overlap; a read that waits too long fails instead of hanging. Writes need a matching approval.
// All data is synthetic.
type gateRegistry struct {
	t       *testing.T
	want    int
	mu      sync.Mutex
	cur     int
	max     int
	started int
	gate    chan struct{}
	once    sync.Once
	effects []string
	// delay makes a read finish later by its "text", so completion order differs from call order.
	delay map[string]time.Duration
	// block makes reads wait for cancellation after the gate opens.
	block bool
}

func newGateRegistry(t *testing.T, want int) *gateRegistry {
	return &gateRegistry{t: t, want: want, gate: make(chan struct{})}
}

func (g *gateRegistry) List(context.Context, Principal) ([]ToolDescriptor, error) {
	obj := json.RawMessage(`{"type":"object","properties":{"text":{"type":"string"}}}`)
	return []ToolDescriptor{
		{Name: "mux.echo", Schema: obj, Class: ClassRead},
		{Name: "mux.list_calendar_events", Schema: obj, Class: ClassRead},
		{Name: "mux.send_email", Schema: obj, Class: ClassWrite, Action: "email.send"},
	}, nil
}

func (g *gateRegistry) Invoke(ctx context.Context, _ Principal, name string, args json.RawMessage, a *ApprovalRef) (ToolResult, error) {
	if name == "mux.send_email" {
		if a == nil || a.ArgsHash != ArgsHash(args) {
			g.t.Errorf("write invoked without a matching approval")
			return ToolResult{ErrorClass: "approval_required"}, nil
		}
		g.mu.Lock()
		g.effects = append(g.effects, name)
		g.mu.Unlock()
		return ToolResult{Data: json.RawMessage(`{"status":"sent"}`)}, nil
	}
	g.mu.Lock()
	g.cur++
	g.started++
	g.max = max(g.max, g.cur)
	if g.cur >= g.want {
		g.once.Do(func() { close(g.gate) })
	}
	g.mu.Unlock()
	defer func() {
		g.mu.Lock()
		g.cur--
		g.mu.Unlock()
	}()
	select {
	case <-g.gate:
	case <-ctx.Done():
		return ToolResult{}, ctx.Err()
	case <-time.After(5 * time.Second):
		g.t.Errorf("read %s waited for %d reads in flight; they did not run concurrently", args, g.want)
		return ToolResult{ErrorClass: "timeout"}, nil
	}
	if g.block {
		<-ctx.Done()
		return ToolResult{}, ctx.Err()
	}
	var in struct {
		Text string `json:"text"`
	}
	_ = json.Unmarshal(args, &in)
	time.Sleep(g.delay[in.Text])
	return ToolResult{Data: args}, nil
}

func (g *gateRegistry) peak() (maxInFlight, started int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.max, g.started
}

func echoCalls(texts ...string) []scriptedCall {
	var cs []scriptedCall
	for i, x := range texts {
		cs = append(cs, scriptedCall{id: "c" + string(rune('1'+i)), name: "mux__echo", args: `{"text":"` + x + `"}`})
	}
	return cs
}

// results returns the call IDs of the stored tool results, in history order.
func resultIDs(s *memSession) []string {
	items, _ := s.Items(context.Background())
	var ids []string
	for _, it := range items {
		if it.Kind == KindToolResult {
			ids = append(ids, it.CallID)
		}
	}
	return ids
}

func TestReadsInOneResponseRunConcurrentlyInCallOrder(t *testing.T) {
	for name := range adapters(newMockAPI(t)) {
		t.Run(name, func(t *testing.T) {
			m := newMockAPI(t, reply{calls: echoCalls("a", "b", "c"), model: "m"}, reply{text: "Done.", model: "m"})
			s := &memSession{}
			s.user("what's on")
			reg := newGateRegistry(t, 3)
			// The first call finishes last.
			reg.delay = map[string]time.Duration{"a": 60 * time.Millisecond, "b": 30 * time.Millisecond}
			var statuses []TurnStatus
			turn := newTurn(adapters(m)[name], s, reg, "what's on")
			turn.Hooks.OnStatus = func(st TurnStatus) { statuses = append(statuses, st) }
			res := turn.Run(context.Background())
			if res.Status != StatusCompleted {
				t.Fatalf("%s %v", res.Status, res.Err)
			}
			if peak, _ := reg.peak(); peak != 3 {
				t.Fatalf("peak in flight %d", peak)
			}
			if got := strings.Join(resultIDs(s), ","); got != "c1,c2,c3" {
				t.Fatalf("results in order %s", got)
			}
			items, _ := s.Items(context.Background())
			for _, it := range items {
				if it.Kind == KindToolResult && !strings.Contains(string(it.Result), map[string]string{"c1": `"a"`, "c2": `"b"`, "c3": `"c"`}[it.CallID]) {
					t.Fatalf("result %s carries %s", it.CallID, it.Result)
				}
			}
			tools := 0
			for _, st := range statuses {
				if st.State == StateTool {
					tools++
					if st.Tool != "mux.echo" || len(st.Args) != 0 {
						t.Fatalf("batch status %+v", st)
					}
				}
			}
			if tools != 1 {
				t.Fatalf("tool statuses %d", tools)
			}
			// The second model request carries all three outputs.
			if reqs := m.requests(); len(reqs) != 2 || strings.Count(mustJSON(reqs[1]), `"c3"`) < 2 {
				t.Fatalf("second request %v", reqs)
			}
		})
	}
}

func TestConcurrentReadsAreBoundedAtFour(t *testing.T) {
	m := newMockAPI(t, reply{calls: echoCalls("a", "b", "c", "d", "e", "f"), model: "m"}, reply{text: "Done.", model: "m"})
	s := &memSession{}
	s.user("look everything up")
	reg := newGateRegistry(t, MaxConcurrentReads)
	reg.delay = map[string]time.Duration{"a": 20 * time.Millisecond, "b": 20 * time.Millisecond}
	res := newTurn(adapters(m)["responses"], s, reg, "look everything up").Run(context.Background())
	if res.Status != StatusCompleted {
		t.Fatalf("%s %v", res.Status, res.Err)
	}
	if peak, started := reg.peak(); peak != MaxConcurrentReads || started != 6 {
		t.Fatalf("peak %d started %d", peak, started)
	}
	if got := strings.Join(resultIDs(s), ","); got != "c1,c2,c3,c4,c5,c6" {
		t.Fatalf("results in order %s", got)
	}
}

func TestMixedResponseRunsReadsTogetherAndTheWriteInOrder(t *testing.T) {
	send := `{"text":"Running late.","to":"alice@example.com"}`
	m := newMockAPI(t,
		reply{calls: []scriptedCall{
			{"r1", "mux__echo", `{"text":"a"}`},
			{"r2", "mux__list_calendar_events", `{"text":"b"}`},
			{"w1", "mux__send_email", send},
			{"r3", "mux__echo", `{"text":"c"}`},
		}, model: "m"},
		reply{text: "Sent.", model: "m"},
	)
	s := &memSession{}
	prompt := "Check my calendar and reply to Alice that I'm running late"
	s.user(prompt)
	reg := newGateRegistry(t, 2)
	turn := newTurn(adapters(m)["responses"], s, reg, prompt)
	res := turn.Run(context.Background())
	if res.Status != StatusAwaiting || res.Pending == nil || res.Pending.CallID != "w1" {
		t.Fatalf("%s %+v %v", res.Status, res.Pending, res.Err)
	}
	if peak, started := reg.peak(); peak != 2 || started != 2 {
		t.Fatalf("reads before the write: peak %d started %d", peak, started)
	}
	if got := strings.Join(resultIDs(s), ","); got != "r1,r2" {
		t.Fatalf("results before approval %s", got)
	}
	if len(reg.effects) != 0 {
		t.Fatal("write ran before approval")
	}
	// After the approval the write runs, then the read after it.
	reg.want = 1
	res = turn.Resume(context.Background(), *res.Pending, Approve)
	if res.Status != StatusCompleted {
		t.Fatalf("resume %s %v", res.Status, res.Err)
	}
	if got := strings.Join(resultIDs(s), ","); got != "r1,r2,w1,r3" {
		t.Fatalf("results after approval %s", got)
	}
	if len(reg.effects) != 1 {
		t.Fatalf("effects %v", reg.effects)
	}
}

func TestCancellingConcurrentReadsAnswersEveryCall(t *testing.T) {
	m := newMockAPI(t, reply{calls: echoCalls("a", "b", "c"), model: "m"})
	s := &memSession{}
	s.user("look it up")
	reg := newGateRegistry(t, 3)
	reg.block = true
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-reg.gate
		cancel()
	}()
	done := make(chan Result, 1)
	go func() { done <- newTurn(adapters(m)["responses"], s, reg, "look it up").Run(ctx) }()
	var res Result
	select {
	case res = <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the cancelled turn did not end")
	}
	if res.Status != StatusCancelled {
		t.Fatalf("%s %v", res.Status, res.Err)
	}
	items, _ := s.Items(context.Background())
	if open := openCalls(items); len(open) != 0 {
		t.Fatalf("calls left open %+v", open)
	}
	n := 0
	for _, it := range items {
		if it.Kind == KindToolResult {
			n++
			if !it.Synthetic || !strings.Contains(string(it.Result), "cancelled") {
				t.Fatalf("result %+v", it)
			}
		}
	}
	if n != 3 {
		t.Fatalf("results %d", n)
	}
}

func TestBackgroundTurnReadsRunConcurrently(t *testing.T) {
	m := newMockAPI(t, reply{calls: echoCalls("a", "b"), model: "m"}, reply{text: "Summary.", model: "m"})
	s := &memSession{}
	s.user("summarize")
	reg := newGateRegistry(t, 2)
	turn := newTurn(adapters(m)["responses"], s, reg, "summarize")
	turn.Principal.Background = true
	if res := turn.Run(context.Background()); res.Status != StatusCompleted {
		t.Fatalf("%s %v", res.Status, res.Err)
	}
	if peak, _ := reg.peak(); peak != 2 {
		t.Fatalf("peak %d", peak)
	}
}

func TestOnlyPlainReadsRunConcurrently(t *testing.T) {
	cases := []struct {
		d    ToolDescriptor
		want bool
	}{
		{ToolDescriptor{Class: ClassRead}, true},
		{ToolDescriptor{Class: ClassRead, Device: true}, false},
		{ToolDescriptor{Class: ClassRead, Sequential: true}, false},
		{ToolDescriptor{Class: ClassWrite, AutoApproved: true}, false},
		{ToolDescriptor{Class: ClassWrite}, false},
		{ToolDescriptor{Class: ClassDraft}, false},
	}
	for _, c := range cases {
		if got := c.d.ConcurrentRead(); got != c.want {
			t.Errorf("%+v: %v", c.d, got)
		}
	}
}

func TestParallelToolCallsPerAdapter(t *testing.T) {
	m := newMockAPI(t)
	req := Request{Model: "m", Tools: []ToolSpec{{Name: "mux__echo", Parameters: json.RawMessage(`{"type":"object"}`)}}}
	a := adapters(m)
	if v, ok := a["responses"].(*Responses).body(req)["parallel_tool_calls"]; !ok || v != true {
		t.Fatalf("responses parallel_tool_calls %v", v)
	}
	// Generic endpoints may reject unknown fields; their default applies.
	if _, ok := a["chat_completions"].(*ChatCompletions).body(req)["parallel_tool_calls"]; ok {
		t.Fatal("chat completions sent parallel_tool_calls")
	}
}

func TestNowLineIsLocalWithOffset(t *testing.T) {
	toronto, err := time.LoadLocation("America/Toronto")
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		at   time.Time
		want string
	}{
		// 13:00 UTC is 08:00 in Toronto, the same day.
		{time.Date(2026, 12, 3, 13, 0, 0, 0, time.UTC), "Now: Thursday, 2026-12-03 08:00 (America/Toronto, UTC-05:00)."},
		// 04:30 UTC is still the previous evening locally.
		{time.Date(2026, 12, 4, 4, 30, 0, 0, time.UTC), "Now: Thursday, 2026-12-03 23:30 (America/Toronto, UTC-05:00)."},
		// The day daylight saving starts: after 03:00 local the offset is -04:00.
		{time.Date(2026, 3, 8, 12, 0, 0, 0, time.UTC), "Now: Sunday, 2026-03-08 08:00 (America/Toronto, UTC-04:00)."},
	}
	for _, c := range cases {
		if got := NowLine(c.at, toronto); !strings.HasPrefix(got, c.want) {
			t.Errorf("%v: %q", c.at, got)
		}
	}
}

func TestEveryModelCallGetsTheCurrentDate(t *testing.T) {
	toronto, _ := time.LoadLocation("America/Toronto")
	m := newMockAPI(t, reply{calls: echoCalls("a"), model: "m"}, reply{text: "Done.", model: "m"})
	s := &memSession{}
	s.user("what's today")
	now := time.Date(2026, 12, 3, 13, 0, 0, 0, time.UTC)
	turn := newTurn(adapters(m)["responses"], s, &fakeRegistry{t: t}, "what's today")
	// Each model call reads the clock again; here a day passes between them.
	calls := 0
	turn.Now = func() time.Time {
		calls++
		return now.Add(time.Duration(calls-1) * 24 * time.Hour)
	}
	turn.Zone = func() *time.Location { return toronto }
	if res := turn.Run(context.Background()); res.Status != StatusCompleted {
		t.Fatalf("%s %v", res.Status, res.Err)
	}
	reqs := m.requests()
	if len(reqs) != 2 {
		t.Fatalf("requests %d", len(reqs))
	}
	first, second := reqs[0]["instructions"].(string), reqs[1]["instructions"].(string)
	if !strings.HasPrefix(first, "You are mux.") || !strings.Contains(first, "Thursday, 2026-12-03 08:00 (America/Toronto, UTC-05:00)") ||
		!strings.Contains(second, "Friday, 2026-12-04 08:00") {
		t.Fatalf("instructions %q / %q", first, second)
	}
	// The date is never stored in history or sent as a user item.
	items, _ := s.Items(context.Background())
	for _, it := range items {
		if strings.Contains(it.Text, "2026-12-0") || strings.Contains(string(it.Result), "2026-12-0") {
			t.Fatalf("date stored in history: %+v", it)
		}
	}
	if strings.Contains(mustJSON(reqs[1]["input"]), "Now:") {
		t.Fatal("date line sent as input")
	}
}

func TestRecordsCarryLocalTime(t *testing.T) {
	toronto, _ := time.LoadLocation("America/Toronto")
	at := time.Date(2026, 12, 3, 14, 0, 0, 0, time.UTC)
	r := convertResultIn(&toolbroker.Result{Tool: "mux.search_email", Records: []toolbroker.Record{
		{Kind: "email", Time: at.UnixMilli(), Subject: "Lunch"}, {Kind: "chat"}}}, toronto)
	var out struct {
		Records []map[string]any `json:"records"`
	}
	if err := json.Unmarshal(r.Data, &out); err != nil || len(out.Records) != 2 {
		t.Fatalf("%s %v", r.Data, err)
	}
	if out.Records[0]["time_local"] != "2026-12-03T09:00:00-05:00" || out.Records[0]["time"] != float64(at.UnixMilli()) ||
		out.Records[0]["subject"] != "Lunch" {
		t.Fatalf("record %v", out.Records[0])
	}
	if _, ok := out.Records[1]["time_local"]; ok {
		t.Fatal("time_local without a time")
	}
	if r := convertResultIn(&toolbroker.Result{Tool: "mux.echo"}, toronto); strings.Contains(string(r.Data), "records") {
		t.Fatalf("empty records %s", r.Data)
	}
}
