package phonetools

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	tb "most/core/toolbroker"
)

// fakeHost records the events the device emits and plays the native app's part.
type fakeHost struct {
	mu        sync.Mutex
	events    []map[string]any
	decisions []Decision
	requests  chan map[string]any
}

func (h *fakeHost) emit(e map[string]any) {
	h.mu.Lock()
	h.events = append(h.events, e)
	h.mu.Unlock()
	if e["type"] == "phone.request" {
		h.requests <- e
	}
}

func (h *fakeHost) decide(d Decision) {
	h.mu.Lock()
	h.decisions = append(h.decisions, d)
	h.mu.Unlock()
}

func (h *fakeHost) ofType(t string) []map[string]any {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []map[string]any
	for _, e := range h.events {
		if e["type"] == t {
			out = append(out, e)
		}
	}
	return out
}

func (h *fakeHost) lastDecision() Decision {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.decisions[len(h.decisions)-1]
}

type fixture struct {
	t     *testing.T
	b     *tb.Broker
	d     *Device
	h     *fakeHost
	ai    tb.Principal
	audit *tb.MemoryAudit
}

var testEgress = Egress{Provider: "ExampleAI", Model: "example-1"}

func allScopes() []tb.Scope {
	seen := map[tb.Scope]bool{}
	var out []tb.Scope
	for _, t := range catalog {
		if s := tb.Scope(t.Scope()); !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// setup opens a session with the Phone tools group set to Ask, to exercise the approval card.
func setup(t *testing.T, opts Options, scopes ...tb.Scope) *fixture {
	t.Helper()
	return setupPolicy(t, opts, tb.Policy{tb.GroupPhone: tb.DecisionAsk}, scopes...)
}

// setupPolicy opens a session with policy; nil keeps the defaults.
func setupPolicy(t *testing.T, opts Options, policy tb.Policy, scopes ...tb.Scope) *fixture {
	t.Helper()
	h := &fakeHost{requests: make(chan map[string]any, 16)}
	opts.Emit = h.emit
	d := New(opts)
	audit := tb.NewMemoryAudit()
	b := tb.New(tb.Options{Audit: audit, Observer: d.Observe})
	if err := d.Register(b); err != nil {
		t.Fatal(err)
	}
	d.SetCapabilities(Names())
	d.SetHostState(true, true)
	d.SetEgress(func(id string) (Egress, bool) { return testEgress, id == "s1" })
	d.OnDecision(h.decide)
	if scopes == nil {
		scopes = allScopes()
	}
	ai, err := b.Open(tb.Session{Source: tb.SourceMuxAI, ID: "s1", Grant: tb.Grant{Scopes: scopes, Policy: policy},
		Limits: tb.Limits{ProposalsPerMinute: 100, MaxPending: 10, Concurrent: 8, ReadsPerMinute: 1000, ReadBurst: 100}})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.SetIntent(ai, scopes); err != nil {
		t.Fatal(err)
	}
	return &fixture{t: t, b: b, d: d, h: h, ai: ai, audit: audit}
}

// invoke follows the mux assistant's loop: a first call proposes and returns, the resume carries the ref.
func (f *fixture) invoke(name, args, ref string) *tb.Result {
	if ref == "" {
		return f.b.Propose(context.Background(), f.ai, name, json.RawMessage(args))
	}
	return f.b.Invoke(context.Background(), f.ai, name, json.RawMessage(args), ref)
}

func (f *fixture) invokeAsync(name, args, ref string) chan *tb.Result {
	ch := make(chan *tb.Result, 1)
	go func() { ch <- f.invoke(name, args, ref) }()
	return ch
}

func (f *fixture) next() map[string]any {
	f.t.Helper()
	select {
	case e := <-f.h.requests:
		return e
	case <-time.After(2 * time.Second):
		f.t.Fatal("no phone.request")
		return nil
	}
}

func wait(t *testing.T, ch chan *tb.Result) *tb.Result {
	t.Helper()
	select {
	case r := <-ch:
		return r
	case <-time.After(2 * time.Second):
		t.Fatal("Invoke did not return")
		return nil
	}
}

func data(t *testing.T, r *tb.Result) map[string]any {
	t.Helper()
	if r.Error != nil {
		t.Fatalf("error %s: %s", r.Error.Class, r.Error.Message)
	}
	var m map[string]any
	if err := json.Unmarshal(r.Data, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// approve proposes a per-use call, taps Allow on the card and returns the ref.
func (f *fixture) approve(name, args string) string {
	f.t.Helper()
	r := f.invoke(name, args, "")
	if r.Error != nil || r.Proposal == nil || r.Proposal.State != tb.OpPending {
		f.t.Fatalf("first call = %+v %+v", r.Error, r.Proposal)
	}
	if !f.d.DecideApproval(r.Proposal.ID, true) {
		f.t.Fatal("DecideApproval refused")
	}
	d := f.h.lastDecision()
	if !d.Approved || d.Ref == "" || d.ProposalID != r.Proposal.ID || d.SessionID != "s1" {
		f.t.Fatalf("decision = %+v", d)
	}
	return d.Ref
}

func (f *fixture) complete(e map[string]any, outcome Outcome, result string) {
	f.t.Helper()
	if !f.d.Complete(e["request_id"].(string), outcome, json.RawMessage(result)) {
		f.t.Fatal("completion refused")
	}
}

func TestMCPAndBackgroundCannotReachPhoneTools(t *testing.T) {
	f := setup(t, Options{})
	if _, err := f.b.Open(tb.Session{Source: tb.SourceMCPClient, ID: "c1", Grant: tb.Grant{Scopes: []tb.Scope{"phone.battery"}}}); err == nil {
		t.Fatal("MCP client held a device scope")
	}
	if _, err := f.b.Open(tb.Session{Source: tb.SourceMCPClient, ID: "c1", Grant: tb.Grant{Tools: []string{"phone.location.current"}}}); err == nil {
		t.Fatal("MCP client held a device tool")
	}
	mcp, err := f.b.Open(tb.Session{Source: tb.SourceMCPClient, ID: "c2", Grant: tb.Grant{Profiles: []string{"p"}, Scopes: []tb.Scope{tb.ScopeChats}}})
	if err != nil {
		t.Fatal(err)
	}
	bg, _ := f.b.Open(tb.Session{Source: tb.SourceMuxAIBackground, ID: "r1", Grant: tb.Grant{Profiles: []string{"p"}, Scopes: []tb.Scope{tb.ScopeChats}}})
	for _, p := range []tb.Principal{mcp, bg} {
		ds, err := f.b.List(context.Background(), p)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range ds {
			if strings.HasPrefix(d.Name, "phone.") {
				t.Fatalf("listed %s", d.Name)
			}
		}
		for _, name := range Names() {
			r := f.b.Propose(context.Background(), p, name, json.RawMessage(`{"enabled":true,"text":"hi","kind":"light"}`))
			if r.Error == nil || r.Error.Class != tb.ErrNotFound {
				t.Fatalf("%s reached: %+v", name, r.Error)
			}
		}
	}
	if len(f.h.ofType("phone.request"))+len(f.h.ofType("phone.approval")) != 0 {
		t.Fatal("an MCP or background call reached the device")
	}
}

func TestBackgroundCannotUseInteractiveApproval(t *testing.T) {
	f := setup(t, Options{})
	ref := f.approve("phone.alarm.open_clock", `{}`)
	bg, _ := f.b.Open(tb.Session{Source: tb.SourceMuxAIBackground, ID: "r1", Grant: tb.Grant{Profiles: []string{"p"}, Scopes: []tb.Scope{tb.ScopeChats}}})
	if r := f.b.Invoke(context.Background(), bg, "phone.alarm.open_clock", nil, ref); r.Error == nil || r.Error.Class != tb.ErrNotFound {
		t.Fatalf("background with ref = %+v", r.Error)
	}
	ch := f.invokeAsync("phone.alarm.open_clock", `{}`, ref)
	f.complete(f.next(), OK, `{"opened":true}`)
	if m := data(t, wait(t, ch)); m["opened"] != true {
		t.Fatalf("clock = %+v", m)
	}
}

func TestPhoneToolsListedForMuxAI(t *testing.T) {
	f := setup(t, Options{})
	ds, err := f.b.List(context.Background(), f.ai)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]tb.Descriptor{}
	for _, d := range ds {
		got[d.Name] = d
	}
	for _, tool := range catalog {
		d, ok := got[tool.Name]
		if !ok || d.Registry != tb.RegistryPhone || d.NeedsApproval != tool.PerUse {
			t.Fatalf("%s = %+v", tool.Name, d)
		}
	}
}

func TestSessionToolNeedsScope(t *testing.T) {
	f := setup(t, Options{}, "phone.network")
	if r := f.invoke("phone.battery.get", `{}`, ""); r.Error == nil || r.Error.Class != tb.ErrNotFound {
		t.Fatalf("without scope = %+v", r.Error)
	}
	ch := f.invokeAsync("phone.network.get", `{}`, "")
	e := f.next()
	if e["session_id"] != "s1" || e["result_class"] != ResultCoarse || e["egress"] != nil {
		t.Fatalf("request = %+v", e)
	}
	f.complete(e, OK, `{"connected":true,"validated":true,"metered":false,"transport":"wifi","ssid":"Home"}`)
	r := wait(t, ch)
	m := data(t, r)
	if m["transport"] != "wifi" || m["ssid"] != nil || r.Sensitive {
		t.Fatalf("network = %+v", m)
	}
}

func TestLocationFlow(t *testing.T) {
	f := setup(t, Options{})
	r := f.invoke("phone.location.current", `{}`, "")
	ap := f.h.ofType("phone.approval")
	if len(ap) != 1 || ap[0]["proposal_id"] != r.Proposal.ID {
		t.Fatalf("card = %+v", ap)
	}
	if s := ap[0]["summary"].(string); !strings.Contains(s, "ExampleAI example-1") {
		t.Fatalf("summary does not name the destination: %q", s)
	}
	var detail map[string]any
	_ = json.Unmarshal(ap[0]["detail"].(json.RawMessage), &detail)
	if dst := detail["destination"].(map[string]any); dst["provider"] != "ExampleAI" || dst["model"] != "example-1" {
		t.Fatalf("detail = %+v", detail)
	}
	if !f.d.DecideApproval(r.Proposal.ID, true) {
		t.Fatal("approve refused")
	}
	ref := f.h.lastDecision().Ref
	if len(f.h.ofType("phone.approval.closed")) != 1 {
		t.Fatal("card not closed")
	}
	ch := f.invokeAsync("phone.location.current", `{}`, ref)
	e := f.next()
	if eg := e["egress"].(*Egress); *eg != testEgress {
		t.Fatalf("egress = %+v", eg)
	}
	f.complete(e, OK, `{"precision":"precise","accuracy_m":12.5,"fix_age_ms":400,"latitude":45.42153,"longitude":-75.69719,"street":"x"}`)
	loc := wait(t, ch)
	m := data(t, loc)
	if m["precision"] != "approximate" || m["accuracy_m"] != float64(ApproximateMinAccuracyM) ||
		m["latitude"] != 45.42 || m["longitude"] != -75.7 || m["street"] != nil || !loc.Sensitive {
		t.Fatalf("location = %+v", m)
	}
	if r := f.invoke("phone.location.current", `{}`, ref); r.Error == nil || r.Error.Class != tb.ErrApprovalRequired {
		t.Fatalf("replay = %+v", r.Error)
	}
	// Audit entries carry no position.
	raw, _ := json.Marshal(f.audit.Entries(""))
	if strings.Contains(string(raw), "45.4") || strings.Contains(string(raw), "-75.") {
		t.Fatalf("audit leaked the position: %s", raw)
	}
}

func TestApprovalBindsExactArgs(t *testing.T) {
	f := setup(t, Options{})
	ref := f.approve("phone.tts.speak", `{"text":"Hello Alice"}`)
	for _, args := range []string{`{"text":"Hello Bob"}`, `{"text":"Hello Alice","locale":"en-US"}`} {
		if r := f.invoke("phone.tts.speak", args, ref); r.Error == nil || r.Error.Class != tb.ErrApprovalRequired {
			t.Fatalf("%s = %+v", args, r.Error)
		}
	}
	// The ref was consumed by the first mismatched use.
	if r := f.invoke("phone.tts.speak", `{"text":"Hello Alice"}`, ref); r.Error == nil {
		t.Fatal("ref reused")
	}
}

func TestDeclineAndForeground(t *testing.T) {
	f := setup(t, Options{})
	r := f.invoke("phone.camera.capture_photo", `{}`, "")
	f.d.SetHostState(false, true)
	if f.d.DecideApproval(r.Proposal.ID, true) {
		t.Fatal("approved while in the background")
	}
	if n := len(f.h.ofType("phone.approval.closed")); n != 1 {
		t.Fatalf("card not hidden: %d", n)
	}
	f.d.SetHostState(true, true)
	if n := len(f.h.ofType("phone.approval")); n != 2 {
		t.Fatalf("card not shown again: %d", n)
	}
	if !f.d.DecideApproval(r.Proposal.ID, false) {
		t.Fatal("decline refused")
	}
	if d := f.h.lastDecision(); d.Approved || d.Ref != "" {
		t.Fatalf("decline = %+v", d)
	}
	if p, _ := f.b.Proposal(r.Proposal.ID); p.State != tb.OpDeclined {
		t.Fatalf("proposal = %s", p.State)
	}
	f.d.SetHostState(false, true)
	if r := f.invoke("phone.alarm.open_clock", `{}`, ""); r.Error == nil || r.Error.Class != tb.ErrForegroundRequired {
		t.Fatalf("propose in background = %+v", r.Error)
	}
}

func TestCardsShowOneAtATime(t *testing.T) {
	f := setup(t, Options{})
	a := f.invoke("phone.alarm.open_clock", `{}`, "")
	b := f.invoke("phone.tts.speak", `{"text":"hi"}`, "")
	if n := len(f.h.ofType("phone.approval")); n != 1 {
		t.Fatalf("cards shown = %d", n)
	}
	if f.d.DecideApproval(b.Proposal.ID, true) {
		t.Fatal("approved a card that is not shown")
	}
	f.d.DecideApproval(a.Proposal.ID, false)
	ap := f.h.ofType("phone.approval")
	if len(ap) != 2 || ap[1]["proposal_id"] != b.Proposal.ID {
		t.Fatalf("next card = %+v", ap)
	}
}

func TestNoEgressNoValueTool(t *testing.T) {
	f := setup(t, Options{})
	f.d.SetEgress(func(string) (Egress, bool) { return Egress{}, false })
	if r := f.invoke("phone.clipboard.paste_text", `{}`, ""); r.Error == nil || r.Error.Class != tb.ErrUnavailable {
		t.Fatalf("paste without egress = %+v", r.Error)
	}
	// Receipt tools do not send content to the model and need no destination.
	if r := f.invoke("phone.alarm.open_clock", `{}`, ""); r.Error != nil {
		t.Fatalf("clock = %+v", r.Error)
	}
}

func TestPasteValueAndDecline(t *testing.T) {
	f := setup(t, Options{})
	ref := f.approve("phone.clipboard.paste_text", `{"maxChars":5}`)
	ch := f.invokeAsync("phone.clipboard.paste_text", `{"maxChars":5}`, ref)
	f.complete(f.next(), OK, `{"text":"hello world","chars":11}`)
	paste := wait(t, ch)
	m := data(t, paste)
	if m["text"] != "hello" || m["chars"] != float64(5) || !paste.Sensitive {
		t.Fatalf("paste = %+v", m)
	}
	ref = f.approve("phone.contacts.pick", `{"field":"phone"}`)
	ch = f.invokeAsync("phone.contacts.pick", `{"field":"phone"}`, ref)
	f.complete(f.next(), Denied, ``)
	if r := wait(t, ch); r.Error == nil || r.Error.Class != tb.ErrDenied {
		t.Fatalf("declined send = %+v", r.Error)
	}
}

func jpeg(extra string) string {
	return base64.StdEncoding.EncodeToString(append([]byte{0xff, 0xd8, 0xff, 0xdb}, extra...))
}

func TestPhotosOnlyWhenSent(t *testing.T) {
	f := setup(t, Options{})
	img := `{"mime":"image/jpeg","data":"` + jpeg("pixels") + `","width":1600,"height":1200}`
	cases := []struct {
		result string
		sent   bool
	}{
		{`{"count":1,"sent":false,"images":[` + img + `]}`, false},
		{`{"count":1,"sent":true,"images":[` + img + `]}`, true},
		{`{"count":1,"sent":true,"images":[{"mime":"image/jpeg","data":"` + jpeg("Exif\x00\x00gps") + `","width":10,"height":10}]}`, false},
		{`{"count":1,"sent":true,"images":[{"mime":"image/gif","data":"R0lG","width":10,"height":10}]}`, false},
	}
	for i, c := range cases {
		ref := f.approve("phone.photo.pick", `{}`)
		ch := f.invokeAsync("phone.photo.pick", `{}`, ref)
		f.complete(f.next(), OK, c.result)
		r := wait(t, ch)
		m := data(t, r)
		if m["sent"] != c.sent || (m["images"] != nil) != c.sent || r.Sensitive != c.sent || m["sensitive"] != nil {
			t.Fatalf("case %d = %+v", i, m)
		}
	}
}

func TestFlashlightOffNeedsNoApproval(t *testing.T) {
	f := setup(t, Options{})
	ch := f.invokeAsync("phone.flashlight.off", `{}`, "")
	f.complete(f.next(), OK, `{"enabled":false}`)
	if m := data(t, wait(t, ch)); m["enabled"] != false {
		t.Fatalf("off = %+v", m)
	}
	if r := f.invoke("phone.flashlight.on", `{}`, ""); r.Proposal == nil {
		t.Fatalf("on = %+v", r)
	}
}

func TestBackgroundCancelsForegroundWork(t *testing.T) {
	f := setup(t, Options{})
	ref := f.approve("phone.flashlight.on", `{}`)
	ch := f.invokeAsync("phone.flashlight.on", `{}`, ref)
	e := f.next()
	f.d.SetHostState(false, true)
	if r := wait(t, ch); r.Error == nil || r.Error.Class != tb.ErrCancelled {
		t.Fatalf("after background = %+v", r.Error)
	}
	c := f.h.ofType("phone.cancel")
	if len(c) != 1 || c[0]["request_id"] != e["request_id"] || c[0]["reason"] != "background" {
		t.Fatalf("cancel = %+v", c)
	}
	if f.d.Complete(e["request_id"].(string), OK, json.RawMessage(`{"enabled":true}`)) {
		t.Fatal("late completion accepted")
	}
}

func TestBatteryContinuesInBackground(t *testing.T) {
	f := setup(t, Options{})
	ch := f.invokeAsync("phone.battery.get", `{}`, "")
	e := f.next()
	f.d.SetHostState(false, false)
	f.complete(e, OK, `{"percent":10}`)
	if m := data(t, wait(t, ch)); m["percent"] != float64(10) {
		t.Fatalf("battery = %+v", m)
	}
}

func TestCancelSession(t *testing.T) {
	f := setup(t, Options{})
	ch := f.invokeAsync("phone.device.get", `{}`, "")
	f.next()
	f.invoke("phone.alarm.open_clock", `{}`, "")
	f.d.CancelSession("s1")
	if r := wait(t, ch); r.Error == nil || r.Error.Class != tb.ErrCancelled {
		t.Fatalf("in-flight = %+v", r.Error)
	}
	if len(f.h.ofType("phone.approval.closed")) != 1 {
		t.Fatal("card stayed open")
	}
}

func TestQueueTimeoutAndCompletions(t *testing.T) {
	d := New(Options{Deadline: 30 * time.Millisecond, Emit: func(map[string]any) {}})
	d.SetCapabilities(Names())
	tool := byName["phone.device.get"]
	r := d.dispatch(context.Background(), "s1", tool, map[string]any{}, nil, false)
	if r.outcome != Timeout {
		t.Fatalf("timeout = %s", r.outcome)
	}

	h := &fakeHost{requests: make(chan map[string]any, 16)}
	d = New(Options{Emit: h.emit})
	d.SetCapabilities(Names())
	results := make(chan devResult, MaxQueued+1)
	for i := 0; i <= MaxQueued; i++ {
		go func() { results <- d.dispatch(context.Background(), "s1", tool, map[string]any{}, nil, false) }()
	}
	first := <-h.requests
	deadline := time.Now().Add(2 * time.Second)
	for {
		d.mu.Lock()
		n := len(d.queue)
		d.mu.Unlock()
		if n == MaxQueued || time.Now().After(deadline) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if r := d.dispatch(context.Background(), "s1", tool, map[string]any{}, nil, false); r.outcome != Busy {
		t.Fatalf("over queue = %s", r.outcome)
	}
	id := first["request_id"].(string)
	if !d.Complete(id, OK, json.RawMessage(`{"platform":"android"}`)) || d.Complete(id, OK, nil) || d.Complete("x", OK, nil) {
		t.Fatal("duplicate or unknown completion accepted")
	}
	for i := 0; i < MaxQueued; i++ {
		e := <-h.requests
		d.Complete(e["request_id"].(string), ApprovalOutcomeForTest, nil)
	}
	got := map[Outcome]int{}
	for i := 0; i <= MaxQueued; i++ {
		got[(<-results).outcome]++
	}
	if got[OK] != 1 || got[Unavailable] != MaxQueued {
		t.Fatalf("outcomes = %+v", got)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan devResult, 1)
	go func() { done <- d.dispatch(ctx, "s1", tool, map[string]any{}, nil, false) }()
	<-h.requests
	cancel()
	if r := <-done; r.outcome != Cancelled {
		t.Fatalf("ctx cancel = %s", r.outcome)
	}
}

// ApprovalOutcomeForTest is an outcome a host may not report; it becomes unavailable.
const ApprovalOutcomeForTest Outcome = "approval_required"

func TestSensorSummary(t *testing.T) {
	f := setup(t, Options{})
	ch := f.invokeAsync("phone.sensors.sample", `{"kind":"accelerometer"}`, "")
	e := f.next()
	args := e["args"].(map[string]any)
	if args["durationMs"] != int64(500) || args["rateHz"] != int64(10) || e["deadline_ms"] != int64(3500) {
		t.Fatalf("request = %+v", e)
	}
	f.complete(e, OK, `{"kind":"accelerometer","samples":5,"min":[0.1,0.2,9.7],"max":[0.3,0.4,9.9],"mean":[0.2,0.3,9.8],"series":[[1,2,3]]}`)
	m := data(t, wait(t, ch))
	if m["samples"] != float64(5) || len(m["mean"].([]any)) != 3 || m["series"] != nil {
		t.Fatalf("sensors = %+v", m)
	}
}

func TestArgumentBounds(t *testing.T) {
	bad := []struct{ tool, args string }{
		{"phone.sensors.sample", `{}`},
		{"phone.sensors.sample", `{"kind":"heart_rate"}`},
		{"phone.sensors.sample", `{"kind":"light","durationMs":2001}`},
		{"phone.sensors.sample", `{"kind":"light","rateHz":21}`},
		{"phone.sensors.sample", `{"kind":"light","rateHz":1.5}`},
		{"phone.location.current", `{"timeoutMs":15001}`},
		{"phone.location.current", `{"precision":"exact"}`},
		{"phone.clipboard.paste_text", `{"maxChars":1025}`},
		{"phone.clipboard.copy_text", `{}`},
		{"phone.clipboard.copy_text", `{"text":""}`},
		{"phone.clipboard.copy_text", `{"text":"` + strings.Repeat("a", 1025) + `"}`},
		{"phone.clipboard.copy_text", `{"text":"a\u0000b"}`},
		{"phone.photo.pick", `{"maxItems":4}`},
		{"phone.photo.pick", `{"kind":"video"}`},
		{"phone.contacts.pick", `{"field":"address"}`},
		{"phone.tts.speak", `{"text":"` + strings.Repeat("a", 501) + `"}`},
		{"phone.tts.speak", `{"text":"hi","locale":"../../x"}`},
		{"phone.flashlight.on", `{"enabled":true}`},
		{"phone.battery.get", `{"extra":1}`},
	}
	f := setup(t, Options{})
	for _, b := range bad {
		if r := f.invoke(b.tool, b.args, ""); r.Error == nil || r.Error.Class != tb.ErrInvalidArgument {
			t.Fatalf("%s %s = %+v", b.tool, b.args, r.Error)
		}
	}
	if _, err := byName["phone.clipboard.copy_text"].parse(json.RawMessage(`{"text":"` + strings.Repeat("é", 1024) + `","request_id":"r1"}`)); err != nil {
		t.Fatalf("1024 runes with request_id = %v", err)
	}
}

func TestCatalogNames(t *testing.T) {
	for _, tool := range catalog {
		if !strings.HasPrefix(tool.Name, "phone.") || tool.Title == "" || !json.Valid([]byte(tool.Schema)) {
			t.Fatalf("bad tool %+v", tool.Name)
		}
	}
}

func TestDefaultSpeaksWithoutACard(t *testing.T) {
	f := setupPolicy(t, Options{}, nil)
	ch := f.invokeAsync("phone.tts.speak", `{"text":"Hello Alice"}`, "")
	e := f.next()
	if e["tool"] != "phone.tts.speak" || e["args"].(map[string]any)["text"] != "Hello Alice" {
		t.Fatalf("request = %+v", e)
	}
	f.complete(e, OK, `{"status":"spoken"}`)
	r := wait(t, ch)
	if r.Proposal != nil {
		t.Fatalf("a proposal was created: %+v", r.Proposal)
	}
	if m := data(t, r); m["status"] != "spoken" {
		t.Fatalf("tts = %+v", m)
	}
	if n := len(f.h.ofType("phone.approval")); n != 0 {
		t.Fatalf("%d approval cards shown", n)
	}
}

func TestDefaultFlashlightAndClockWithoutACard(t *testing.T) {
	f := setupPolicy(t, Options{}, nil)
	for _, c := range []struct{ tool, result string }{
		{"phone.flashlight.on", `{"enabled":true,"auto_off_ms":30000}`},
		{"phone.alarm.open_clock", `{"opened":true}`},
	} {
		ch := f.invokeAsync(c.tool, `{}`, "")
		f.complete(f.next(), OK, c.result)
		if r := wait(t, ch); r.Error != nil || r.Proposal != nil {
			t.Fatalf("%s = %+v %+v", c.tool, r.Error, r.Proposal)
		}
	}
	if n := len(f.h.ofType("phone.approval")); n != 0 {
		t.Fatalf("%d approval cards shown", n)
	}
}

func TestDefaultValueSkipsTheSendReview(t *testing.T) {
	f := setupPolicy(t, Options{}, nil)
	ch := f.invokeAsync("phone.location.current", `{}`, "")
	e := f.next()
	if e["review"] != false || e["egress"] == nil {
		t.Fatalf("request = %+v", e)
	}
	f.complete(e, OK, `{"precision":"approximate","accuracy_m":3000,"fix_age_ms":10,"latitude":45.42,"longitude":-75.7}`)
	r := wait(t, ch)
	if m := data(t, r); m["latitude"] != 45.42 || !r.Sensitive {
		t.Fatalf("location = %+v sensitive=%v", m, r.Sensitive)
	}
}

func TestAskReviewsTheValue(t *testing.T) {
	f := setup(t, Options{})
	ref := f.approve("phone.location.current", `{}`)
	ch := f.invokeAsync("phone.location.current", `{}`, ref)
	e := f.next()
	if e["review"] != true {
		t.Fatalf("request = %+v", e)
	}
	f.complete(e, Denied, ``)
	wait(t, ch)
}

func TestNeverHidesPerUseTools(t *testing.T) {
	f := setupPolicy(t, Options{}, tb.Policy{tb.GroupPhone: tb.DecisionNever})
	if r := f.invoke("phone.tts.speak", `{"text":"hi"}`, ""); r.Error == nil || r.Error.Class != tb.ErrNotFound {
		t.Fatalf("tts under Never = %+v", r.Error)
	}
	if len(f.h.ofType("phone.request")) != 0 {
		t.Fatal("a blocked tool reached the device")
	}
}

func TestDefaultStillNeedsIntent(t *testing.T) {
	f := setupPolicy(t, Options{}, nil)
	if err := f.b.SetIntent(f.ai, nil); err != nil {
		t.Fatal(err)
	}
	if r := f.invoke("phone.tts.speak", `{"text":"hi"}`, ""); r.Error == nil || r.Proposal != nil {
		t.Fatalf("unrequested tts = %+v %+v", r.Error, r.Proposal)
	}
	if len(f.h.ofType("phone.request"))+len(f.h.ofType("phone.approval")) != 0 {
		t.Fatal("an unrequested call reached the device or showed a card")
	}
}
