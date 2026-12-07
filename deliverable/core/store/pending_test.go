package store

import (
	"context"
	"encoding/json"
	"testing"
)

// TestPendingPlaceholder: a pending WhatsApp placeholder adds no unread, activity or preview; resolving
// it turns it into a message in place and bumps the conversation as a new message would
// (chat-networks.md "WhatsApp messages waiting for decryption").
func TestPendingPlaceholder(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	_ = s.UpsertAccount(ctx, &Account{ID: "whatsapp:1", Kind: "chat", Network: "whatsapp"})
	conv, _, _ := s.EnsureConversation(ctx, "!g:most.local", "whatsapp:1", "group")
	insert := func(nativeID, kind, summary string, ts int64) {
		t.Helper()
		if _, err := s.InsertItem(ctx, &Item{AccountID: "whatsapp:1", ConversationID: conv, Kind: kind, NativeID: nativeID,
			EventType: "m.room.message", TS: ts, Summary: summary, Payload: json.RawMessage(`{"msgtype":"m.notice","body":"x","fi.mau.whatsapp.undecryptable":true}`)}, true); err != nil {
			t.Fatal(err)
		}
	}
	insert("$old", "message", "hello", 1000)
	insert("$p", KindPending, "Waiting for this message from WhatsApp", 2000)
	c, _ := s.GetConversation(ctx, conv)
	if c.UnreadCount != 1 || c.LastActivityTS != 1000 || c.Preview != "hello" {
		t.Fatalf("pending moved the conversation: unread %d, activity %d, preview %q", c.UnreadCount, c.LastActivityTS, c.Preview)
	}
	if n, _ := s.IncomingFrom(ctx, conv, 0, 0); n != 1 {
		t.Fatalf("incoming count includes the placeholder: %d", n)
	}
	if err := s.RefreshConversationActivity(ctx, conv); err != nil {
		t.Fatal(err)
	}
	if c, _ = s.GetConversation(ctx, conv); c.LastActivityTS != 1000 {
		t.Fatalf("refreshed activity counts the placeholder: %d", c.LastActivityTS)
	}

	if it, err := s.ResolvePending(ctx, "$old", "message", "m.room.message", "x", nil, "", true); err != nil || it != nil {
		t.Fatalf("resolved a message that was not pending: %v, %v", it, err)
	}
	it, err := s.ResolvePending(ctx, "$p", "message", "m.room.message", "the real one", json.RawMessage(`{"msgtype":"m.text","body":"the real one"}`), "", true)
	if err != nil || it == nil || it.Kind != "message" || it.Summary != "the real one" || it.TS != 2000 || string(it.Payload) != `{"msgtype":"m.text","body":"the real one"}` {
		t.Fatalf("resolved = %+v, %v", it, err)
	}
	c, _ = s.GetConversation(ctx, conv)
	if c.UnreadCount != 2 || c.LastActivityTS != 2000 || c.Preview != "the real one" {
		t.Fatalf("resolved message did not bump: unread %d, activity %d, preview %q", c.UnreadCount, c.LastActivityTS, c.Preview)
	}
	if again, _ := s.ResolvePending(ctx, "$p", "message", "m.room.message", "twice", nil, "", true); again != nil {
		t.Fatal("resolved twice")
	}
	if hits, _ := s.Search(ctx, "real", 5); len(hits) == 0 {
		t.Fatal("resolved message is not searchable")
	}
}

// TestQuietEdit: an edit marked com.beeper.dont_render_edited replaces the text without "edited".
func TestQuietEdit(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	_ = s.UpsertAccount(ctx, &Account{ID: "whatsapp:1", Kind: "chat", Network: "whatsapp"})
	conv, _, _ := s.EnsureConversation(ctx, "!g:most.local", "whatsapp:1", "group")
	for _, it := range []*Item{
		{NativeID: "$a", Summary: "a", Payload: json.RawMessage(`{"msgtype":"m.text","body":"a"}`)},
		{NativeID: "$b", Summary: "b", Payload: json.RawMessage(`{"msgtype":"m.text","body":"b"}`), TS: 1},
		{NativeID: "$ea", Summary: "a2", RelatesTo: "$a", RelationType: "edit", TS: 2,
			Payload: json.RawMessage(`{"m.relates_to":{"rel_type":"m.replace","event_id":"$a"},"com.beeper.dont_render_edited":true}`)},
		{NativeID: "$eb", Summary: "b2", RelatesTo: "$b", RelationType: "edit", TS: 2,
			Payload: json.RawMessage(`{"m.relates_to":{"rel_type":"m.replace","event_id":"$b"}}`)},
	} {
		it.AccountID, it.ConversationID, it.Kind, it.EventType = "whatsapp:1", conv, "message", "m.room.message"
		if _, err := s.InsertItem(ctx, it, false); err != nil {
			t.Fatal(err)
		}
	}
	items, err := s.ListItems(ctx, conv, 0, 10)
	if err != nil || len(items) != 2 {
		t.Fatalf("items = %v, %v", items, err)
	}
	for _, it := range items {
		switch it.NativeID {
		case "$a":
			if it.Summary != "a2" || it.Edited {
				t.Fatalf("quiet edit = %q edited %v", it.Summary, it.Edited)
			}
		case "$b":
			if it.Summary != "b2" || !it.Edited {
				t.Fatalf("edit = %q edited %v", it.Summary, it.Edited)
			}
		}
	}
}

// TestRefreshPlaceholders: placeholders stored as plain messages get their kind and text.
func TestRefreshPlaceholders(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	_ = s.UpsertAccount(ctx, &Account{ID: "whatsapp:1", Kind: "chat", Network: "whatsapp"})
	conv, _, _ := s.EnsureConversation(ctx, "!g:most.local", "whatsapp:1", "group")
	for _, it := range []*Item{
		{NativeID: "$p", Summary: "Decrypting message from WhatsApp failed", Payload: json.RawMessage(`{"msgtype":"m.notice","body":"Decrypting…","fi.mau.whatsapp.undecryptable":true}`)},
		{NativeID: "$plain", Summary: "hi", Payload: json.RawMessage(`{"msgtype":"m.text","body":"hi"}`)},
	} {
		it.AccountID, it.ConversationID, it.Kind, it.EventType, it.TS = "whatsapp:1", conv, "message", "m.room.message", 1000
		if _, err := s.InsertItem(ctx, it, false); err != nil {
			t.Fatal(err)
		}
	}
	n, err := s.RefreshPlaceholders(ctx, func(string, []byte) (string, string, bool) {
		return KindPending, "Waiting for this message from WhatsApp", true
	})
	if err != nil || n != 1 {
		t.Fatalf("refreshed %d, %v", n, err)
	}
	if it, _ := s.ItemByNativeID(ctx, "$p"); it.Kind != KindPending || it.Summary != "Waiting for this message from WhatsApp" {
		t.Fatalf("placeholder = %q %q", it.Kind, it.Summary)
	}
	if it, _ := s.ItemByNativeID(ctx, "$plain"); it.Kind != "message" || it.Summary != "hi" {
		t.Fatalf("plain message changed to %q %q", it.Kind, it.Summary)
	}
}
