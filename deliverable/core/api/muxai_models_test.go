package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"most/core/chatgptauth"
	"most/core/muxai"
)

// muxAICallErr makes an API call that must fail and returns its error text.
func muxAICallErr(t *testing.T, c *Core, method string, params any) string {
	t.Helper()
	msg := callErr(c, method, params)
	if msg == "" {
		t.Fatalf("%s succeeded", method)
	}
	return msg
}

type muxAIModelList struct {
	Models  []muxai.ModelInfo `json:"models"`
	Current string            `json:"current"`
	BaseURL string            `json:"base_url"`
}

// TestMuxAIModelPickerThroughTheCore discovers an endpoint's models before it is saved, lists and
// changes them afterwards, and checks the next turn sends the chosen model.
func TestMuxAIModelPickerThroughTheCore(t *testing.T) {
	c, _ := newBareCore(t)
	script := &muxAIScript{}
	var modelAuth []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			modelAuth = append(modelAuth, r.Header.Get("Authorization"))
			if r.Header.Get("Authorization") != "Bearer sk-test" {
				w.WriteHeader(401)
				fmt.Fprint(w, `{"error":{"message":"Incorrect API key provided: sk-wrong-key-0001.","type":"invalid_request_error","code":"invalid_api_key"}}`)
				return
			}
			fmt.Fprint(w, `{"object":"list","data":[{"id":"model-small","created":1},{"id":"model-large","created":2}]}`)
		case "/v1/chat/completions":
			script.serve(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	var opened struct {
		ConversationID int64 `json:"conversation_id"`
	}
	_ = json.Unmarshal(call(t, c, "muxai.open", nil), &opened)

	// The add form discovers from a base without /v1 and learns the normalized base.
	var found muxAIModelList
	raw := call(t, c, "muxai.discover_models", map[string]string{"base_url": srv.URL + "/", "key": "sk-test"})
	_ = json.Unmarshal(raw, &found)
	if found.BaseURL != srv.URL+"/v1" || len(found.Models) != 2 || found.Models[0].ID != "model-small" || found.Models[0].Name != "model-small" {
		t.Fatalf("discover = %s", raw)
	}
	if strings.Contains(string(raw), "sk-test") {
		t.Fatal("the key came back in the response")
	}
	// A wrong key shows the provider's message, without the key itself.
	msg := muxAICallErr(t, c, "muxai.discover_models", map[string]string{"base_url": srv.URL + "/v1", "key": "sk-wrong-key-0001"})
	if !strings.Contains(msg, "Incorrect API key provided") || !strings.Contains(msg, "HTTP 401") ||
		!strings.Contains(msg, "invalid_api_key") || strings.Contains(msg, "sk-wrong-key-0001") {
		t.Fatalf("401 message %q", msg)
	}
	if msg := muxAICallErr(t, c, "muxai.discover_models", map[string]string{"base_url": "http://example.com/v1"}); !strings.Contains(msg, "HTTPS") {
		t.Fatalf("plain HTTP message %q", msg)
	}

	var prov muxAIProvider
	_ = json.Unmarshal(call(t, c, "muxai.add_endpoint", map[string]string{"label": "Test", "base_url": found.BaseURL,
		"model": found.Models[0].ID, "key": "sk-test"}), &prov)

	// The saved account lists its models with the current one.
	var listed muxAIModelList
	_ = json.Unmarshal(call(t, c, "muxai.models", map[string]string{"id": prov.ID}), &listed)
	if len(listed.Models) != 2 || listed.Current != "model-small" {
		t.Fatalf("models = %+v", listed)
	}
	if modelAuth[len(modelAuth)-1] != "Bearer sk-test" {
		t.Fatal("the saved key was not used to list models")
	}

	// Choosing a model persists on the provider and the next turn sends it.
	call(t, c, "muxai.set_model", map[string]string{"id": prov.ID, "model": "model-large"})
	if msg := muxAICallErr(t, c, "muxai.set_model", map[string]string{"id": prov.ID, "model": "  "}); msg == "" {
		t.Fatal("empty model accepted")
	}
	var ps struct {
		Providers []muxAIProvider `json:"providers"`
		Selected  muxAISelection  `json:"selected"`
	}
	_ = json.Unmarshal(call(t, c, "muxai.providers", nil), &ps)
	if ps.Providers[0].Model != "model-large" || ps.Selected.Model != "model-large" || ps.Selected.ProviderID != prov.ID {
		t.Fatalf("providers after set_model = %+v", ps)
	}
	script.replies = append(script.replies, sseText("model-large", "Hello."))
	call(t, c, "channel.send", map[string]any{"conversation_id": opened.ConversationID, "text": "Hi", "profile_id": "everything"})
	until(t, "the reply", func() bool {
		items := muxAIItems(t, c)
		return len(items) == 2 && items[1].Kind == muxai.KindAssistant
	})
	script.mu.Lock()
	body := script.bodies[0]
	script.mu.Unlock()
	if !strings.Contains(body, `"model":"model-large"`) {
		t.Fatalf("turn request %s", body)
	}

	// Selecting with a model updates that provider's own model.
	call(t, c, "muxai.select", map[string]string{"id": prov.ID, "model": "model-small"})
	_ = json.Unmarshal(call(t, c, "muxai.providers", nil), &ps)
	if ps.Providers[0].Model != "model-small" || ps.Selected.Model != "model-small" {
		t.Fatalf("providers after select = %+v", ps)
	}
	// Selecting without a model keeps it.
	call(t, c, "muxai.select", map[string]string{"id": prov.ID})
	_ = json.Unmarshal(call(t, c, "muxai.providers", nil), &ps)
	if ps.Providers[0].Model != "model-small" {
		t.Fatalf("select without a model cleared it: %+v", ps)
	}

	// A model left on the selection by an earlier version moves onto its provider.
	_ = c.Store.SetMeta(c.ctx, muxAISelectedMeta, `{"provider_id":"`+prov.ID+`","model":"model-legacy"}`)
	_ = json.Unmarshal(call(t, c, "muxai.providers", nil), &ps)
	if ps.Providers[0].Model != "model-legacy" || ps.Selected.Model != "model-legacy" {
		t.Fatalf("legacy selection = %+v", ps)
	}
	if raw, _ := c.Store.Meta(c.ctx, muxAISelectedMeta); strings.Contains(raw, "model-legacy") {
		t.Fatalf("legacy selection kept its model: %s", raw)
	}
}

func TestMuxAIChatGPTModelList(t *testing.T) {
	c, _ := newBareCore(t)
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	fake := &fakeChatGPT{srv: srv, models: []chatgptauth.Model{{Slug: "gpt-plan-a", DisplayName: "Plan A"}, {Slug: "gpt-plan-b", DisplayName: "Plan B"}}}
	c.muxai.chatgpt = func(string) muxAIChatGPT { return fake }
	var id struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(call(t, c, "muxai.new_chatgpt", nil), &id)
	if err := c.muxAIProviderReady(context.Background(), id.ID, "user@example.com (Plus)"); err != nil {
		t.Fatal(err)
	}
	// With no saved model the first listed is current.
	var listed muxAIModelList
	_ = json.Unmarshal(call(t, c, "muxai.models", map[string]string{"id": id.ID}), &listed)
	if len(listed.Models) != 2 || listed.Models[1].Name != "Plan B" || listed.Current != "gpt-plan-a" {
		t.Fatalf("chatgpt models = %+v", listed)
	}
	call(t, c, "muxai.set_model", map[string]string{"id": id.ID, "model": "gpt-plan-b"})
	_ = json.Unmarshal(call(t, c, "muxai.models", map[string]string{"id": id.ID}), &listed)
	if listed.Current != "gpt-plan-b" {
		t.Fatalf("current after set_model = %+v", listed)
	}
	// The saved model is what a turn sends.
	ps, sel := c.muxAIProviders()
	if m, err := c.muxAIModel(c.ctx, &ps[0]); err != nil || m != "gpt-plan-b" || sel.Model != "gpt-plan-b" {
		t.Fatalf("turn model %q %v %+v", m, err, sel)
	}

	fake.modelsErr = &chatgptauth.ProviderError{Op: "models", Status: 403, Message: "Your plan cannot list models."}
	if msg := muxAICallErr(t, c, "muxai.models", map[string]string{"id": id.ID}); !strings.Contains(msg, "Your plan cannot list models.") {
		t.Fatalf("chatgpt error %q", msg)
	}
	if msg := muxAICallErr(t, c, "muxai.models", map[string]string{"id": "muxai:missing"}); !strings.Contains(msg, "no such") {
		t.Fatalf("missing account %q", msg)
	}
}
