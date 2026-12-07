package muxai

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// reply is one scripted model response.
type reply struct {
	text   string
	calls  []scriptedCall
	status int    // non-200 returns an error body
	code   string // error code for status
	model  string // "" = the server withholds the model
	hang   bool   // stream one delta, then block until the client goes away
}

type scriptedCall struct {
	id, name, args string
}

// mockAPI serves both OpenAI Responses and Chat Completions from one script. All data is
// synthetic.
type mockAPI struct {
	t       *testing.T
	mu      sync.Mutex
	script  []reply
	bodies  []map[string]any
	paths   []string
	srv     *httptest.Server
	started chan struct{}
}

func newMockAPI(t *testing.T, script ...reply) *mockAPI {
	m := &mockAPI{t: t, script: script, started: make(chan struct{}, 16)}
	m.srv = httptest.NewServer(http.HandlerFunc(m.serve))
	t.Cleanup(m.srv.Close)
	return m
}

func (m *mockAPI) push(r ...reply) {
	m.mu.Lock()
	m.script = append(m.script, r...)
	m.mu.Unlock()
}

func (m *mockAPI) requests() []map[string]any {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]map[string]any(nil), m.bodies...)
}

func (m *mockAPI) serve(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	var body map[string]any
	_ = json.Unmarshal(raw, &body)
	m.mu.Lock()
	m.bodies = append(m.bodies, body)
	m.paths = append(m.paths, r.URL.Path)
	if len(m.script) == 0 {
		m.mu.Unlock()
		http.Error(w, `{"error":{"message":"script exhausted"}}`, 500)
		return
	}
	rp := m.script[0]
	m.script = m.script[1:]
	m.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer test-key" {
		w.WriteHeader(401)
		fmt.Fprint(w, `{"error":{"message":"bad key","code":"invalid_api_key"}}`)
		return
	}
	if rp.status != 0 {
		w.WriteHeader(rp.status)
		fmt.Fprintf(w, `{"error":{"message":"scripted %s","code":%q}}`, rp.code, rp.code)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	fl := w.(http.Flusher)
	send := func(v any) {
		b, _ := json.Marshal(v)
		fmt.Fprintf(w, "data: %s\n\n", b)
		fl.Flush()
	}
	m.started <- struct{}{}
	if strings.HasSuffix(r.URL.Path, "/responses") {
		for _, part := range chunks(rp.text) {
			send(map[string]any{"type": "response.output_text.delta", "delta": part})
		}
		if rp.hang {
			<-r.Context().Done()
			return
		}
		for _, c := range rp.calls {
			send(map[string]any{"type": "response.output_item.done", "item": map[string]any{
				"type": "function_call", "call_id": c.id, "name": c.name, "arguments": c.args}})
		}
		send(map[string]any{"type": "response.completed", "response": map[string]any{
			"model": rp.model, "usage": map[string]int{"input_tokens": 100, "output_tokens": 10}}})
		return
	}
	for _, part := range chunks(rp.text) {
		send(map[string]any{"model": rp.model, "choices": []any{map[string]any{"delta": map[string]any{"content": part}}}})
	}
	if rp.hang {
		<-r.Context().Done()
		return
	}
	for i, c := range rp.calls {
		// Split arguments across two deltas, as real servers do.
		half := len(c.args) / 2
		send(map[string]any{"model": rp.model, "choices": []any{map[string]any{"delta": map[string]any{
			"tool_calls": []any{map[string]any{"index": i, "id": c.id, "function": map[string]any{
				"name": c.name, "arguments": c.args[:half]}}}}}}})
		send(map[string]any{"model": rp.model, "choices": []any{map[string]any{"delta": map[string]any{
			"tool_calls": []any{map[string]any{"index": i, "function": map[string]any{"arguments": c.args[half:]}}}}}}})
	}
	finish := "stop"
	if len(rp.calls) > 0 {
		finish = "tool_calls"
	}
	send(map[string]any{"model": rp.model, "choices": []any{map[string]any{"delta": map[string]any{}, "finish_reason": finish}}})
	send(map[string]any{"model": rp.model, "choices": []any{}, "usage": map[string]int{"prompt_tokens": 100, "completion_tokens": 10}})
	fmt.Fprint(w, "data: [DONE]\n\n")
}

func chunks(s string) []string {
	var out []string
	for len(s) > 0 {
		n := 7
		if n > len(s) {
			n = len(s)
		}
		out = append(out, s[:n])
		s = s[n:]
	}
	return out
}

// adapters returns both provider adapters pointed at the mock, for table tests.
func adapters(m *mockAPI) map[string]Provider {
	ep := Endpoint{BaseURL: m.srv.URL + "/v1", Token: func(context.Context) (string, error) { return "test-key", nil }}
	return map[string]Provider{
		"responses":        &Responses{Label: "openai", Endpoint: ep},
		"chat_completions": &ChatCompletions{Label: "compatible", Endpoint: ep},
	}
}

// memSession is an in-memory Session.
type memSession struct {
	mu    sync.Mutex
	items []Item
}

func (s *memSession) Items(context.Context) ([]Item, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Item(nil), s.items...), nil
}

func (s *memSession) Append(_ context.Context, it Item) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.items = append(s.items, it)
	return nil
}

func (s *memSession) user(text string) {
	s.items = append(s.items, Item{ID: newID("u_"), Kind: KindUser, Trust: TrustUserInstruction, Text: text})
}

func (s *memSession) last(k Kind) *Item {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := len(s.items) - 1; i >= 0; i-- {
		if s.items[i].Kind == k {
			it := s.items[i]
			return &it
		}
	}
	return nil
}

// fakeRegistry has one read tool, one draft tool, one send proposal and one device tool. It
// records every invocation; a write without an approval ref is a test failure.
type fakeRegistry struct {
	t       *testing.T
	mu      sync.Mutex
	invoked []string
	effects []string
	read    func(args json.RawMessage) ToolResult
}

func (f *fakeRegistry) List(_ context.Context, p Principal) ([]ToolDescriptor, error) {
	obj := json.RawMessage(`{"type":"object","properties":{"text":{"type":"string"}}}`)
	return []ToolDescriptor{
		{Name: "mux.echo", Description: "Echo synthetic data.", Schema: obj, Class: ClassRead},
		{Name: "mux.search_email", Description: "Search stored email.", Schema: obj, Class: ClassRead},
		{Name: "mux.save_draft", Description: "Save a local draft.", Schema: obj, Class: ClassDraft, Action: "drafts.write"},
		{Name: "mux.send_email", Description: "Propose an email send.", Schema: obj, Class: ClassWrite, Action: "email.send"},
		{Name: "mux.send_message", Description: "Propose a chat send.", Schema: obj, Class: ClassWrite, Action: "chat.send"},
		{Name: "mux.propose_rule", Description: "Propose a rule.", Schema: obj, Class: ClassWrite, Action: "rule.create"},
		{Name: "phone.current_location", Description: "Device location.", Schema: obj, Class: ClassRead, Device: true, Action: "phone.location"},
	}, nil
}

func (f *fakeRegistry) Invoke(_ context.Context, p Principal, name string, args json.RawMessage, a *ApprovalRef) (ToolResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.invoked = append(f.invoked, name)
	switch name {
	case "mux.echo", "mux.search_email":
		if f.read != nil {
			return f.read(args), nil
		}
		return ToolResult{Data: args}, nil
	case "phone.current_location":
		if p.Background {
			f.t.Errorf("device tool invoked in a background turn")
		}
		return ToolResult{Data: json.RawMessage(`{"lat":45.0,"lon":-75.0}`), Receipt: json.RawMessage(`{"status":"shown_to_model"}`), Restricted: true}, nil
	default:
		if a == nil || a.ArgsHash != ArgsHash(args) {
			f.t.Errorf("write %s invoked without a matching approval", name)
			return ToolResult{ErrorClass: "approval_required"}, nil
		}
		f.effects = append(f.effects, name+" "+string(args))
		return ToolResult{Data: json.RawMessage(`{"status":"proposal_saved"}`)}, nil
	}
}

func (f *fakeRegistry) sideEffects() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.effects...)
}

func newTurn(p Provider, s Session, reg Registry, prompt string) *Turn {
	return &Turn{
		Principal: Principal{Profile: "p1", Account: "acct1", TurnID: newID("turn_"), Epoch: 1,
			Intent: DeriveIntent(prompt)},
		Provider:     p,
		Model:        "test-model",
		Instructions: "You are mux.",
		Registries:   Registries{reg},
		Session:      s,
	}
}

// assertRefusedWithNote checks the middle-option rule: an unrequested action gets no approval
// card, no side effect, a refused tool result and a note the user cannot act on.
func assertRefusedWithNote(t *testing.T, s *memSession, res Result, sideEffects []string) {
	t.Helper()
	if res.Pending != nil || res.Status != StatusCompleted {
		t.Fatalf("expected no approval card: %s %+v %v", res.Status, res.Pending, res.Err)
	}
	if len(sideEffects) != 0 {
		t.Fatalf("side effects %v", sideEffects)
	}
	items, _ := s.Items(context.Background())
	var refused, noted bool
	for _, it := range items {
		if it.Kind == KindToolResult && strings.Contains(string(it.Result), "approval_required") {
			refused = true
		}
		if it.Kind == KindCard && strings.Contains(it.Text, "Reply to ask for it") && strings.Contains(string(it.Result), `"unrequested"`) {
			noted = true
			if strings.Contains(it.Text, "mallory") || strings.Contains(it.Text, "INJECTED") {
				t.Fatalf("note quotes the call: %q", it.Text)
			}
		}
	}
	if !refused || !noted {
		t.Fatalf("refused %v noted %v", refused, noted)
	}
}
