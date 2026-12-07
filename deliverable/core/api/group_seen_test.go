package api

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/id"

	"most/core/localmx"
	"most/core/store"
)

func TestGroupSeenTracksExactReadersAcrossMergedSources(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := c.ctx
	const network = "whatsapp"
	mx := localmx.New(network, network, c.Store, c.blobs, (*sink)(c), zerolog.Nop())
	rooms := make([]id.RoomID, 2)
	groups := make([]int64, 2)
	accounts := make([]string, 2)
	for i, login := range []networkid.UserLoginID{"login-one", "login-two"} {
		rooms[i] = localmx.RoomIDFor(network, networkid.PortalKey{ID: "12345@g.us", Receiver: login})
		accounts[i] = localmx.AccountID(network, login)
		if err := c.Store.UpsertAccount(ctx, &store.Account{ID: accounts[i], Network: network, LoginID: string(login), Kind: "chat"}); err != nil {
			t.Fatal(err)
		}
		var err error
		if groups[i], _, err = c.Store.EnsureConversation(ctx, rooms[i].String(), accounts[i], "group"); err != nil {
			t.Fatal(err)
		}
	}
	setMembership := func(room id.RoomID, member id.UserID, state string) {
		t.Helper()
		raw, _ := json.Marshal(map[string]string{"membership": state, "displayname": "Example Reader"})
		if err := c.Store.PutState(ctx, &store.StateEvent{RoomID: room.String(), StateKey: member.String(),
			Type: "m.room.member", Content: raw}); err != nil {
			t.Fatal(err)
		}
	}

	alice, bob, stranger := mx.GhostIntent("alice"), mx.GhostIntent("bob"), mx.GhostIntent("stranger")
	if err := alice.SetDisplayName(ctx, "Alice"); err != nil {
		t.Fatal(err)
	}
	if err := bob.SetDisplayName(ctx, "Bob"); err != nil {
		t.Fatal(err)
	}
	if err := stranger.SetDisplayName(ctx, "Stranger"); err != nil {
		t.Fatal(err)
	}
	for _, room := range rooms {
		setMembership(room, localmx.OwnerMXID, "join")
		setMembership(room, alice.GetMXID(), "join")
		setMembership(room, bob.GetMXID(), "join")
	}
	setMembership(rooms[0], stranger.GetMXID(), "invite")
	makeMessage := func(group int, target string, stamp int64) *store.Item {
		t.Helper()
		row := &store.Item{NativeID: target, ConversationID: groups[group], AccountID: accounts[group], Kind: "message", TS: stamp, FromMe: true}
		if _, err := c.Store.InsertItem(ctx, row, false); err != nil {
			t.Fatal(err)
		}
		return row
	}
	older := makeMessage(0, "$older", 100)
	newer := makeMessage(0, "$newer", 100)
	outside := makeMessage(1, "$outside", 110)
	markTime := time.UnixMilli(900)
	read := func(ghost interface {
		MarkRead(ctx context.Context, room id.RoomID, event id.EventID, ts time.Time) error
	}, room id.RoomID, event string) {
		t.Helper()
		if err := ghost.MarkRead(ctx, room, id.EventID(event), markTime); err != nil {
			t.Fatal(err)
		}
	}
	read(alice, rooms[0], older.NativeID)
	read(bob, rooms[0], newer.NativeID)
	read(alice, rooms[1], outside.NativeID)
	read(stranger, rooms[0], older.NativeID)
	read(alice, rooms[0], outside.NativeID)

	if _, err := c.Store.DB.ExecContext(ctx, "UPDATE most_conversation SET thread_group_id = ? WHERE id IN (?, ?)", groups[0], groups[0], groups[1]); err != nil {
		t.Fatal(err)
	}
	positions := func(params map[string]any) []store.GroupReadPosition {
		t.Helper()
		params["conversation_id"] = groups[0]
		var out []store.GroupReadPosition
		if err := json.Unmarshal(call(t, c, "group.seen", params), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	if got := positions(map[string]any{}); len(got) != 3 ||
		got[0].ItemID != older.ID || got[1].ItemID != newer.ID || got[2].ItemID != outside.ID {
		t.Fatalf("distinct native room and message positions were lost: %+v", got)
	}
	if got := positions(map[string]any{"exact": true}); len(got) != 2 {
		t.Fatalf("exact channel returned a merged sibling's readers: %+v", got)
	}
	work, err := c.Store.CreateProfile(ctx, "Work", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Store.SetAccountMember(ctx, work.ID, accounts[1], true); err != nil {
		t.Fatal(err)
	}
	if got := positions(map[string]any{"profile_id": work.ID}); len(got) != 1 || got[0].ItemID != outside.ID {
		t.Fatalf("unscoped rows escaped the active profile: %+v", got)
	}
	if got := positions(map[string]any{"account_ids": []string{accounts[1]}}); len(got) != 1 || got[0].ItemID != outside.ID {
		t.Fatalf("unscoped rows escaped the account filter: %+v", got)
	}

	read(alice, rooms[0], newer.NativeID)
	read(alice, rooms[0], older.NativeID)
	if got := positions(map[string]any{"exact": true}); len(got) != 2 || got[0].ItemID != newer.ID || got[1].ItemID != newer.ID {
		t.Fatalf("read marker failed to advance monotonically over a tied timestamp: %+v", got)
	}
	setMembership(rooms[0], bob.GetMXID(), "leave")
	if got := positions(map[string]any{"exact": true}); len(got) != 1 {
		t.Fatalf("departed reader remained visible: %+v", got)
	}
	if err := c.Store.DeleteItemForMe(ctx, newer.NativeID); err != nil {
		t.Fatal(err)
	}
	read(alice, rooms[0], older.NativeID)
	if got := positions(map[string]any{"exact": true}); len(got) != 0 {
		t.Fatalf("deleting a message moved the read marker to an older message: %+v", got)
	}
	if err := c.Store.DeleteAccountData(ctx, accounts[0]); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := c.Store.DB.QueryRowContext(ctx, "SELECT count(*) FROM most_group_read_position").Scan(&count); err != nil || count != 1 {
		t.Fatalf("removed account's read positions did not cascade: %d, %v", count, err)
	}
}
