package localmx

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"most/core/store"
)

// TestGuildChannels: a Discord guild channel starts muted on this device and carries its guild from
// the room's m.bridge state; a group DM does neither; the hub filters by guild (chat-networks.md
// "Discord", views.md "Channel rail").
func TestGuildChannels(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite3", "file:"+filepath.Join(t.TempDir(), "most.db")+"?_foreign_keys=on&_txlock=immediate&_busy_timeout=5000")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	st := store.New(db)
	if err = st.Upgrade(ctx); err != nil {
		t.Fatal(err)
	}
	blobs, err := NewBlobs(filepath.Join(t.TempDir(), "blobs"))
	if err != nil {
		t.Fatal(err)
	}
	c := New("discord", "discord", st, blobs, &recordingSink{}, zerolog.Nop())
	c.StartMuted = func(info *event.BridgeEventContent) bool {
		return info != nil && info.Network != nil && info.BeeperRoomTypeV2 == ""
	}
	ana := c.GhostIntent("100")
	room := func(key networkid.PortalKey, info *event.BridgeEventContent) (id.RoomID, int64) {
		t.Helper()
		empty := ""
		r, err := c.BotIntent().CreateRoom(ctx, &mautrix.ReqCreateRoom{
			BeeperLocalRoomID:    c.GenerateDeterministicRoomID(key),
			BeeperInitialMembers: []id.UserID{OwnerMXID, ana.GetMXID()},
			InitialState: []*event.Event{{Type: event.StateBridge, StateKey: &empty,
				Content: event.Content{Parsed: info}}},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = ana.SendMessage(ctx, r, event.EventMessage,
			&event.Content{Parsed: &event.MessageEventContent{MsgType: event.MsgText, Body: "hi"}},
			&bridgev2.MatrixSendExtra{Timestamp: time.Now(), MessageMeta: &database.Message{ID: networkid.MessageID("m" + string(key.ID))}}); err != nil {
			t.Fatal(err)
		}
		convID, _, err := st.ConversationIDByNativeID(ctx, string(r))
		if err != nil || convID == 0 {
			t.Fatalf("no conversation: %v", err)
		}
		return r, convID
	}
	_, channel := room(networkid.PortalKey{ID: "500", Receiver: "1"}, &event.BridgeEventContent{
		Network: &event.BridgeInfoSection{ID: "*42", DisplayName: "Rust"}, Channel: event.BridgeInfoSection{ID: "500"}})
	_, groupDM := room(networkid.PortalKey{ID: "600", Receiver: "1"}, &event.BridgeEventContent{
		Channel: event.BridgeInfoSection{ID: "600"}, BeeperRoomTypeV2: "group_dm"})

	ch, _ := st.GetConversation(ctx, channel)
	if !ch.Muted || ch.Kind != "group" || ch.Space != "*42" || ch.SpaceName != "Rust" {
		t.Errorf("guild channel = %+v", ch)
	}
	gd, _ := st.GetConversation(ctx, groupDM)
	if gd.Muted || gd.Space != "" || gd.SpaceName != "" {
		t.Errorf("group DM = %+v", gd)
	}

	threads, err := st.ListThreads(ctx, store.HubFilter{Spaces: []string{store.SpaceKey(ch.AccountID, "*42")}})
	if err != nil {
		t.Fatal(err)
	}
	if len(threads) != 1 || threads[0].ConversationID != channel || len(threads[0].Spaces) != 1 ||
		threads[0].Spaces[0] != (store.ThreadSpace{AccountID: ch.AccountID, ID: "*42", Name: "Rust"}) {
		t.Errorf("guild filter = %+v", threads)
	}
	all, err := st.ListThreads(ctx, store.HubFilter{})
	if err != nil || len(all) != 2 {
		t.Errorf("hub = %+v, %v", all, err)
	}
}
