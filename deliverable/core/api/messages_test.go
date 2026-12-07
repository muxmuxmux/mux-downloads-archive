package api

import (
	"context"
	"strconv"
	"testing"

	"most/core/store"
)

// TestLinkPreviewFetching: off by default; when on, only in non-Incognito chats (chat-networks.md
// "Link previews").
func TestLinkPreviewFetching(t *testing.T) {
	ctx := context.Background()
	c, _ := newBareCore(t)
	_ = c.Store.UpsertAccount(ctx, &store.Account{ID: "telegram:1", Kind: "chat", Network: "telegram"})
	conv, _, _ := c.Store.EnsureConversation(ctx, "!t:most.local", "telegram:1", "dm")
	may := func() bool {
		f, _ := c.features(conv)
		return f.FetchLinkPreviews
	}
	if may() {
		t.Fatal("fetching is on by default")
	}
	if _, _, err := c.handleReceipts("settings.set_privacy", []byte(`{"link_previews":true}`)); err != nil {
		t.Fatal(err)
	}
	if !may() {
		t.Fatal("fetching not allowed in a Normal chat")
	}
	if _, _, err := c.handleReceipts("settings.set_privacy", []byte(`{"incognito":true}`)); err != nil {
		t.Fatal(err)
	}
	if may() {
		t.Fatal("fetching allowed in an Incognito chat")
	}
}

// TestMarkUnreadFrom: the unread count is the messages from others from the chosen one on, the start
// is kept, and opening in Incognito clears both locally (views.md "Message actions").
func TestMarkUnreadFrom(t *testing.T) {
	ctx := context.Background()
	c, _ := newBareCore(t)
	st := c.Store
	_ = st.UpsertAccount(ctx, &store.Account{ID: "messenger:1", Kind: "chat", Network: "messenger"})
	conv, _, _ := st.EnsureConversation(ctx, "!m:most.local", "messenger:1", "dm")
	for _, it := range []*store.Item{
		{NativeID: "$a", TS: 1000}, {NativeID: "$b", TS: 2000}, {NativeID: "$mine", TS: 2500, FromMe: true}, {NativeID: "$c", TS: 3000},
	} {
		it.AccountID, it.ConversationID, it.Kind, it.Summary = "messenger:1", conv, "message", "x"
		if _, err := st.InsertItem(ctx, it, false); err != nil {
			t.Fatal(err)
		}
	}
	res, ok, err := c.handleChatActions("channel.mark_unread_from", []byte(`{"conversation_id":`+strconv.FormatInt(conv, 10)+`,"native_id":"$b"}`))
	if !ok || err != nil {
		t.Fatalf("mark_unread_from: %v %v", ok, err)
	}
	if got := res.(map[string]any)["unread_count"]; got != 2 {
		t.Fatalf("unread count %v, want 2 ($b and $c)", got)
	}
	if f, _ := c.features(conv); f.UnreadFrom != "$b" {
		t.Fatalf("unread start %q", f.UnreadFrom)
	}
	_, _, _ = c.handleReceipts("settings.set_privacy", []byte(`{"incognito":true}`))
	_ = c.markRead(conv, true)
	cv, _ := st.GetConversation(ctx, conv)
	if f, _ := c.features(conv); f.UnreadFrom != "" || cv.UnreadCount != 0 {
		t.Fatalf("Mark as read left %q, %d unread", f.UnreadFrom, cv.UnreadCount)
	}
}
