package api

import (
	"context"
	"encoding/json"
	"testing"

	"most/core/store"
)

// TestOutboundInFlightReportsThisProcessSends covers apps.md "Direct Android updates": a send this
// process started counts until its outcome is recorded.
func TestOutboundInFlightReportsThisProcessSends(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := context.Background()
	read := func() int {
		t.Helper()
		var out struct {
			Sends int `json:"sends"`
		}
		if err := json.Unmarshal(call(t, c, "outbound.in_flight", map[string]any{}), &out); err != nil {
			t.Fatal(err)
		}
		return out.Sends
	}
	if n := read(); n != 0 {
		t.Fatalf("idle Core: %d in flight", n)
	}
	acc := &store.Account{ID: "slack:fixture", Kind: "chat", Network: "slack"}
	if err := c.Store.UpsertAccount(ctx, acc); err != nil {
		t.Fatal(err)
	}
	conv, _, err := c.Store.EnsureConversation(ctx, "fixture", acc.ID, "dm")
	if err != nil {
		t.Fatal(err)
	}
	it := &store.Item{AccountID: acc.ID, ConversationID: conv, Kind: "message", NativeID: "$send",
		FromMe: true, TS: c.startedAt.UnixMilli() + 1, Summary: "See you at noon", SendStatus: "pending"}
	if _, err = c.Store.InsertItem(ctx, it, false); err != nil {
		t.Fatal(err)
	}
	if n := read(); n != 1 {
		t.Fatalf("pending send: %d in flight, want 1", n)
	}
	if _, err = c.Store.SetItemSendStatus(ctx, "$send", "uncertain", ""); err != nil {
		t.Fatal(err)
	}
	if n := read(); n != 0 {
		t.Fatalf("settled uncertain send: %d in flight, want 0", n)
	}
}
