package api

import (
	"context"
	"testing"

	"most/core/store"
)

// TestSinkNotifyPolicy: only the user's mute silences a chat; a network-side archive flag on a chat
// does not, while an email thread out of the Inbox stays silent (chat-networks.md "Notifications").
func TestSinkNotifyPolicy(t *testing.T) {
	ctx := context.Background()
	c, events := newBareCore(t)
	st := c.Store
	_ = st.UpsertAccount(ctx, &store.Account{ID: "messenger:1", Kind: "chat", Network: "messenger"})
	_ = st.UpsertAccount(ctx, &store.Account{ID: "gmail:1", Kind: "email", Network: "gmail"})
	conv := func(native, account, kind string) int64 {
		id, _, err := st.EnsureConversation(ctx, native, account, kind)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	market := conv("!market:most.local", "messenger:1", "group")
	muted := conv("!muted:most.local", "messenger:1", "dm")
	mail := conv("<thread@mail>", "gmail:1", "email_thread")
	_ = st.SetConversationArchived(ctx, market, true)
	_ = st.SetConversationMuted(ctx, muted, true)
	_ = st.SetConversationArchived(ctx, mail, true)

	want := map[int64]bool{market: true, muted: false, mail: false}
	for convID := range want {
		(*sink)(c).ItemAdded(ctx, &store.Item{ConversationID: convID, NativeID: "$x"}, true)
	}
	got := map[int64]bool{}
	for _, evt := range events() {
		if evt["type"] == "item.added" {
			got[int64(evt["conversation_id"].(float64))] = evt["notify"] == true
		}
	}
	for convID, w := range want {
		if got[convID] != w {
			t.Errorf("conversation %d notify = %v, want %v", convID, got[convID], w)
		}
	}
}
