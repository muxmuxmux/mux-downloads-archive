package localmx

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/util/dbutil"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/bridgeconfig"
	"maunium.net/go/mautrix/bridgev2/commands"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/bridgev2/simplevent"
	"maunium.net/go/mautrix/event"

	"most/core/store"
)

// TestRoomWithoutReceiver is Google Chat's case (chat-networks.md "Google Chat"): the connector keys
// spaces without a receiver, which split portals refuse, so the bridge runs without them. The bridge
// first started with split portals on, as the shared default did on the phone, and starts again
// without them once the flag is cleared. A space then gets a conversation on the login's account,
// a message in it is stored, and a reply goes out through that login; a DM keeps its receiver.
func TestRoomWithoutReceiver(t *testing.T) {
	ctx := context.Background()
	log := zerolog.Nop()
	path := filepath.Join(t.TempDir(), "most.db")
	// Each bridge gets its own handle on the one database: stopping a bridge closes its handle.
	open := func() *dbutil.Database {
		d, err := dbutil.NewFromConfig("most", dbutil.Config{PoolConfig: dbutil.PoolConfig{
			Type: "sqlite3-fk-wal", URI: "file:" + path + "?_txlock=immediate", MaxOpenConns: 5, MaxIdleConns: 1,
		}}, dbutil.ZeroLogger(log))
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	db := open()
	var err error
	defer db.Close()
	st := store.New(db.RawDB)
	if err := st.Upgrade(ctx); err != nil {
		t.Fatal(err)
	}
	blobs, _ := NewBlobs(filepath.Join(t.TempDir(), "blobs"))
	cfg := func(split bool) *bridgeconfig.BridgeConfig {
		return &bridgeconfig.BridgeConfig{
			CommandPrefix: "!fake", SplitPortals: split, PrivateChatPortalMeta: true, BridgeStatusNotices: "none",
			Permissions: bridgeconfig.PermissionConfig{"*": {SendEvents: true, Login: true, DoublePuppet: true}},
		}
	}

	// The first start, with split portals, records them as on.
	first := bridgev2.NewBridge("fake", open(), log, cfg(true), New("fake", "fake", st, blobs, nil, log), &fakeNet{}, commands.NewProcessor)
	if err = first.Start(ctx); err != nil {
		t.Fatal(err)
	}
	first.StopWithTimeout(5 * time.Second)

	mx := New("fake", "fake", st, blobs, &recordingSink{}, log)
	net := &fakeNet{sent: make(chan *bridgev2.MatrixMessage, 2)}
	br := bridgev2.NewBridge("fake", open(), log, cfg(false), mx, net, commands.NewProcessor)
	if err = br.Start(ctx); err == nil {
		t.Fatal("bridgev2 started without split portals while its flag was on; the flag clearing below proves nothing")
	}
	br.StopWithTimeout(5 * time.Second)
	mx = New("fake", "fake", st, blobs, &recordingSink{}, log)
	br = bridgev2.NewBridge("fake", open(), log, cfg(false), mx, net, commands.NewProcessor)
	if err = br.DB.KV.DeleteWithError(ctx, database.KeySplitPortalsEnabled); err != nil {
		t.Fatal(err)
	}
	if err = br.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer br.StopWithTimeout(5 * time.Second)
	user, err := br.GetUserByMXID(ctx, OwnerMXID)
	if err != nil {
		t.Fatal(err)
	}
	login, err := user.NewLogin(ctx, &database.UserLogin{ID: "me", RemoteName: "me"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	login.Client.Connect(ctx)

	text := func(_ context.Context, _ *bridgev2.Portal, _ bridgev2.MatrixAPI, data string) (*bridgev2.ConvertedMessage, error) {
		return &bridgev2.ConvertedMessage{Parts: []*bridgev2.ConvertedMessagePart{{
			Type: event.EventMessage, Content: &event.MessageEventContent{MsgType: event.MsgText, Body: data},
		}}}, nil
	}
	space := networkid.PortalKey{ID: "group-space"}
	dm := networkid.PortalKey{ID: "alice", Receiver: login.ID}
	for i, key := range []networkid.PortalKey{space, dm} {
		res := br.QueueRemoteEvent(login, &simplevent.Message[string]{
			EventMeta: simplevent.EventMeta{Type: bridgev2.RemoteEventMessage, PortalKey: key, CreatePortal: true,
				Sender: bridgev2.EventSender{Sender: "alice"}, Timestamp: time.Now()},
			ID: networkid.MessageID("m" + string(rune('1'+i))), Data: "hello " + string(key.ID), ConvertMessageFunc: text,
		})
		if res.Error != nil {
			t.Fatalf("%s: %v", key.ID, res.Error)
		}
	}
	for _, key := range []networkid.PortalKey{space, dm} {
		var conv *store.Conversation
		waitFor(t, "the "+string(key.ID)+" conversation with its message", func() bool {
			id, _, _ := st.ConversationIDByNativeID(ctx, string(RoomIDFor("fake", key)))
			if id == 0 {
				return false
			}
			items, _ := st.ListItems(ctx, id, 0, 10)
			conv, _ = st.GetConversation(ctx, id)
			return len(items) == 1
		})
		if conv.AccountID != "fake:me" {
			t.Errorf("%s belongs to %q, want the login's account", key.ID, conv.AccountID)
		}
	}

	// A reply in the space goes out through the login.
	if qres := br.QueueMatrixEvent(ctx, &event.Event{
		ID: RandomEventID(), RoomID: RoomIDFor("fake", space), Sender: OwnerMXID, Type: event.EventMessage, Timestamp: time.Now().UnixMilli(),
		Content: event.Content{Parsed: &event.MessageEventContent{MsgType: event.MsgText, Body: "hi space"}},
	}); qres.Error != nil {
		t.Fatal(qres.Error)
	}
	select {
	case msg := <-net.sent:
		if msg.Portal.ID != space.ID || msg.Content.Body != "hi space" {
			t.Fatalf("sent %q to %q", msg.Content.Body, msg.Portal.ID)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("the reply in the space was never sent")
	}
}

func TestLoginIDHelpers(t *testing.T) {
	if got := FirstLoginID([]networkid.UserLoginID{"b", "", "a2", "a1"}); got != "a1" {
		t.Errorf("FirstLoginID = %q", got)
	}
	if FirstLoginID(nil) != "" {
		t.Error("FirstLoginID of none is not empty")
	}
	if got := LoginOfAccount("googlechat", AccountID("googlechat", "1234")); got != "1234" {
		t.Errorf("LoginOfAccount = %q", got)
	}
	if LoginOfAccount("googlechat", "slack:1234") != "" {
		t.Error("another bridge's account gave a login")
	}
}
