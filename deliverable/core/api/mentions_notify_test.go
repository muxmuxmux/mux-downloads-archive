package api

import (
	"context"
	"encoding/json"
	"testing"

	"most/core/localmx"
	"most/core/store"
)

// TestMentionNotifiesThroughChatMute: a message that mentions the user notifies in a muted chat;
// a muted account still silences it, and the hub row carries an unread mention (chat-networks.md
// "Mentions", views.md "Hub list").
func TestMentionNotifiesThroughChatMute(t *testing.T) {
	if store.OwnerMXID != localmx.OwnerMXID.String() {
		t.Fatalf("store.OwnerMXID %q differs from localmx.OwnerMXID %q", store.OwnerMXID, localmx.OwnerMXID)
	}
	ctx := context.Background()
	c, events := newBareCore(t)
	st := c.Store
	_ = st.UpsertAccount(ctx, &store.Account{ID: "slack:1", Kind: "chat", Network: "slack", LoginID: "1"})
	conv, _, err := st.EnsureConversation(ctx, "!channel:most.local", "slack:1", "group")
	if err != nil {
		t.Fatal(err)
	}
	_ = st.SetConversationMuted(ctx, conv, true)
	mention, _ := json.Marshal(map[string]any{"msgtype": "m.text", "body": "@Alice hi",
		"m.mentions": map[string]any{"user_ids": []string{store.OwnerMXID}}})
	room, _ := json.Marshal(map[string]any{"msgtype": "m.text", "body": "@here hi",
		"m.mentions": map[string]any{"room": true, "user_ids": []string{"@slack_bob:most.local"}}})
	for i, payload := range [][]byte{room, mention} {
		it := &store.Item{ConversationID: conv, AccountID: "slack:1", Kind: "message", NativeID: []string{"$room", "$mention"}[i],
			TS: int64(100 + i), Summary: "hi", Payload: payload}
		if _, err := st.InsertItem(ctx, it, true); err != nil {
			t.Fatal(err)
		}
		full, err := st.GetItem(ctx, it.ID)
		if err != nil {
			t.Fatal(err)
		}
		(*sink)(c).ItemAdded(ctx, full, true)
	}
	var got []bool
	for _, evt := range events() {
		if evt["type"] == "item.added" {
			got = append(got, evt["notify"] == true)
		}
	}
	if len(got) != 2 || got[0] || !got[1] {
		t.Fatalf("notify for [room mention, user mention] in a muted chat = %v, want [false true]", got)
	}

	// A newer muted chat without a mention stays behind the mentioned one.
	quiet, _, err := st.EnsureConversation(ctx, "!quiet:most.local", "slack:1", "group")
	if err != nil {
		t.Fatal(err)
	}
	_ = st.SetConversationMuted(ctx, quiet, true)
	if _, err := st.InsertItem(ctx, &store.Item{ConversationID: quiet, AccountID: "slack:1", Kind: "message", NativeID: "$quiet",
		TS: 500, Summary: "later", Payload: room}, true); err != nil {
		t.Fatal(err)
	}
	all, err := st.ListThreads(ctx, store.HubFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 || all[0].ConversationID != conv || all[1].ConversationID != quiet {
		t.Fatalf("a muted row with an unread mention must sort before other muted rows: %+v", all)
	}

	threads, err := st.ListThreads(ctx, store.HubFilter{MentionsOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(threads) != 1 || !threads[0].UnreadMention || !threads[0].Muted {
		t.Fatalf("mentions filter = %+v, want the muted row with an unread mention", threads)
	}
	if err := st.MarkConversationRead(ctx, conv); err != nil {
		t.Fatal(err)
	}
	if threads, _ = st.ListThreads(ctx, store.HubFilter{MentionsOnly: true}); len(threads) != 0 {
		t.Fatalf("a read mention still listed: %+v", threads)
	}
}
