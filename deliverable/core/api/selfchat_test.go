package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"slices"
	"testing"

	"maunium.net/go/mautrix/bridgev2/networkid"
	"most/core/localmx"
	"most/core/store"
)

func TestStoredSelfChatsJoinMeOnStartup(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := sql.Open("sqlite3-fk-wal", filepath.Join(dir, "most.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	s := store.New(db)
	if err = s.Upgrade(ctx); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`CREATE TABLE portal (bridge_id TEXT, id TEXT, receiver TEXT, mxid TEXT, parent_id TEXT,
			metadata TEXT, other_user_id TEXT, room_type TEXT, relay_login_id TEXT)`,
		`CREATE TABLE whatsmeow_device (jid TEXT, lid TEXT)`,
		`INSERT INTO whatsmeow_device VALUES ('16135550100:1@s.whatsapp.net', '905550100:1@lid')`,
	} {
		if _, err = db.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	routes := []struct{ network, login, portal string }{
		{"signal", "06341175-b1f4-4da3-b4a4-c234bdebc001", "06341175-b1f4-4da3-b4a4-c234bdebc001"},
		{"telegram", "1001", "user:1001"},
		{"whatsapp", "16135550100", "905550100@lid"},
	}
	conversations := make([]int64, 0, len(routes))
	for _, r := range routes {
		account := r.network + ":" + r.login
		room := localmx.RoomIDFor(r.network, networkid.PortalKey{ID: networkid.PortalID(r.portal), Receiver: networkid.UserLoginID(r.login)}).String()
		if err = s.UpsertAccount(ctx, &store.Account{ID: account, Kind: "chat", Network: r.network, BridgeID: r.network, LoginID: r.login}); err != nil {
			t.Fatal(err)
		}
		if _, _, err = s.EnsureIdentity(ctx, r.network, r.login, ""); err != nil {
			t.Fatal(err)
		}
		id, _, err := s.EnsureConversation(ctx, room, account, "dm")
		if err != nil {
			t.Fatal(err)
		}
		conversations = append(conversations, id)
		if _, err = db.ExecContext(ctx, `INSERT INTO portal (bridge_id, id, receiver, mxid, room_type) VALUES (?,?,?,?, 'dm')`,
			r.network, r.portal, r.login, room); err != nil {
			t.Fatal(err)
		}
		if _, err = s.InsertItem(ctx, &store.Item{AccountID: account, ConversationID: id, FromMe: true,
			Kind: "message", NativeID: "$" + r.network + "-note", TS: id, Summary: "Note"}, false); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = db.ExecContext(ctx, `UPDATE most_conversation SET thread_kind = 'standalone'`); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}

	// Start on the existing DB without starting connectors or simulating new inbound activity.
	c := openCore(t, dir, nil, nil)
	defer c.Shutdown()
	rows := hubThreads(t, c.Core, nil)
	if len(rows) != 1 || rows[0].Title != "Me" || rows[0].PersonID == nil {
		t.Fatalf("expected one Me thread on startup, got %+v", rows)
	}
	for i, id := range conversations {
		row, err := c.Store.GetConversation(ctx, id)
		if err != nil || row == nil || row.AccountID != routes[i].network+":"+routes[i].login ||
			row.ThreadPersonID == nil || *row.ThreadPersonID != *rows[0].PersonID {
			t.Fatalf("route %d should retain its account and join Me: %+v, %v", id, row, err)
		}
	}
	var options personMultiSendPreview
	p := personMultiSendParams{PersonID: *rows[0].PersonID, ProfileID: store.EverythingProfile}
	if err := json.Unmarshal(call(t, c.Core, "person.multi_send_routes", p), &options); err != nil || len(options.Routes) != len(routes) {
		t.Fatalf("Me must offer exact account routes even without saved room participants: %+v, %v", options, err)
	}
	for i, route := range routes {
		if !slices.ContainsFunc(options.Routes, func(option store.PersonMultiSendRoute) bool {
			return option.ConversationID == conversations[i] && option.AccountID == route.network+":"+route.login
		}) {
			t.Fatalf("missing original account route for %s", route.network)
		}
	}

}
