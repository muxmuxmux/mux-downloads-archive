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
	"maunium.net/go/mautrix/bridgev2/status"

	"most/core/store"
)

// closingNet's clients behave like Telegram's gotd client: once disconnected, connecting the same
// client again fails with an unknown error ("client already closed").
type closingNet struct {
	fakeNet
	loads int
}

type closingClient struct {
	fakeClient
	closed bool
}

func (n *closingNet) LoadUserLogin(_ context.Context, login *bridgev2.UserLogin) error {
	n.loads++
	login.Client = &closingClient{fakeClient: fakeClient{net: &n.fakeNet, login: login}}
	return nil
}

func (c *closingClient) Disconnect() { c.closed = true }

func (c *closingClient) Connect(context.Context) {
	if c.closed {
		c.login.BridgeState.Send(status.BridgeState{StateEvent: status.StateUnknownError, Error: "client-already-closed"})
		return
	}
	c.login.BridgeState.Send(status.BridgeState{StateEvent: status.StateConnected})
}

func lastState(sink *recordingSink) status.BridgeStateEvent {
	states := sink.bridgeStates()
	if len(states) == 0 {
		return ""
	}
	return states[len(states)-1].StateEvent
}

// TestRecreateClientAfterNetworkChange: reconnecting by Disconnect and Connect on the same client
// leaves a gotd-like connector dead (the phone's "telegram connection failed"); RecreateClient loads
// a new client and connects it.
func TestRecreateClientAfterNetworkChange(t *testing.T) {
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
	net := &closingNet{fakeNet: fakeNet{sent: make(chan *bridgev2.MatrixMessage, 1)}}
	cfg := &bridgeconfig.BridgeConfig{CommandPrefix: "!fake", SplitPortals: true, BridgeStatusNotices: "none",
		Permissions: bridgeconfig.PermissionConfig{"*": {SendEvents: true, Login: true, DoublePuppet: true}}}
	br := bridgev2.NewBridge("fake", db, log, cfg, mx, net, commands.NewProcessor)
	if err = br.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer br.StopWithTimeout(5 * time.Second)
	user, _ := br.GetUserByMXID(ctx, OwnerMXID)
	login, err := user.NewLogin(ctx, &database.UserLogin{ID: "me", RemoteName: "Me"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	login.Client.Connect(ctx)
	waitFor(t, "connected", func() bool { return lastState(sink) == status.StateConnected })

	// The old way: the same client again ends in an unknown error.
	login.Client.Disconnect()
	login.Client.Connect(ctx)
	waitFor(t, "the gotd-like failure", func() bool { return lastState(sink) == status.StateUnknownError })

	old := login.Client
	loads := net.loads
	if err = RecreateClient(login); err != nil {
		t.Fatal(err)
	}
	if login.Client == old || net.loads != loads+1 {
		t.Fatal("RecreateClient did not load a new client")
	}
	waitFor(t, "connected again", func() bool { return lastState(sink) == status.StateConnected })
}
