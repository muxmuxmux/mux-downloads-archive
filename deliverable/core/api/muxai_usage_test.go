package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"most/core/muxai"
)

// muxai.usage reports the mux chat's totals for the mux profile (core-api.md "muxai.usage").
func TestMuxAIUsageReportsTheChatTotals(t *testing.T) {
	c, _ := newBareCore(t)
	var got muxai.Stats
	if err := json.Unmarshal(call(t, c, "muxai.usage", nil), &got); err != nil {
		t.Fatal(err)
	}
	if got != (muxai.Stats{}) {
		t.Fatalf("a new chat %+v", got)
	}
	if id, _, err := c.Store.ConversationIDByNativeID(c.ctx, muxai.ConversationNativeID); err != nil || id != 0 {
		t.Fatalf("reading usage created a conversation: %d, %v", id, err)
	}
	h, err := c.muxAIHistory()
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	_ = h.Append(ctx, muxai.Item{ID: "u1", Kind: muxai.KindUser, Trust: muxai.TrustUserInstruction, Text: "Hi"})
	_ = h.Append(ctx, muxai.Item{ID: "a1", Kind: muxai.KindAssistant, Trust: muxai.TrustModelOutput, Text: "Hello",
		Usage: &muxai.Usage{InputTokens: 40, OutputTokens: 2}})
	raw := call(t, c, "muxai.usage", nil)
	var fields map[string]any
	_ = json.Unmarshal(raw, &fields)
	if fields["conversation_id"] != float64(h.ConvID) {
		t.Fatalf("the profile did not receive the existing chat: %s", raw)
	}
	for _, k := range []string{"replies", "model_calls", "input_tokens", "output_tokens", "total_tokens", "cached_tokens",
		"reasoning_tokens", "summaries", "last_summary_ts", "messages_after_summary"} {
		if _, ok := fields[k]; !ok {
			t.Fatalf("muxai.usage lacks %s: %s", k, raw)
		}
	}
	_ = json.Unmarshal(raw, &got)
	if got.Replies != 1 || got.InputTokens != 40 || got.OutputTokens != 2 || got.TotalTokens != 42 || got.MessagesAfterSummary != 2 {
		t.Fatalf("usage %+v", got)
	}
}

// Deleting the mux chat makes the next open a fresh chat that takes
// messages, instead of Core writing to the deleted conversation.
func TestMuxAIChatDeleteStartsAFreshChat(t *testing.T) {
	c, _ := newBareCore(t)
	script := &muxAIScript{replies: []func(http.ResponseWriter){sseText("m", "First."), sseText("m", "Second.")}}
	srv := httptest.NewServer(http.HandlerFunc(script.serve))
	defer srv.Close()
	call(t, c, "muxai.add_endpoint", map[string]string{"base_url": srv.URL + "/v1", "model": "m", "key": "sk-test"})
	var first struct {
		ConversationID int64 `json:"conversation_id"`
	}
	_ = json.Unmarshal(call(t, c, "muxai.open", nil), &first)
	call(t, c, "channel.send", map[string]any{"conversation_id": first.ConversationID, "text": "Hi", "profile_id": "everything"})
	until(t, "the first reply", func() bool {
		c.muxai.mu.Lock()
		running := c.muxai.running != nil
		c.muxai.mu.Unlock()
		return !running && len(muxAIItems(t, c)) == 2
	})
	call(t, c, "chat.delete", map[string]any{"conversation_id": first.ConversationID})
	var second struct {
		ConversationID int64 `json:"conversation_id"`
	}
	_ = json.Unmarshal(call(t, c, "muxai.open", nil), &second)
	if second.ConversationID == 0 {
		t.Fatal("no chat after the delete")
	}
	// SQLite may reuse the row ID; what matters is that the old messages are gone.
	if items := muxAIItems(t, c); len(items) != 0 {
		t.Fatalf("the deleted chat's messages are back: %d", len(items))
	}
	call(t, c, "channel.send", map[string]any{"conversation_id": second.ConversationID, "text": "Again", "profile_id": "everything"})
	until(t, "the reply in the fresh chat", func() bool {
		items := muxAIItems(t, c)
		return len(items) == 2 && items[0].Text == "Again" && items[1].Text == "Second."
	})
}
