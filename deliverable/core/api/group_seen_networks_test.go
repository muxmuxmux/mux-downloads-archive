package api

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/id"

	"most/core/localmx"
	"most/core/store"
)

// TestGroupSeenCoversPerReaderNetworks: every network whose ghost receipts name one reader keeps
// that reader's position (chat-networks.md "Group reader avatars"); others do not.
func TestGroupSeenCoversPerReaderNetworks(t *testing.T) {
	for network, want := range map[string]int{
		"signal": 1, "telegram": 1, "messenger": 1, "instagram": 1, "gmessages": 1,
		"linkedin": 1, "x": 1, "line": 1, "googlechat": 1, "slack": 0, "discord": 0,
	} {
		t.Run(network, func(t *testing.T) {
			c, _ := newBareCore(t)
			ctx := c.ctx
			mx := localmx.New(network, network, c.Store, c.blobs, (*sink)(c), zerolog.Nop())
			login := networkid.UserLoginID("login-one")
			room := localmx.RoomIDFor(network, networkid.PortalKey{ID: "group-1", Receiver: login})
			account := localmx.AccountID(network, login)
			if err := c.Store.UpsertAccount(ctx, &store.Account{ID: account, Network: network, LoginID: string(login), Kind: "chat"}); err != nil {
				t.Fatal(err)
			}
			conv, _, err := c.Store.EnsureConversation(ctx, room.String(), account, "group")
			if err != nil {
				t.Fatal(err)
			}
			alice := mx.GhostIntent("alice")
			if err := alice.SetDisplayName(ctx, "Alice"); err != nil {
				t.Fatal(err)
			}
			for _, member := range []id.UserID{localmx.OwnerMXID, alice.GetMXID()} {
				raw, _ := json.Marshal(map[string]string{"membership": "join"})
				if err := c.Store.PutState(ctx, &store.StateEvent{RoomID: room.String(), StateKey: member.String(), Type: "m.room.member", Content: raw}); err != nil {
					t.Fatal(err)
				}
			}
			msg := &store.Item{NativeID: "$mine", ConversationID: conv, AccountID: account, Kind: "message", TS: 100, FromMe: true}
			if _, err := c.Store.InsertItem(ctx, msg, false); err != nil {
				t.Fatal(err)
			}
			if err := alice.MarkRead(ctx, room, "$mine", time.UnixMilli(900)); err != nil {
				t.Fatal(err)
			}
			var out []store.GroupReadPosition
			if err := json.Unmarshal(call(t, c, "group.seen", map[string]any{"conversation_id": conv}), &out); err != nil {
				t.Fatal(err)
			}
			if len(out) != want {
				t.Fatalf("got %d reader positions, want %d: %+v", len(out), want, out)
			}
		})
	}
}
