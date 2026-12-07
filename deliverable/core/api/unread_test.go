package api

import (
	"testing"

	"most/core/store"
)

func TestExplicitUnreadIgnoresDelayedProviderReads(t *testing.T) {
	for _, kind := range []string{"dm", "group", "email_thread"} {
		t.Run(kind, func(t *testing.T) {
			c, _ := newBareCore(t)
			ctx, st := c.ctx, c.Store
			const account = "fixture"
			if err := st.UpsertAccount(ctx, &store.Account{ID: account, Network: "matrix"}); err != nil {
				t.Fatal(err)
			}
			id, _, err := st.EnsureConversation(ctx, "!fixture:most.local", account, kind)
			if err != nil {
				t.Fatal(err)
			}
			const anchor = "$example"
			if _, err = st.InsertItem(ctx, &store.Item{AccountID: account, ConversationID: id, NativeID: anchor, Kind: "message", TS: 1}, false); err != nil {
				t.Fatal(err)
			}
			if _, err = c.markUnreadFrom(id, anchor); err != nil {
				t.Fatal(err)
			}
			if err = st.MarkConversationRead(ctx, id); err != nil {
				t.Fatal(err)
			}
			if err = st.SetConversationUnread(ctx, id, false); err != nil {
				t.Fatal(err)
			}
			if _, err = st.InsertItem(ctx, &store.Item{AccountID: account, ConversationID: id, NativeID: "$late", Kind: "message", TS: 2, FromMe: true}, false); err != nil {
				t.Fatal(err)
			}
			if err = st.SetConversationUnreadCount(ctx, id, 0); err != nil {
				t.Fatal(err)
			}
			cv, err := st.GetConversation(ctx, id)
			if err != nil || cv.UnreadCount != 1 || c.unreadFrom(id) != anchor {
				t.Fatalf("provider erased the explicit mark: %v", err)
			}
			if err = c.markRead(id, true); err != nil {
				t.Fatal(err)
			}
			cv, err = st.GetConversation(ctx, id)
			if err != nil || cv.UnreadCount != 0 || c.unreadFrom(id) != "" {
				t.Fatalf("legitimate reopen didn't clear the mark: %v", err)
			}
		})
	}
}
