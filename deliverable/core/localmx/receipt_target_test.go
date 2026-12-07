package localmx

import (
	"context"
	"testing"
	"time"

	"maunium.net/go/mautrix/bridgev2/networkid"

	"most/core/store"
)

// TestPeerReceiptReadsUpToTarget: a read receipt marks the user's own messages up to its target
// message as read, not those sent after it before the receipt's time (chat-networks.md "Read
// receipts from other people"). Without a stored target, the receipt's time is used.
func TestPeerReceiptReadsUpToTarget(t *testing.T) {
	ctx := context.Background()
	c, _ := newTestConnector(t)
	login := networkid.UserLoginID("login-one")
	room := RoomIDFor("whatsapp", networkid.PortalKey{ID: "16135550101@s.whatsapp.net", Receiver: login})
	account := AccountID("whatsapp", login)
	if err := c.Store.UpsertAccount(ctx, &store.Account{ID: account, Network: "whatsapp", LoginID: string(login), Kind: "chat"}); err != nil {
		t.Fatal(err)
	}
	conv, _, err := c.Store.EnsureConversation(ctx, room.String(), account, "dm")
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range []*store.Item{
		{NativeID: "$first", TS: 100},
		{NativeID: "$second", TS: 500},
		{NativeID: "$third", TS: 1000},
	} {
		it.ConversationID, it.AccountID, it.Kind, it.FromMe, it.SendStatus = conv, account, "message", true, "sent"
		if _, err := c.Store.InsertItem(ctx, it, false); err != nil {
			t.Fatal(err)
		}
	}
	status := func(native string) string {
		it, err := c.Store.ItemByNativeID(ctx, native)
		if err != nil || it == nil {
			t.Fatal(native, err)
		}
		return it.SendStatus
	}
	alice := c.GhostIntent("16135550101")
	if err := alice.MarkRead(ctx, room, "$first", time.UnixMilli(700)); err != nil {
		t.Fatal(err)
	}
	if status("$first") != "read" || status("$second") != "sent" {
		t.Fatalf("after target receipt: first %q, second %q", status("$first"), status("$second"))
	}
	if err := alice.MarkRead(ctx, room, "$unknown", time.UnixMilli(700)); err != nil {
		t.Fatal(err)
	}
	if status("$second") != "read" || status("$third") != "sent" {
		t.Fatalf("after untargeted receipt: second %q, third %q", status("$second"), status("$third"))
	}
}
