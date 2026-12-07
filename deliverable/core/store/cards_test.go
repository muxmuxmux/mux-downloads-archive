package store

import (
	"context"
	"testing"
)

// TestRefreshCardSummaries: a Meta card stored as "Photo" gets its card text, and nothing else moves.
func TestRefreshCardSummaries(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	_ = s.UpsertAccount(ctx, &Account{ID: "messenger:1", Kind: "chat", Network: "messenger"})
	conv, _, _ := s.EnsureConversation(ctx, "!m:most.local", "messenger:1", "group")
	for _, it := range []*Item{
		{NativeID: "$card", Summary: "Photo", EventType: "m.room.message",
			Payload: []byte(`{"msgtype":"m.image","body":"x","com.beeper.meta.full_post_title":"Saber offered you CA$250"}`)},
		{NativeID: "$plain", Summary: "hi", EventType: "m.room.message", Payload: []byte(`{"msgtype":"m.text","body":"hi"}`)},
	} {
		it.AccountID, it.ConversationID, it.Kind, it.TS = "messenger:1", conv, "message", 1000
		if _, err := s.InsertItem(ctx, it, false); err != nil {
			t.Fatal(err)
		}
	}
	n, err := s.RefreshCardSummaries(ctx, func(string, []byte) (string, bool) { return "Saber offered you CA$250", true })
	if err != nil || n != 1 {
		t.Fatalf("refreshed %d, %v", n, err)
	}
	if it, _ := s.ItemByNativeID(ctx, "$card"); it.Summary != "Saber offered you CA$250" {
		t.Fatalf("card summary = %q", it.Summary)
	}
	if hits, _ := s.Search(ctx, "offered", 5); len(hits) == 0 {
		t.Fatal("refreshed card is not searchable")
	}
	if it, _ := s.ItemByNativeID(ctx, "$plain"); it.Summary != "hi" {
		t.Fatalf("plain message changed to %q", it.Summary)
	}
}
