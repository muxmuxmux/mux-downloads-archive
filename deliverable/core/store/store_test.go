package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	_ "github.com/mattn/go-sqlite3"
)

func openTest(t *testing.T) *Store {
	t.Helper()
	db, err := sql.Open("sqlite3", "file:"+filepath.Join(t.TempDir(), "most.db")+"?_foreign_keys=on&_txlock=immediate&_busy_timeout=5000")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	s := New(db)
	if err = s.Upgrade(context.Background()); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestUpgradeIsIdempotent(t *testing.T) {
	s := openTest(t)
	if err := s.Upgrade(context.Background()); err != nil {
		t.Fatalf("second upgrade: %v", err)
	}
	var v int
	if err := s.DB.QueryRow(`SELECT version FROM most_version`).Scan(&v); err != nil || v != schemaVersion {
		t.Fatalf("version = %d, %v; want %d", v, err, schemaVersion)
	}
}

func TestAccounts(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	acc := &Account{ID: "whatsapp:123", Kind: "chat", Network: "whatsapp", BridgeID: "whatsapp", LoginID: "123", RemoteName: "+123"}
	if err := s.UpsertAccount(ctx, acc); err != nil {
		t.Fatal(err)
	}
	// A later upsert without a name keeps the old one.
	acc.RemoteName = ""
	if err := s.UpsertAccount(ctx, acc); err != nil {
		t.Fatal(err)
	}
	ok, err := s.SetAccountState(ctx, "whatsapp:123", "CONNECTED", "", "", "")
	if err != nil || !ok {
		t.Fatalf("SetAccountState = %v, %v", ok, err)
	}
	got, err := s.GetAccount(ctx, "whatsapp:123")
	if err != nil || got == nil {
		t.Fatal(err)
	}
	if got.RemoteName != "+123" || got.State != "CONNECTED" {
		t.Fatalf("got %+v", got)
	}
	if ok, _ = s.SetAccountState(ctx, "nope", "CONNECTED", "", "", ""); ok {
		t.Fatal("state set on missing account")
	}
}

func TestItemsHubAndRelations(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	_ = s.UpsertAccount(ctx, &Account{ID: "telegram:1", Kind: "chat", Network: "telegram"})
	alice, _, err := s.EnsureIdentity(ctx, "telegram", "42", "@telegram_42:most.local")
	if err != nil {
		t.Fatal(err)
	}
	_ = s.SetIdentityName(ctx, alice, "Alice")
	dm, created, err := s.EnsureConversation(ctx, "!dm:most.local", "telegram:1", "dm")
	if err != nil || !created {
		t.Fatalf("EnsureConversation = %v, %v", created, err)
	}
	_ = s.AddConversationIdentity(ctx, dm, alice)
	group, _, _ := s.EnsureConversation(ctx, "!group:most.local", "telegram:1", "group")
	_ = s.SetConversationTitle(ctx, group, "Friends")

	insert := func(it *Item, bump bool) bool {
		t.Helper()
		ok, err := s.InsertItem(ctx, it, bump)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	insert(&Item{AccountID: "telegram:1", ConversationID: group, Kind: "message", NativeID: "$g1", TS: 1000, Summary: "group hello"}, true)
	insert(&Item{AccountID: "telegram:1", ConversationID: dm, Kind: "message", NativeID: "$a1", TS: 2000, Summary: "hi from alice", SenderIdentityID: &alice}, true)
	if insert(&Item{AccountID: "telegram:1", ConversationID: dm, Kind: "message", NativeID: "$a1", TS: 2000, Summary: "dup"}, true) {
		t.Fatal("duplicate native id inserted")
	}
	insert(&Item{AccountID: "telegram:1", ConversationID: dm, Kind: "message", NativeID: "$a1e", TS: 2500, Summary: "hi from Alice", RelatesTo: "$a1", RelationType: "edit"}, true)
	insert(&Item{AccountID: "telegram:1", ConversationID: dm, Kind: "message", NativeID: "$r1", TS: 2600, Summary: "👍", RelatesTo: "$a1", RelationType: "reaction", FromMe: true}, true)
	insert(&Item{AccountID: "telegram:1", ConversationID: dm, Kind: "message", NativeID: "$r2", TS: 2700, Summary: "👍", RelatesTo: "$a1", RelationType: "reaction"}, true)

	hub, err := s.ListHub(ctx, 10, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(hub) != 2 || hub[0].ID != dm || hub[1].ID != group {
		t.Fatalf("hub order wrong: %+v", hub)
	}
	if hub[0].Title != "Alice" || hub[0].UnreadCount != 1 || hub[0].Preview != "hi from alice" || hub[0].ThreadKind != "person" {
		t.Fatalf("dm row = %+v", hub[0])
	}
	if hub[0].LastActivityTS != 2000 {
		t.Fatalf("relations must not move last activity: %d", hub[0].LastActivityTS)
	}

	items, err := s.ListItems(ctx, dm, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 {
		t.Fatalf("want 1 timeline item, got %d", len(items))
	}
	it := items[0]
	if !it.Edited || it.Summary != "hi from Alice" || it.SenderName != "Alice" {
		t.Fatalf("edit not folded: %+v", it)
	}
	if len(it.Reactions) != 1 || it.Reactions[0].Count != 2 || !it.Reactions[0].FromMe {
		t.Fatalf("reactions = %+v", it.Reactions)
	}

	// Redacting one reaction removes it from the count.
	insert(&Item{AccountID: "telegram:1", ConversationID: dm, Kind: "message", NativeID: "$x1", TS: 2800, RelatesTo: "$r2", RelationType: "redaction"}, true)
	items, _ = s.ListItems(ctx, dm, 0, 10)
	if items[0].Reactions[0].Count != 1 {
		t.Fatalf("redacted reaction still counted: %+v", items[0].Reactions)
	}

	// A message the user sent elsewhere marks the chat read.
	insert(&Item{AccountID: "telegram:1", ConversationID: dm, Kind: "message", NativeID: "$me1", TS: 3000, Summary: "hey", FromMe: true}, true)
	conv, _ := s.GetConversation(ctx, dm)
	if conv.UnreadCount != 0 || !conv.PreviewFromMe {
		t.Fatalf("after own message: %+v", conv)
	}

	if _, err = s.SetItemSendStatus(ctx, "$me1", "sent", ""); err != nil {
		t.Fatal(err)
	}
	got, _ := s.ItemByNativeID(ctx, "$me1")
	if got.SendStatus != "sent" {
		t.Fatalf("send status = %q", got.SendStatus)
	}

	hits, err := s.Search(ctx, "alic", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) == 0 || hits[0].Kind != "item" {
		t.Fatalf("search hits = %+v", hits)
	}
}

// TestRepliesFailedRelationsAndReads covers reply quotes, the user's rejected actions and their
// read receipts (data-model.md).
func TestRepliesFailedRelationsAndReads(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	_ = s.UpsertAccount(ctx, &Account{ID: "wa:1", Kind: "chat", Network: "whatsapp"})
	alice, _, _ := s.EnsureIdentity(ctx, "whatsapp", "1", "@wa_1:most.local")
	_ = s.SetIdentityName(ctx, alice, "Alice")
	dm, _, _ := s.EnsureConversation(ctx, "!dm:most.local", "wa:1", "dm")
	insert := func(it *Item) {
		t.Helper()
		it.AccountID, it.ConversationID, it.Kind = "wa:1", dm, "message"
		if _, err := s.InsertItem(ctx, it, false); err != nil {
			t.Fatal(err)
		}
	}
	insert(&Item{NativeID: "$a", TS: 1000, Summary: "lunch?", SenderIdentityID: &alice})
	insert(&Item{NativeID: "$ae", TS: 1100, Summary: "lunch at 1?", RelatesTo: "$a", RelationType: "edit"})
	insert(&Item{NativeID: "$me", TS: 2000, Summary: "sure", FromMe: true, SendStatus: "sent",
		Payload: []byte(`{"msgtype":"m.text","body":"sure","m.relates_to":{"m.in_reply_to":{"event_id":"$a"}}}`)})
	insert(&Item{NativeID: "$orphan", TS: 2100, Summary: "re", FromMe: true, SendStatus: "delivered",
		Payload: []byte(`{"msgtype":"m.text","body":"re","m.relates_to":{"m.in_reply_to":{"event_id":"$gone"}}}`)})
	// The network rejected the user's edit and delete: neither applies.
	insert(&Item{NativeID: "$bad-edit", TS: 2200, Summary: "nope", FromMe: true, RelatesTo: "$me", RelationType: "edit", SendStatus: "failed"})
	insert(&Item{NativeID: "$bad-del", TS: 2300, FromMe: true, RelatesTo: "$me", RelationType: "redaction", SendStatus: "failed"})
	insert(&Item{NativeID: "$myreact", TS: 2400, Summary: "❤️", FromMe: true, RelatesTo: "$a", RelationType: "reaction", SendStatus: "sent"})

	items, err := s.ListItems(ctx, dm, 0, 10)
	if err != nil || len(items) != 3 {
		t.Fatalf("items = %d, %v", len(items), err)
	}
	if r := items[1].Reply; r == nil || !r.Found || r.SenderName != "Alice" || r.Summary != "lunch at 1?" || r.FromMe {
		t.Fatalf("reply preview = %+v", items[1].Reply)
	}
	if r := items[2].Reply; r == nil || r.Found || r.NativeID != "$gone" {
		t.Fatalf("orphan reply = %+v", items[2].Reply)
	}
	if items[1].Edited || items[1].Redacted || items[1].Summary != "sure" {
		t.Fatalf("failed relations applied: %+v", items[1])
	}
	if rs := items[0].Reactions; len(rs) != 1 || rs[0].MyEventID != "$myreact" {
		t.Fatalf("own reaction = %+v", rs)
	}

	// Their read receipt at 2050 reads "$me" only.
	latest, err := s.MarkOwnMessagesRead(ctx, dm, 2050)
	if err != nil || latest != "$me" {
		t.Fatalf("MarkOwnMessagesRead = %q, %v", latest, err)
	}
	if it, _ := s.ItemByNativeID(ctx, "$orphan"); it.SendStatus != "delivered" {
		t.Fatalf("later message status = %q", it.SendStatus)
	}
	if latest, _ = s.MarkOwnMessagesRead(ctx, dm, 2050); latest != "" {
		t.Fatalf("second receipt changed %q", latest)
	}
	// A late "pending" never undoes read; a failure still shows.
	if n, _ := s.SetItemSendStatus(ctx, "$me", "pending", ""); n != 0 {
		t.Fatal("pending overwrote read")
	}
	if n, _ := s.SetItemSendStatus(ctx, "$orphan", "failed", "boom"); n == 0 {
		t.Fatal("failed did not apply")
	}

	// Delete for me removes the message with its edit and reactions, and nothing else.
	insert(&Item{NativeID: "$unreact", TS: 2500, FromMe: true, RelatesTo: "$myreact", RelationType: "redaction"})
	if err = s.DeleteItemForMe(ctx, "$a"); err != nil {
		t.Fatal(err)
	}
	for _, gone := range []string{"$a", "$ae", "$myreact", "$unreact"} {
		if it, _ := s.ItemByNativeID(ctx, gone); it != nil {
			t.Fatalf("%s survived delete for me", gone)
		}
	}
	if it, _ := s.ItemByNativeID(ctx, "$me"); it == nil {
		t.Fatal("delete for me removed another message")
	}

	// Received stickers and GIFs, one per file, newest first; photos and deleted ones are left out.
	insert(&Item{NativeID: "$s1", TS: 3000, EventType: "m.sticker", BlobRef: "aa"})
	insert(&Item{NativeID: "$s2", TS: 3100, EventType: "m.sticker", BlobRef: "aa"})
	insert(&Item{NativeID: "$g1", TS: 3200, EventType: "m.room.message", BlobRef: "bb",
		Payload: []byte(`{"msgtype":"m.video","info":{"fi.mau.gif":true}}`)})
	insert(&Item{NativeID: "$p1", TS: 3300, EventType: "m.room.message", BlobRef: "cc", Payload: []byte(`{"msgtype":"m.image"}`)})
	insert(&Item{NativeID: "$s3", TS: 3400, EventType: "m.sticker", BlobRef: "dd"})
	insert(&Item{NativeID: "$s3x", TS: 3500, RelatesTo: "$s3", RelationType: "redaction"})
	recent, err := s.RecentStickerItems(ctx, 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, it := range recent {
		got = append(got, it.NativeID)
	}
	if strings.Join(got, ",") != "$g1,$s2" {
		t.Fatalf("recent stickers = %v", got)
	}
}

func TestState(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	st := &StateEvent{RoomID: "!r", Type: "m.room.member", StateKey: "@a", Content: []byte(`{"membership":"join"}`), TS: 1}
	if err := s.PutState(ctx, st); err != nil {
		t.Fatal(err)
	}
	st.Content = []byte(`{"membership":"leave"}`)
	if err := s.PutState(ctx, st); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetState(ctx, "!r", "m.room.member", "@a")
	if err != nil || got == nil || string(got.Content) != `{"membership":"leave"}` {
		t.Fatalf("state = %+v, %v", got, err)
	}
	all, _ := s.StatesOfType(ctx, "!r", "m.room.member")
	if len(all) != 1 {
		t.Fatalf("want 1 member state, got %d", len(all))
	}
}
