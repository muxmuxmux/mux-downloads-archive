package store

import (
	"context"
	"encoding/json"
	"testing"
)

func TestScopedPersonTimelineLoadsQuotedMessages(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	const account = "telegram:fixture"
	if err := s.UpsertAccount(ctx, &Account{ID: account, Network: "telegram", Kind: "chat"}); err != nil {
		t.Fatal(err)
	}
	const personID = int64(7)
	if _, err := s.DB.ExecContext(ctx, "INSERT INTO most_person (id, display_name) VALUES (7, 'Fixture')"); err != nil {
		t.Fatal(err)
	}
	room, _, err := s.EnsureConversation(ctx, "!fixture:most.local", account, "dm")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.BindPersonMultiSendConversation(ctx, room, personID, account, "dm"); err != nil {
		t.Fatal(err)
	}
	for _, item := range []*Item{
		{NativeID: "$quoted", TS: 100, Summary: "Original text"},
		{NativeID: "$reply", TS: 200, Summary: "Response",
			Payload: json.RawMessage(`{"m.relates_to":{"m.in_reply_to":{"event_id":"$quoted"}}}`)},
	} {
		item.Kind, item.AccountID, item.ConversationID = "message", account, room
		if _, err := s.InsertItem(ctx, item, false); err != nil {
			t.Fatal(err)
		}
	}
	page, err := s.ScopedPersonTimeline(ctx, personID, GlobalProfile, TimelineQuery{})
	if err != nil || len(page) != 2 {
		t.Fatalf("timeline length = %d, err = %v", len(page), err)
	}
	reply := page[1].Item.Reply
	if reply == nil || !reply.Found || reply.NativeID != "$quoted" || reply.Summary != "Original text" {
		t.Fatalf("quoted message = %+v", reply)
	}
}
