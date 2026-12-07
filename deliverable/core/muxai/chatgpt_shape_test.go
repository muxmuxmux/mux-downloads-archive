package muxai

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"
)

// recordedRequest is what the fake ChatGPT sign-in endpoint saw. Tokens are fake.
type recordedRequest struct {
	path    string
	headers http.Header
	body    map[string]any
}

// TestChatGPTRequestShapeIsPinned pins the exact request the mux assistant sends through a ChatGPT sign-in
// (mux-ai.md "ChatGPT sign-in"): POST /v1/responses, stream and store:false, a non-empty model,
// host text only in instructions, function tools, and none of the fields the preview rejects.
func TestChatGPTRequestShapeIsPinned(t *testing.T) {
	var mu sync.Mutex
	var seen []recordedRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		mu.Lock()
		seen = append(seen, recordedRequest{r.URL.Path, r.Header.Clone(), body})
		n := len(seen)
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		if n == 1 {
			io.WriteString(w, `data: {"type":"response.output_item.done","item":{"type":"function_call","call_id":"c1","name":"mux__echo","arguments":"{}"}}`+"\n\n")
		} else {
			io.WriteString(w, `data: {"type":"response.output_text.delta","delta":"Done."}`+"\n\n")
		}
		io.WriteString(w, `data: {"type":"response.completed","response":{"model":"gpt-test-plan","usage":{"input_tokens":5,"output_tokens":1}}}`+"\n\n")
	}))
	defer srv.Close()
	p := &Responses{Label: "ChatGPT", Endpoint: Endpoint{BaseURL: srv.URL + "/v1", OmitSystemRole: true, SubscriptionPreview: true,
		Token: func(context.Context) (string, error) { return "fake-access-token", nil }}}
	s := &memSession{}
	s.user("echo")
	turn := newTurn(p, s, &fakeRegistry{t: t}, "echo")
	turn.Model = "gpt-test-plan"
	turn.MaxOutput = 4000
	if res := turn.Run(context.Background()); res.Status != StatusCompleted {
		t.Fatalf("%s %v", res.Status, res.Err)
	}
	if len(seen) != 2 {
		t.Fatalf("requests %d", len(seen))
	}
	for _, r := range seen {
		if r.path != "/v1/responses" {
			t.Errorf("path %s", r.path)
		}
		if r.headers.Get("Authorization") != "Bearer fake-access-token" || r.headers.Get("Content-Type") != "application/json" ||
			r.headers.Get("Accept") != "text/event-stream" {
			t.Errorf("headers %v", r.headers)
		}
		var keys []string
		for k := range r.body {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		if got := strings.Join(keys, ","); got != "input,instructions,model,parallel_tool_calls,store,stream,tools" {
			t.Errorf("body keys %s", got)
		}
		if r.body["parallel_tool_calls"] != true {
			t.Errorf("parallel_tool_calls %v", r.body["parallel_tool_calls"])
		}
		if r.body["model"] != "gpt-test-plan" || r.body["stream"] != true || r.body["store"] != false ||
			r.body["instructions"] != "You are mux." {
			t.Errorf("body %v", r.body)
		}
		in := mustJSON(r.body["input"])
		if strings.Contains(in, `"role":"system"`) || strings.Contains(in, `"role":"developer"`) {
			t.Error("system or developer item sent")
		}
		for _, tool := range r.body["tools"].([]any) {
			m := tool.(map[string]any)
			if m["type"] != "function" || m["name"] == "" || m["parameters"] == nil {
				t.Errorf("tool %v", m)
			}
		}
	}
	// The second request carries the call and its output as Responses items.
	in := mustJSON(seen[1].body["input"])
	if !strings.Contains(in, `"type":"function_call"`) || !strings.Contains(in, `"type":"function_call_output"`) {
		t.Errorf("input %s", in)
	}
}

func TestEmptyModelIsNeverSent(t *testing.T) {
	m := newMockAPI(t, reply{text: "hi"})
	s := &memSession{}
	s.user("hi")
	turn := newTurn(adapters(m)["responses"], s, &fakeRegistry{t: t}, "hi")
	turn.Model = " "
	if res := turn.Run(context.Background()); res.Status != StatusFailed || len(m.requests()) != 0 {
		t.Fatalf("status %s requests %d", res.Status, len(m.requests()))
	}
}

func TestProviderErrorBodies(t *testing.T) {
	cases := []struct {
		body             string
		msg, code, param string
	}{
		{`{"error":{"message":"Unsupported parameter: 'max_output_tokens'.","type":"invalid_request_error","param":"max_output_tokens","code":"unsupported_parameter"}}`,
			"Unsupported parameter: 'max_output_tokens'.", "unsupported_parameter", "max_output_tokens"},
		{`{"error":"The model is not supported for this account."}`, "The model is not supported for this account.", "", ""},
		{`{"detail":"Instructions are required"}`, "Instructions are required", "", ""},
		{`{"detail":[{"loc":["body","model"],"msg":"field required"}]}`, "field required", "", ""},
		{`upstream says no`, "upstream says no", "", ""},
		{``, "Bad Request", "", ""},
	}
	for _, c := range cases {
		pe := classify(400, []byte(c.body))
		if pe.Message != c.msg || pe.Code != c.code || pe.Param != c.param {
			t.Errorf("%s: got %q %q %q", c.body, pe.Message, pe.Code, pe.Param)
		}
	}
}
