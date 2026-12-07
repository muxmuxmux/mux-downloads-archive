package localmx

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"sync"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"
	"github.com/rs/zerolog"
	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/bridgev2/status"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"most/core/store"
)

func TestMapEvent(t *testing.T) {
	cases := []struct {
		name, typ, content, redacts string
		want                        Mapped
		ok                          bool
	}{
		{"text", "m.room.message", `{"msgtype":"m.text","body":"  hello  "}`, "", Mapped{Kind: "message", Summary: "hello"}, true},
		{"image with caption", "m.room.message", `{"msgtype":"m.image","body":"look","filename":"a.jpg","url":"mxc://most.local/x"}`, "",
			Mapped{Kind: "message", Summary: "Photo: look", MediaURL: "mxc://most.local/x"}, true},
		{"image without caption", "m.room.message", `{"msgtype":"m.image","body":"a.jpg","filename":"a.jpg"}`, "", Mapped{Kind: "message", Summary: "Photo"}, true},
		{"voice", "m.room.message", `{"msgtype":"m.audio","body":"v.ogg","org.matrix.msc3245.voice":{}}`, "", Mapped{Kind: "message", Summary: "Voice message"}, true},
		{"file", "m.room.message", `{"msgtype":"m.file","body":"doc.pdf"}`, "", Mapped{Kind: "message", Summary: "File: doc.pdf"}, true},
		{"reply", "m.room.message", `{"msgtype":"m.text","body":"yes","m.relates_to":{"m.in_reply_to":{"event_id":"$t"}}}`, "",
			Mapped{Kind: "message", Summary: "yes", ReplyTo: "$t"}, true},
		{"thread message quotes the thread root", "m.room.message", `{"msgtype":"m.text","body":"in thread","m.relates_to":{"rel_type":"m.thread","event_id":"$root","is_falling_back":true,"m.in_reply_to":{"event_id":"$latest"}}}`, "",
			Mapped{Kind: "message", Summary: "in thread", ReplyTo: "$root"}, true},
		{"real reply in a thread", "m.room.message", `{"msgtype":"m.text","body":"to you","m.relates_to":{"rel_type":"m.thread","event_id":"$root","m.in_reply_to":{"event_id":"$t"}}}`, "",
			Mapped{Kind: "message", Summary: "to you", ReplyTo: "$t"}, true},
		{"thread message without fallback", "m.room.message", `{"msgtype":"m.text","body":"first reply","m.relates_to":{"rel_type":"m.thread","event_id":"$root"}}`, "",
			Mapped{Kind: "message", Summary: "first reply", ReplyTo: "$root"}, true},
		{"edit", "m.room.message", `{"msgtype":"m.text","body":"* fixed","m.new_content":{"msgtype":"m.text","body":"fixed"},"m.relates_to":{"rel_type":"m.replace","event_id":"$t"}}`, "",
			Mapped{Kind: "message", Summary: "fixed", RelatesTo: "$t", RelationType: "edit"}, true},
		{"reaction", "m.reaction", `{"m.relates_to":{"rel_type":"m.annotation","event_id":"$t","key":"❤️"}}`, "",
			Mapped{Kind: "message", Summary: "❤️", RelatesTo: "$t", RelationType: "reaction"}, true},
		{"redaction", "m.room.redaction", `{}`, "$t", Mapped{Kind: "message", RelatesTo: "$t", RelationType: "redaction"}, true},
		{"whatsapp ring", "m.room.message", `{"msgtype":"m.text","body":"Incoming call. Use the WhatsApp app to answer.","com.beeper.action_message":{"type":"call"}}`, "",
			Mapped{Kind: "call", Summary: "Incoming voice call"}, true},
		{"telegram ring", "m.room.message", `{"msgtype":"m.notice","body":"Started a video call","com.beeper.action_message":{"type":"call","call_type":"video"}}`, "",
			Mapped{Kind: "call", Summary: "Incoming video call"}, true},
		{"telegram missed", "m.room.message", `{"msgtype":"m.notice","body":"Call missed"}`, "", Mapped{Kind: "call", Summary: "Missed voice call"}, true},
		{"telegram ended", "m.room.message", `{"msgtype":"m.notice","body":"Video call ended (1m 2s)"}`, "", Mapped{Kind: "call", Summary: "Video call ended (1m 2s)"}, true},
		{"messenger missed log", "m.room.message", `{"msgtype":"m.text","body":"Missed audio call","com.beeper.action_message":{"type":"call","call_type":"voice"}}`, "",
			Mapped{Kind: "call", Summary: "Missed voice call"}, true},
		{"most missed", "most.call", `{"msgtype":"m.notice","body":"Missed voice call","com.beeper.action_message":{"type":"call"},"most.call_state":"missed"}`, "",
			Mapped{Kind: "call", Summary: "Missed voice call"}, true},
		{"plain notice is no call", "m.room.message", `{"msgtype":"m.notice","body":"Call me maybe"}`, "", Mapped{Kind: "message", Summary: "Call me maybe"}, true},
		{"redaction in content", "m.room.redaction", `{"redacts":"$t"}`, "", Mapped{Kind: "message", RelatesTo: "$t", RelationType: "redaction"}, true},
		{"sticker", "m.sticker", `{"body":"😀"}`, "", Mapped{Kind: "message", Summary: "Sticker 😀"}, true},
		{"state is not an item", "m.room.name", `{"name":"x"}`, "", Mapped{}, false},
		{"message status is not an item", "com.beeper.message_send_status", `{"body":"x"}`, "", Mapped{}, false},
		{"unknown with body", "org.example.thing", `{"body":"fallback"}`, "", Mapped{Kind: "message", Summary: "fallback"}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := MapEvent(tc.typ, []byte(tc.content), tc.redacts)
			if ok != tc.ok || got != tc.want {
				t.Fatalf("MapEvent = %+v, %v; want %+v, %v", got, ok, tc.want, tc.ok)
			}
		})
	}
}

func TestIDs(t *testing.T) {
	key := networkid.PortalKey{ID: "12345@s.whatsapp.net", Receiver: "4915112345"}
	room := RoomIDFor("whatsapp", key)
	bridge, got, ok := ParseRoomID(room)
	if !ok || bridge != "whatsapp" || got != key {
		t.Fatalf("ParseRoomID(%s) = %s, %+v, %v", room, bridge, got, ok)
	}
	if _, _, ok = ParseRoomID("!random:example.org"); ok {
		t.Fatal("foreign room parsed")
	}
	mxid := GhostMXID("telegram", "User_42")
	user, ok := ParseGhostMXID("telegram", mxid)
	if !ok || user != "User_42" {
		t.Fatalf("ParseGhostMXID(%s) = %s, %v", mxid, user, ok)
	}
	if _, ok = ParseGhostMXID("whatsapp", mxid); ok {
		t.Fatal("ghost of another bridge parsed")
	}
	a := DeterministicEventID(room, key, "m1", "")
	if a != DeterministicEventID(room, key, "m1", "") || a == DeterministicEventID(room, key, "m2", "") {
		t.Fatal("deterministic event IDs are not stable and distinct")
	}
}

type recordingSink struct {
	mu       sync.Mutex
	added    []*store.Item
	notified []bool
	changed  int
	states   []*status.BridgeState
	typing   []Typing
}

func (r *recordingSink) Typing(_ context.Context, t Typing) {
	r.mu.Lock()
	r.typing = append(r.typing, t)
	r.mu.Unlock()
}

func (r *recordingSink) ItemAdded(_ context.Context, it *store.Item, notify bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.added = append(r.added, it)
	r.notified = append(r.notified, notify)
}
func (r *recordingSink) ItemChanged(context.Context, int64, string) {
	r.mu.Lock()
	r.changed++
	r.mu.Unlock()
}
func (r *recordingSink) ConversationChanged(context.Context, int64) {}
func (r *recordingSink) GroupSeenChanged(context.Context, int64)    {}
func (r *recordingSink) BridgeState(_ context.Context, _ string, st *status.BridgeState) {
	r.mu.Lock()
	r.states = append(r.states, st)
	r.mu.Unlock()
}

// bridgeStates returns the states reported so far; logins report them from their own goroutines.
func (r *recordingSink) bridgeStates() []*status.BridgeState {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]*status.BridgeState(nil), r.states...)
}

func newTestConnector(t *testing.T) (*Connector, *recordingSink) {
	t.Helper()
	db, err := sql.Open("sqlite3", "file:"+filepath.Join(t.TempDir(), "most.db")+"?_foreign_keys=on&_txlock=immediate&_busy_timeout=5000")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	st := store.New(db)
	if err = st.Upgrade(context.Background()); err != nil {
		t.Fatal(err)
	}
	blobs, err := NewBlobs(filepath.Join(t.TempDir(), "blobs"))
	if err != nil {
		t.Fatal(err)
	}
	sink := &recordingSink{}
	return New("whatsapp", "whatsapp", st, blobs, sink, zerolog.Nop()), sink
}

func TestConnectorFlow(t *testing.T) {
	ctx := context.Background()
	c, sink := newTestConnector(t)
	key := networkid.PortalKey{ID: "4917012345678@s.whatsapp.net", Receiver: "491700"}
	alice := networkid.UserID("4917012345678")
	aliceIntent := c.GhostIntent(alice)

	if err := aliceIntent.SetDisplayName(ctx, "Alice"); err != nil {
		t.Fatal(err)
	}
	room, err := c.BotIntent().CreateRoom(ctx, &mautrix.ReqCreateRoom{
		BeeperLocalRoomID:    c.GenerateDeterministicRoomID(key),
		IsDirect:             true,
		BeeperInitialMembers: []id.UserID{OwnerMXID, aliceIntent.GetMXID()},
		PowerLevelOverride:   &event.PowerLevelsEventContent{Users: map[id.UserID]int{BotMXID("whatsapp"): 100}},
	})
	if err != nil {
		t.Fatal(err)
	}
	convID, accountID, err := c.Store.ConversationIDByNativeID(ctx, string(room))
	if err != nil || convID == 0 {
		t.Fatalf("no conversation for %s: %v", room, err)
	}
	if accountID != "whatsapp:491700" {
		t.Fatalf("account = %s", accountID)
	}
	conv, _ := c.Store.GetConversation(ctx, convID)
	if conv.Kind != "dm" || conv.ThreadPersonID == nil {
		t.Fatalf("dm not classified: %+v", conv)
	}

	members, err := c.GetMembers(ctx, room)
	if err != nil || len(members) != 3 || members[aliceIntent.GetMXID()].Displayname != "Alice" {
		t.Fatalf("members = %+v, %v", members, err)
	}
	if pl, err := c.GetPowerLevels(ctx, room); err != nil || pl.Users[BotMXID("whatsapp")] != 100 {
		t.Fatalf("power levels = %+v, %v", pl, err)
	}

	// An incoming live message notifies and counts as unread.
	msg := &event.Content{Parsed: &event.MessageEventContent{MsgType: event.MsgText, Body: "hi"}}
	resp, err := aliceIntent.SendMessage(ctx, room, event.EventMessage, msg, &bridgev2.MatrixSendExtra{
		Timestamp: time.Now(), MessageMeta: &database.Message{ID: "m1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.EventID != DeterministicEventID(room, key, "m1", "") {
		t.Fatalf("event ID not deterministic: %s", resp.EventID)
	}
	if len(sink.added) != 1 || !sink.notified[0] || sink.added[0].SenderName != "Alice" {
		t.Fatalf("sink = %+v %+v", sink.added, sink.notified)
	}
	hub, _ := c.Store.ListHub(ctx, 10, false)
	if len(hub) != 1 || hub[0].Title != "Alice" || hub[0].UnreadCount != 1 || hub[0].Preview != "hi" {
		t.Fatalf("hub = %+v", hub)
	}

	// The same remote message again is not stored twice.
	if _, err = aliceIntent.SendMessage(ctx, room, event.EventMessage, msg, &bridgev2.MatrixSendExtra{MessageMeta: &database.Message{ID: "m1"}}); err != nil {
		t.Fatal(err)
	}
	if len(sink.added) != 1 {
		t.Fatal("duplicate delivered")
	}

	// GetEvent rebuilds the stored event, which bridgev2 uses for replies.
	evt, err := aliceIntent.GetEvent(ctx, room, resp.EventID)
	if err != nil || evt.Sender != aliceIntent.GetMXID() || evt.Content.AsMessage().Body != "hi" {
		t.Fatalf("GetEvent = %+v, %v", evt, err)
	}

	// A reaction folds into the message.
	_, err = aliceIntent.SendMessage(ctx, room, event.EventReaction, &event.Content{Parsed: &event.ReactionEventContent{
		RelatesTo: event.RelatesTo{Type: event.RelAnnotation, EventID: resp.EventID, Key: "👍"},
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	items, _ := c.Store.ListItems(ctx, convID, 0, 10)
	if len(items) != 1 || len(items[0].Reactions) != 1 || items[0].Reactions[0].Key != "👍" {
		t.Fatalf("items = %+v", items)
	}

	// The owner's double puppet: a message sent from the phone is from_me and clears unread.
	owner, _, err := c.NewUserIntent(ctx, OwnerMXID, "")
	if err != nil || !owner.IsDoublePuppet() {
		t.Fatalf("owner intent: %v", err)
	}
	if _, err = owner.SendMessage(ctx, room, event.EventMessage, &event.Content{Parsed: &event.MessageEventContent{MsgType: event.MsgText, Body: "hello back"}}, nil); err != nil {
		t.Fatal(err)
	}
	conv, _ = c.Store.GetConversation(ctx, convID)
	if conv.UnreadCount != 0 || !conv.PreviewFromMe || sink.notified[len(sink.notified)-1] {
		t.Fatalf("after own message: %+v", conv)
	}

	// Backfilled history is stored without notifications.
	_, err = c.BatchSend(ctx, room, &mautrix.ReqBeeperBatchSend{Forward: false, Events: []*event.Event{{
		Sender: aliceIntent.GetMXID(), Type: event.EventMessage, Timestamp: 10,
		Content: event.Content{Parsed: &event.MessageEventContent{MsgType: event.MsgText, Body: "old"}},
	}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if sink.notified[len(sink.notified)-1] {
		t.Fatal("backfill notified")
	}
	items, _ = c.Store.ListItems(ctx, convID, 0, 10)
	if len(items) != 3 || items[0].Summary != "old" {
		t.Fatalf("backfill order wrong: %+v", items)
	}

	// A requested history page is silent even if timestamps tie or the page
	// contains an outgoing message that would ordinarily clear the unread count.
	if _, err = c.Store.DB.ExecContext(ctx, "UPDATE most_conversation SET unread_count=3 WHERE id=?", convID); err != nil {
		t.Fatal(err)
	}
	stamp := time.Now().UnixMilli()
	_, err = c.BatchSend(WithOlderHistory(ctx), room, &mautrix.ReqBeeperBatchSend{Events: []*event.Event{
		{Sender: aliceIntent.GetMXID(), Type: event.EventMessage, Timestamp: stamp,
			Content: event.Content{Parsed: &event.MessageEventContent{MsgType: event.MsgText, Body: "Quiet incoming"}}},
		{Sender: owner.GetMXID(), Type: event.EventMessage, Timestamp: stamp,
			Content: event.Content{Parsed: &event.MessageEventContent{MsgType: event.MsgText, Body: "Quiet outgoing"}}},
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	conv, _ = c.Store.GetConversation(ctx, convID)
	if conv.UnreadCount != 3 || sink.notified[len(sink.notified)-2] || sink.notified[len(sink.notified)-1] {
		t.Fatalf("history changed unread or notifications: %+v", conv)
	}

	// Message status from bridgev2 updates the item the user sent from most.
	_, _ = c.Store.InsertItem(ctx, &store.Item{AccountID: accountID, ConversationID: convID, Kind: "message", NativeID: "$mine", TS: time.Now().UnixMilli(), FromMe: true, SendStatus: "pending"}, false)
	c.SendMessageStatus(ctx, &bridgev2.MessageStatus{Status: event.MessageStatusSuccess}, &bridgev2.MessageStatusEventInfo{RoomID: room, SourceEventID: "$mine"})
	mine, _ := c.Store.ItemByNativeID(ctx, "$mine")
	if mine.SendStatus != "sent" {
		t.Fatalf("send status = %q", mine.SendStatus)
	}

	// Media round-trips through the blob store.
	uri, _, err := aliceIntent.UploadMedia(ctx, room, []byte("png-bytes"), "a.png", "image/png")
	if err != nil {
		t.Fatal(err)
	}
	data, err := aliceIntent.DownloadMedia(ctx, uri, nil)
	if err != nil || string(data) != "png-bytes" {
		t.Fatalf("media = %q, %v", data, err)
	}

	// A WhatsApp phone JID yields an E.164 identity key.
	ident, _ := c.Store.IdentityByMXID(ctx, string(aliceIntent.GetMXID()))
	var phone string
	_ = c.Store.DB.QueryRow(`SELECT value FROM most_identity_key WHERE identity_id = ? AND type = 'phone'`, ident.ID).Scan(&phone)
	if phone != "+4917012345678" {
		t.Fatalf("phone key = %q", phone)
	}

	// Room names from state update the conversation title.
	if _, err = c.BotIntent().SendState(ctx, room, event.StateRoomName, "", &event.Content{Parsed: &event.RoomNameEventContent{Name: "Alice A."}}, time.Time{}); err != nil {
		t.Fatal(err)
	}
	conv, _ = c.Store.GetConversation(ctx, convID)
	if conv.Title != "Alice A." {
		t.Fatalf("title = %q", conv.Title)
	}
	raw, _ := json.Marshal(conv)
	if len(raw) == 0 {
		t.Fatal("conversation does not marshal")
	}
}
