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
	"maunium.net/go/mautrix/bridgev2/status"
	"maunium.net/go/mautrix/event"

	"most/core/store"
)

// TestTwoLoginsOneBridge logs in two fake accounts of one bridge (two WhatsApp numbers, say).
// The same contact writing to both lands in two conversations, one per account, from one identity
// that groups into one person; each login has its own account health (login-and-health.md).
func TestTwoLoginsOneBridge(t *testing.T) {
	ctx := context.Background()
	log := zerolog.Nop()
	db, err := dbutil.NewFromConfig("most", dbutil.Config{PoolConfig: dbutil.PoolConfig{
		Type: "sqlite3-fk-wal", URI: "file:" + filepath.Join(t.TempDir(), "most.db") + "?_txlock=immediate", MaxOpenConns: 5, MaxIdleConns: 1,
	}}, dbutil.ZeroLogger(log))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	st := store.New(db.RawDB)
	if err = st.Upgrade(ctx); err != nil {
		t.Fatal(err)
	}
	blobs, _ := NewBlobs(filepath.Join(t.TempDir(), "blobs"))
	sink := &recordingSink{}
	mx := New("fake", "fake", st, blobs, sink, log)
	net := &fakeNet{sent: make(chan *bridgev2.MatrixMessage, 2)}
	cfg := &bridgeconfig.BridgeConfig{
		CommandPrefix: "!fake", SplitPortals: true, PrivateChatPortalMeta: true, BridgeStatusNotices: "none", PhoneNumbersInProfile: true,
		Permissions: bridgeconfig.PermissionConfig{"*": {SendEvents: true, Login: true, DoublePuppet: true}},
	}
	br := bridgev2.NewBridge("fake", db, log, cfg, mx, net, commands.NewProcessor)
	if err = br.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer br.StopWithTimeout(5 * time.Second)
	user, err := br.GetUserByMXID(ctx, OwnerMXID)
	if err != nil {
		t.Fatal(err)
	}

	var logins []*bridgev2.UserLogin
	for _, id := range []networkid.UserLoginID{"me", "me2"} {
		l, err := user.NewLogin(ctx, &database.UserLogin{ID: id, RemoteName: string(id)}, nil)
		if err != nil {
			t.Fatal(err)
		}
		l.Client.Connect(ctx)
		logins = append(logins, l)
	}
	if got := len(user.GetUserLogins()); got != 2 {
		t.Fatalf("logins = %d, want 2; a second login must not replace the first", got)
	}

	for i, l := range logins {
		res := br.QueueRemoteEvent(l, &simplevent.Message[string]{
			EventMeta: simplevent.EventMeta{
				Type: bridgev2.RemoteEventMessage, PortalKey: networkid.PortalKey{ID: "alice", Receiver: l.ID}, CreatePortal: true,
				Sender: bridgev2.EventSender{Sender: "alice"}, Timestamp: time.Now(),
			},
			ID: networkid.MessageID("msg" + string(rune('1'+i))), Data: "hello " + string(l.ID),
			ConvertMessageFunc: func(_ context.Context, _ *bridgev2.Portal, _ bridgev2.MatrixAPI, data string) (*bridgev2.ConvertedMessage, error) {
				return &bridgev2.ConvertedMessage{Parts: []*bridgev2.ConvertedMessagePart{{
					Type: event.EventMessage, Content: &event.MessageEventContent{MsgType: event.MsgText, Body: data},
				}}}, nil
			},
		})
		if res.Error != nil {
			t.Fatal(res.Error)
		}
	}

	convs := map[string]*store.Conversation{}
	waitFor(t, "a conversation per account", func() bool {
		for _, l := range logins {
			id, _, _ := st.ConversationIDByNativeID(ctx, string(RoomIDFor("fake", networkid.PortalKey{ID: "alice", Receiver: l.ID})))
			if id == 0 {
				return false
			}
			items, _ := st.ListItems(ctx, id, 0, 10)
			if len(items) != 1 {
				return false
			}
			convs[string(l.ID)], _ = st.GetConversation(ctx, id)
		}
		return true
	})
	a, b := convs["me"], convs["me2"]
	if a.ID == b.ID || a.AccountID != "fake:me" || b.AccountID != "fake:me2" {
		t.Fatalf("conversations: %+v / %+v", a, b)
	}
	if a.ThreadPersonID == nil || b.ThreadPersonID == nil || *a.ThreadPersonID != *b.ThreadPersonID {
		t.Fatalf("alice is not one person across both accounts: %v / %v", a.ThreadPersonID, b.ThreadPersonID)
	}
	var identities int
	_ = st.DB.QueryRow(`SELECT COUNT(*) FROM most_identity WHERE network = 'fake' AND native_id = 'alice'`).Scan(&identities)
	if identities != 1 {
		t.Fatalf("alice identities = %d, want 1", identities)
	}

	// A reply from the second account goes out through that account's login.
	room := RoomIDFor("fake", networkid.PortalKey{ID: "alice", Receiver: "me2"})
	if qres := br.QueueMatrixEvent(ctx, &event.Event{
		ID: RandomEventID(), RoomID: room, Sender: OwnerMXID, Type: event.EventMessage, Timestamp: time.Now().UnixMilli(),
		Content: event.Content{Parsed: &event.MessageEventContent{MsgType: event.MsgText, Body: "from me2"}},
	}); qres.Error != nil {
		t.Fatal(qres.Error)
	}
	select {
	case msg := <-net.sent:
		if msg.Portal.Receiver != "me2" || msg.Content.Body != "from me2" {
			t.Fatalf("sent through %q: %q", msg.Portal.Receiver, msg.Content.Body)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("the second account never sent")
	}

	waitFor(t, "health for both logins", func() bool {
		seen := map[networkid.UserLoginID]bool{}
		for _, s := range sink.bridgeStates() {
			if s.StateEvent == status.StateConnected {
				seen[s.RemoteID] = true
			}
		}
		return seen["me"] && seen["me2"]
	})
}
