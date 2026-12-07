package store

import (
	"context"
	"testing"
)

// The hub's unread mentions are cached per conversation while its unread count and last activity
// hold; a new message or a read changes the answer at once.
func TestUnreadMentionsFollowNewMessagesAndReads(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	if err := s.UpsertAccount(ctx, &Account{ID: "telegram:1", Kind: "chat", Network: "telegram"}); err != nil {
		t.Fatal(err)
	}
	group, _, err := s.EnsureConversation(ctx, "!group:most.local", "telegram:1", "group")
	if err != nil {
		t.Fatal(err)
	}
	add := func(id string, ts int64, payload string) {
		t.Helper()
		it := &Item{AccountID: "telegram:1", ConversationID: group, Kind: "message", NativeID: id, EventType: "m.room.message",
			TS: ts, Summary: "Hi", Payload: []byte(payload)}
		if ok, err := s.InsertItem(ctx, it, true); err != nil || !ok {
			t.Fatalf("insert %s: %v %v", id, ok, err)
		}
	}
	mentions := func() bool {
		t.Helper()
		m, err := s.UnreadMentions(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return m[group]
	}
	add("$1", 1_000, `{"body":"Hi all"}`)
	if mentions() || mentions() {
		t.Fatal("a message without a mention counts")
	}
	add("$2", 2_000, `{"body":"Alice?","m.mentions":{"user_ids":["`+OwnerMXID+`"]}}`)
	if !mentions() || !mentions() {
		t.Fatal("a new mention is not seen, or not kept")
	}
	if err := s.MarkConversationRead(ctx, group); err != nil {
		t.Fatal(err)
	}
	if mentions() {
		t.Fatal("a read conversation keeps its mention")
	}
	add("$3", 3_000, `{"body":"Later"}`)
	if mentions() {
		t.Fatal("the mention read earlier counts again")
	}
	// A Reader over the same file shares the cache and answers the same.
	if m, err := s.Reader(s.DB).UnreadMentions(ctx); err != nil || m[group] {
		t.Fatalf("reader: %v %v", m, err)
	}
}
