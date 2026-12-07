package store

import (
	"context"
	"encoding/json"
	"testing"
)

// An image reaction keeps its key and gains the bridge's shortcode; a text reaction has none
// (chat-networks.md "Chat customizations").
func TestImageReactionCarriesItsShortcode(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	const acct = "slack:fixture"
	if err := s.UpsertAccount(ctx, &Account{ID: acct, Kind: "chat", Network: "slack"}); err != nil {
		t.Fatal(err)
	}
	room, _, err := s.EnsureConversation(ctx, "!emoji:most.local", acct, "group")
	if err != nil {
		t.Fatal(err)
	}
	put := func(it *Item) {
		t.Helper()
		it.ConversationID, it.AccountID, it.Kind = room, acct, "message"
		if inserted, err := s.InsertItem(ctx, it, false); !inserted || err != nil {
			t.Fatalf("insert fixture: %t, %v", inserted, err)
		}
	}
	const key = "mxc://most.local/0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	put(&Item{NativeID: "$msg", EventType: "m.room.message", TS: 100, Summary: "hello", Payload: json.RawMessage(`{"msgtype":"m.text","body":"hello"}`)})
	put(&Item{NativeID: "$r1", EventType: "m.reaction", TS: 200, RelatesTo: "$msg", RelationType: "reaction", Summary: key,
		Payload: json.RawMessage(`{"m.relates_to":{"rel_type":"m.annotation","event_id":"$msg","key":"` + key + `"},"com.beeper.reaction.shortcode":":party:"}`)})
	put(&Item{NativeID: "$r2", EventType: "m.reaction", TS: 201, RelatesTo: "$msg", RelationType: "reaction", Summary: key})
	put(&Item{NativeID: "$r3", EventType: "m.reaction", TS: 202, RelatesTo: "$msg", RelationType: "reaction", Summary: "👍",
		Payload: json.RawMessage(`{"com.beeper.reaction.shortcode":":+1:"}`)})
	page, err := s.ChannelTimeline(ctx, room, TimelineQuery{})
	if err != nil || len(page) != 1 {
		t.Fatalf("timeline length = %d, error = %v", len(page), err)
	}
	r := page[0].Reactions
	if len(r) != 2 || r[0].Key != key || r[0].Count != 2 || r[0].Shortcode != ":party:" || r[1].Key != "👍" || r[1].Shortcode != "" {
		t.Fatalf("reactions: %+v", r)
	}
}
