package localmx

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/util/configupgrade"
	"go.mau.fi/util/dbutil"
	_ "go.mau.fi/util/dbutil/litestream"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/bridgeconfig"
	"maunium.net/go/mautrix/bridgev2/commands"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/bridgev2/simplevent"
	"maunium.net/go/mautrix/bridgev2/status"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"most/core/store"
)

// fakeNet is a minimal bridgev2 network, so the real bridgev2 portal code drives localmx end to end.
type fakeNet struct {
	br     *bridgev2.Bridge
	sent   chan *bridgev2.MatrixMessage
	events chan any // reactions, edits, removals, receipts and typing the connector received
}

func (f *fakeNet) Init(br *bridgev2.Bridge)           { f.br = br }
func (f *fakeNet) Start(context.Context) error        { return nil }
func (f *fakeNet) GetDBMetaTypes() database.MetaTypes { return database.MetaTypes{} }
func (f *fakeNet) GetCapabilities() *bridgev2.NetworkGeneralCapabilities {
	return &bridgev2.NetworkGeneralCapabilities{}
}
func (f *fakeNet) GetBridgeInfoVersion() (int, int)    { return 1, 1 }
func (f *fakeNet) GetLoginFlows() []bridgev2.LoginFlow { return nil }
func (f *fakeNet) GetName() bridgev2.BridgeName {
	return bridgev2.BridgeName{DisplayName: "Fake", NetworkURL: "https://example.invalid", NetworkID: "fake", BeeperBridgeType: "fake", DefaultPort: 29999}
}
func (f *fakeNet) GetConfig() (string, any, configupgrade.Upgrader) { return "", nil, nil }
func (f *fakeNet) CreateLogin(context.Context, *bridgev2.User, string) (bridgev2.LoginProcess, error) {
	return nil, bridgev2.ErrInvalidLoginFlowID
}
func (f *fakeNet) LoadUserLogin(_ context.Context, login *bridgev2.UserLogin) error {
	login.Client = &fakeClient{net: f, login: login}
	return nil
}

type fakeClient struct {
	net   *fakeNet
	login *bridgev2.UserLogin
}

func strPtr(s string) *string { return &s }

func (c *fakeClient) Connect(context.Context) {
	c.login.BridgeState.Send(status.BridgeState{StateEvent: status.StateConnected})
}
func (c *fakeClient) Disconnect()                                           {}
func (c *fakeClient) IsLoggedIn() bool                                      { return true }
func (c *fakeClient) LogoutRemote(context.Context)                          {}
func (c *fakeClient) IsThisUser(_ context.Context, u networkid.UserID) bool { return u == "me" }
func (c *fakeClient) GetCapabilities(context.Context, *bridgev2.Portal) *event.RoomFeatures {
	return &event.RoomFeatures{
		Reply: event.CapLevelFullySupported, Edit: event.CapLevelFullySupported, Delete: event.CapLevelFullySupported,
		Reaction: event.CapLevelFullySupported, ReactionCount: 1, ReadReceipts: true, TypingNotifications: true, DeleteChat: true, LocationMessage: event.CapLevelFullySupported,
		File: event.FileFeatureMap{event.MsgImage: {MimeTypes: map[string]event.CapabilitySupportLevel{"image/jpeg": event.CapLevelFullySupported}, Caption: event.CapLevelFullySupported}},
	}
}
func (c *fakeClient) GetUserInfo(_ context.Context, ghost *bridgev2.Ghost) (*bridgev2.UserInfo, error) {
	return &bridgev2.UserInfo{Name: strPtr("Alice"), Identifiers: []string{"tel:+421900123456"}}, nil
}
func (c *fakeClient) GetChatInfo(_ context.Context, portal *bridgev2.Portal) (*bridgev2.ChatInfo, error) {
	if strings.HasPrefix(string(portal.ID), "group") || strings.HasPrefix(string(portal.ID), "market") {
		// "market…" portals backfill on creation, as Messenger's Marketplace chats do.
		return &bridgev2.ChatInfo{
			Name: strPtr("Group"), CanBackfill: strings.HasPrefix(string(portal.ID), "market"),
			Members: &bridgev2.ChatMemberList{
				IsFull: true,
				MemberMap: bridgev2.ChatMemberMap{
					"alice": {EventSender: bridgev2.EventSender{Sender: "alice"}, Membership: event.MembershipJoin},
					"bob":   {EventSender: bridgev2.EventSender{Sender: "bob"}, Membership: event.MembershipJoin},
					"me":    {EventSender: bridgev2.EventSender{Sender: "me", IsFromMe: true}, Membership: event.MembershipJoin},
				},
			},
		}, nil
	}
	dm := database.RoomTypeDM
	return &bridgev2.ChatInfo{
		Type: &dm,
		Members: &bridgev2.ChatMemberList{
			IsFull: true, OtherUserID: "alice",
			MemberMap: bridgev2.ChatMemberMap{
				"alice": {EventSender: bridgev2.EventSender{Sender: "alice"}, Membership: event.MembershipJoin},
				"me":    {EventSender: bridgev2.EventSender{Sender: "me", IsFromMe: true}, Membership: event.MembershipJoin},
			},
		},
	}, nil
}
func (c *fakeClient) HandleMatrixMessage(_ context.Context, msg *bridgev2.MatrixMessage) (*bridgev2.MatrixMessageResponse, error) {
	c.net.sent <- msg
	return &bridgev2.MatrixMessageResponse{DB: &database.Message{ID: networkid.MessageID("remote-" + string(msg.Event.ID)), SenderID: "me", Timestamp: time.Now()}}, nil
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// fakeBridge is a running bridgev2.Bridge on localmx with one logged-in fake account.
type fakeBridge struct {
	br    *bridgev2.Bridge
	mx    *Connector
	st    *store.Store
	sink  *recordingSink
	net   *fakeNet
	login *bridgev2.UserLogin
}

func startFakeBridge(t *testing.T) *fakeBridge {
	t.Helper()
	ctx := context.Background()
	log := zerolog.Nop()
	db, err := dbutil.NewFromConfig("most", dbutil.Config{PoolConfig: dbutil.PoolConfig{
		Type: "sqlite3-fk-wal", URI: "file:" + filepath.Join(t.TempDir(), "most.db") + "?_txlock=immediate", MaxOpenConns: 5, MaxIdleConns: 1,
	}}, dbutil.ZeroLogger(log))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	st := store.New(db.RawDB)
	if err = st.Upgrade(ctx); err != nil {
		t.Fatal(err)
	}
	blobs, _ := NewBlobs(filepath.Join(t.TempDir(), "blobs"))
	sink := &recordingSink{}
	mx := New("fake", "fake", st, blobs, sink, log)
	net := &fakeNet{sent: make(chan *bridgev2.MatrixMessage, 4), events: make(chan any, 16)}
	cfg := &bridgeconfig.BridgeConfig{
		CommandPrefix: "!fake", SplitPortals: true, PrivateChatPortalMeta: true, BridgeStatusNotices: "none", PhoneNumbersInProfile: true,
		Permissions: bridgeconfig.PermissionConfig{"*": {SendEvents: true, Login: true, DoublePuppet: true}},
	}
	br := bridgev2.NewBridge("fake", db, log, cfg, mx, net, commands.NewProcessor)
	if err = br.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { br.StopWithTimeout(testBridgeStopTimeout) })

	user, err := br.GetUserByMXID(ctx, OwnerMXID)
	if err != nil {
		t.Fatal(err)
	}
	login, err := user.NewLogin(ctx, &database.UserLogin{ID: "me", RemoteName: "Me"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	login.Client.Connect(ctx)
	return &fakeBridge{br: br, mx: mx, st: st, sink: sink, net: net, login: login}
}

// dm delivers a message from alice, which creates the DM portal, and returns the room.
func (fb *fakeBridge) dm(t *testing.T, msgID, text string) id.RoomID {
	t.Helper()
	return fb.message(t, "alice", msgID, text)
}

// message delivers a message from alice into the portal portalID ("group…" portals are groups).
func (fb *fakeBridge) message(t *testing.T, portalID, msgID, text string) id.RoomID {
	t.Helper()
	key := networkid.PortalKey{ID: networkid.PortalID(portalID), Receiver: fb.login.ID}
	res := fb.br.QueueRemoteEvent(fb.login, &simplevent.Message[string]{
		EventMeta: simplevent.EventMeta{
			Type: bridgev2.RemoteEventMessage, PortalKey: key, CreatePortal: true,
			Sender: bridgev2.EventSender{Sender: "alice"}, Timestamp: time.Now(),
		},
		ID: networkid.MessageID(msgID), Data: text,
		ConvertMessageFunc: func(_ context.Context, _ *bridgev2.Portal, _ bridgev2.MatrixAPI, data string) (*bridgev2.ConvertedMessage, error) {
			return &bridgev2.ConvertedMessage{Parts: []*bridgev2.ConvertedMessagePart{{
				Type: event.EventMessage, Content: &event.MessageEventContent{MsgType: event.MsgText, Body: data},
			}}}, nil
		},
	})
	if res.Error != nil {
		t.Fatal(res.Error)
	}
	room := RoomIDFor("fake", key)
	waitFor(t, "the message item", func() bool {
		it, _ := fb.st.ItemByNativeID(context.Background(), string(DeterministicEventID(room, key, networkid.MessageID(msgID), "")))
		return it != nil
	})
	return room
}

// TestBridgev2RoundTrip runs a real bridgev2.Bridge on localmx: a remote message creates a portal
// (CreateRoom, member sync, ghost profiles) and an item; a message from the UI goes out through
// QueueMatrixEvent and comes back as a delivery status.
func TestBridgev2RoundTrip(t *testing.T) {
	ctx := context.Background()
	fb := startFakeBridge(t)
	br, st, sink, net := fb.br, fb.st, fb.sink, fb.net
	room := fb.dm(t, "msg1", "hello from alice")
	var convID int64
	waitFor(t, "the message item", func() bool {
		convID, _, _ = st.ConversationIDByNativeID(ctx, string(room))
		if convID == 0 {
			return false
		}
		items, _ := st.ListItems(ctx, convID, 0, 10)
		return len(items) == 1 && items[0].Summary == "hello from alice"
	})
	conv, _ := st.GetConversation(ctx, convID)
	if conv.Kind != "dm" || conv.Title != "Alice" || conv.AccountID != "fake:me" || conv.UnreadCount != 1 {
		t.Fatalf("conversation = %+v", conv)
	}
	if conv.ThreadPersonID == nil {
		t.Fatal("DM has no thread person")
	}
	ident, _ := st.IdentityByMXID(ctx, string(GhostMXID("fake", "alice")))
	if ident == nil || ident.DisplayName != "Alice" {
		t.Fatalf("ghost identity = %+v", ident)
	}
	var phone string
	_ = st.DB.QueryRow(`SELECT value FROM most_identity_key WHERE identity_id = ?`, ident.ID).Scan(&phone)
	if phone != "+421900123456" {
		t.Fatalf("identifier key = %q", phone)
	}

	// A locally queued post is announced only after the connector's confirmed status is stored.
	type confirmation struct {
		conversationID int64
		nativeID       string
	}
	posts := make(chan confirmation, 2)
	fb.mx.PostConfirmed = func(convID int64, nativeID string) { posts <- confirmation{convID, nativeID} }
	evtID := RandomEventID()
	_, _ = st.InsertItem(ctx, &store.Item{AccountID: conv.AccountID, ConversationID: convID, Kind: "message", NativeID: string(evtID),
		EventType: "m.room.message", FromMe: true, TS: time.Now().UnixMilli(), Summary: "hi alice", SendStatus: "pending"}, false)
	qres := br.QueueMatrixEvent(ctx, &event.Event{
		ID: evtID, RoomID: room, Sender: OwnerMXID, Type: event.EventMessage, Timestamp: time.Now().UnixMilli(),
		Content: event.Content{Parsed: &event.MessageEventContent{MsgType: event.MsgText, Body: "hi alice"}},
	})
	if qres.Error != nil {
		t.Fatal(qres.Error)
	}
	select {
	case msg := <-net.sent:
		if msg.Content.Body != "hi alice" {
			t.Fatalf("connector got %q", msg.Content.Body)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("connector never received the message")
	}
	waitFor(t, "delivery status", func() bool {
		it, _ := st.ItemByNativeID(ctx, string(evtID))
		return it != nil && it.SendStatus == "sent"
	})
	select {
	case got := <-posts:
		if got != (confirmation{convID, string(evtID)}) {
			t.Fatalf("wrong confirmed post %+v", got)
		}
	case <-time.After(time.Second):
		t.Fatal("an acknowledged local post was not announced")
	}
	fb.mx.SendMessageStatus(ctx, &bridgev2.MessageStatus{Status: event.MessageStatusSuccess},
		&bridgev2.MessageStatusEventInfo{SourceEventID: evtID})
	select {
	case got := <-posts:
		t.Fatalf("duplicate acknowledgement announced another post: %+v", got)
	default:
	}

	// Account health arrives through SendBridgeStatus.
	waitFor(t, "bridge state", func() bool {
		for _, s := range sink.bridgeStates() {
			if s.RemoteID == "me" && s.StateEvent == status.StateConnected {
				return true
			}
		}
		return false
	})
}
