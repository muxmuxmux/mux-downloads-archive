package irc

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/util/dbutil"
	_ "go.mau.fi/util/dbutil/litestream"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/bridgeconfig"
	"maunium.net/go/mautrix/bridgev2/commands"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/bridgev2/status"
	"maunium.net/go/mautrix/event"

	"most/core/localmx"
	"most/core/store"
)

func TestCasefold(t *testing.T) {
	if casefold("rfc1459", "Alice[x]~") != "alice{x}^" || casefold("ascii", "Alice[x]") != "alice[x]" ||
		casefold("strict-rfc1459", "A~") != "a~" {
		t.Fatal("casefold")
	}
}

func TestParseChannels(t *testing.T) {
	got := parseChannels("#libera, most  #Most,&local")
	if strings.Join(got, " ") != "#libera #most &local" {
		t.Fatalf("channels = %q", got)
	}
}

func TestSplitText(t *testing.T) {
	long := strings.Repeat("word ", 30)
	lines := splitText("first\n\n"+long+"\nlast", 40)
	if lines[0] != "first" || lines[len(lines)-1] != "last" || len(lines) < 5 {
		t.Fatalf("lines = %q", lines)
	}
	for _, l := range lines {
		if len(l) > 40 {
			t.Fatalf("line too long: %q", l)
		}
	}
	// Never inside a UTF-8 character.
	for _, l := range splitText(strings.Repeat("č", 50), 21) {
		if !strings.HasPrefix(l, "č") || len(l) > 21 {
			t.Fatalf("split rune: %q", l)
		}
	}
}

func TestMessageIDIsStable(t *testing.T) {
	ts := time.UnixMilli(1700000000123)
	a := messageID("", ts, "alice", "#most", "PRIVMSG:hi")
	if a != messageID("", ts, "alice", "#most", "PRIVMSG:hi") || a == messageID("", ts, "alice", "#most", "PRIVMSG:hi!") {
		t.Fatal("synthetic IDs aren't stable")
	}
	if isServerMsgID(a) || !isServerMsgID("abc") || messageID("abc", ts, "", "", "") != "abc" {
		t.Fatal("server msgid")
	}
	if p, n := splitGhostID(ghostID("bouncer.example.net/libera", "alice")); p != "bouncer.example.net/libera" || n != "alice" {
		t.Fatal("ghost ID")
	}
	if k, f := splitPortalID(portalID("7", "#most")); k != "7" || f != "#most" {
		t.Fatal("portal ID")
	}
}

// testSink keeps each login's last bridge state.
type testSink struct {
	localmx.NopSink
	mu     *sync.Mutex
	states map[networkid.UserLoginID]status.BridgeStateEvent
}

func (s testSink) BridgeState(ctx context.Context, bridgeID string, st *status.BridgeState) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.states[networkid.UserLoginID(st.RemoteID)] = st.StateEvent
}

type testEnv struct {
	br   *bridgev2.Bridge
	st   *store.Store
	ic   *IRCConnector
	fake *fakeServer
	sink testSink
}

func startEnv(t *testing.T, useTLS bool) *testEnv {
	t.Helper()
	ctx := context.Background()
	log := zerolog.Nop()
	if os.Getenv("IRC_TEST_LOG") != "" {
		log = zerolog.New(zerolog.ConsoleWriter{Out: os.Stderr}).Level(zerolog.DebugLevel)
	}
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
	blobs, _ := localmx.NewBlobs(filepath.Join(t.TempDir(), "blobs"))
	sink := testSink{mu: &sync.Mutex{}, states: map[networkid.UserLoginID]status.BridgeStateEvent{}}
	mx := localmx.New(Network, Network, st, blobs, sink, log)
	fake := newFakeServer(t, useTLS)
	ic := New()
	ic.Timeout, ic.ReconnectEvery, ic.PauseAfter = 3*time.Second, 200*time.Millisecond, 100*time.Millisecond
	if useTLS {
		ic.RootCAs = fake.rootCAs()
	}
	ic.SetVisible(true)
	cfg := &bridgeconfig.BridgeConfig{
		CommandPrefix: "!irc", SplitPortals: true, PrivateChatPortalMeta: true, BridgeStatusNotices: "none",
		Permissions: bridgeconfig.PermissionConfig{"*": {SendEvents: true, Login: true, DoublePuppet: true}},
		Backfill:    bridgeconfig.BackfillConfig{Enabled: true, MaxInitialMessages: 50, MaxCatchupMessages: 500},
	}
	br := bridgev2.NewBridge(Network, db, log, cfg, mx, ic, commands.NewProcessor)
	if err = br.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { br.StopWithTimeout(testBridgeStopTimeout) })
	return &testEnv{br: br, st: st, ic: ic, fake: fake, sink: sink}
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

func (e *testEnv) login(t *testing.T, flow string, input map[string]string, cert string) (*bridgev2.UserLogin, error) {
	t.Helper()
	ctx := context.Background()
	user, err := e.br.GetUserByMXID(ctx, localmx.OwnerMXID)
	if err != nil {
		t.Fatal(err)
	}
	proc, err := e.ic.CreateLogin(ctx, user, flow)
	if err != nil {
		t.Fatal(err)
	}
	step, err := proc.Start(ctx)
	if err != nil || step.Type != bridgev2.LoginStepTypeUserInput {
		t.Fatalf("first step = %+v, %v", step, err)
	}
	// Start from the step's defaults, as the login sheet does.
	values := map[string]string{}
	for _, f := range step.UserInputParams.Fields {
		values[f.ID] = f.DefaultValue
	}
	for k, v := range input {
		values[k] = v
	}
	if host, ok := values[FieldHost]; ok && host == "" {
		values[FieldHost] = "127.0.0.1"
	}
	if _, ok := values[FieldPort]; ok {
		values[FieldPort] = strconv.Itoa(e.fake.port())
	}
	done, err := proc.(bridgev2.LoginProcessUserInput).SubmitUserInput(ctx, values)
	if err != nil {
		return nil, err
	}
	if done.StepID == StepIDCert {
		if done, err = proc.(bridgev2.LoginProcessUserInput).SubmitUserInput(ctx, map[string]string{FieldCert: cert}); err != nil {
			return nil, err
		}
	}
	if done.Type != bridgev2.LoginStepTypeComplete || done.CompleteParams.UserLogin == nil {
		t.Fatalf("last step = %+v", done)
	}
	return done.CompleteParams.UserLogin, nil
}

// conversation waits until a portal's conversation exists.
func (e *testEnv) conversation(t *testing.T, login networkid.UserLoginID, portal networkid.PortalID) *store.Conversation {
	t.Helper()
	ctx := context.Background()
	native := localmx.RoomIDFor(Network, networkid.PortalKey{ID: portal, Receiver: login})
	var conv *store.Conversation
	waitFor(t, "conversation "+string(portal), func() bool {
		convID, _, _ := e.st.ConversationIDByNativeID(ctx, string(native))
		if convID == 0 {
			return false
		}
		conv, _ = e.st.GetConversation(ctx, convID)
		return conv != nil
	})
	return conv
}

func (e *testEnv) items(conv *store.Conversation) []*store.Item {
	items, _ := e.st.ListItems(context.Background(), conv.ID, 0, 50)
	return items
}

func (e *testEnv) waitItem(t *testing.T, conv *store.Conversation, what string, match func(*store.Item) bool) *store.Item {
	t.Helper()
	var found *store.Item
	waitFor(t, what, func() bool {
		for _, it := range e.items(conv) {
			if match(it) {
				found = it
				return true
			}
		}
		return false
	})
	return found
}

func (e *testEnv) send(t *testing.T, login networkid.UserLoginID, portal networkid.PortalID, content *event.MessageEventContent) {
	t.Helper()
	ctx := context.Background()
	p, err := e.br.GetExistingPortalByKey(ctx, networkid.PortalKey{ID: portal, Receiver: login})
	if err != nil || p == nil || p.MXID == "" {
		t.Fatalf("no portal %s: %v", portal, err)
	}
	res := e.br.QueueMatrixEvent(ctx, &event.Event{
		ID: localmx.RandomEventID(), RoomID: p.MXID, Sender: localmx.OwnerMXID, Type: event.EventMessage,
		Timestamp: time.Now().UnixMilli(), Content: event.Content{Parsed: content},
	})
	if res.Error != nil {
		t.Fatal(res.Error)
	}
}

func (e *testEnv) state(t *testing.T, ul *bridgev2.UserLogin) status.BridgeStateEvent {
	e.sink.mu.Lock()
	defer e.sink.mu.Unlock()
	return e.sink.states[ul.ID]
}

// TestDirectServer signs in with TLS and SASL PLAIN, joins a channel, receives channel and query
// messages, sends with echo-message, and gets a reaction and a read marker.
func TestDirectServer(t *testing.T) {
	ctx := context.Background()
	e := startEnv(t, true)
	e.fake.locked(func() { e.fake.accounts["matus"] = "secret" })
	e.fake.addHistory("#most", fakeLine{ts: time.Now().Add(-time.Hour), source: "alice!a@example.net", cmd: "PRIVMSG", params: []string{"#most", "earlier"}})
	ul, err := e.login(t, FlowServer, map[string]string{
		FieldNick: "Matus", FieldAuth: OptSASL, FieldAccount: "matus", FieldPassword: "secret", FieldChannels: "most",
	}, "")
	if err != nil {
		t.Fatal(err)
	}
	if ul.ID != "matus@127.0.0.1" || ul.RemoteName != "Matus on ExampleNet" {
		t.Fatalf("login = %s %q", ul.ID, ul.RemoteName)
	}
	ch := e.conversation(t, ul.ID, "#most")
	waitFor(t, "the channel muted", func() bool {
		ch, _ = e.st.GetConversation(ctx, ch.ID)
		return ch.Muted && ch.Kind != "dm" && ch.Title == "#most"
	})
	// The channel's history came from chathistory.
	e.waitItem(t, ch, "the backfilled message", func(it *store.Item) bool { return it.Summary == "earlier" && !it.FromMe })

	// A live channel message and a query.
	e.fake.deliver("", fakeLine{source: "alice!a@example.net", cmd: "PRIVMSG", params: []string{"#most", "hello \x02everyone\x02"}}, "#most")
	e.waitItem(t, ch, "the channel message", func(it *store.Item) bool { return it.Summary == "hello everyone" })
	e.fake.deliver("", fakeLine{source: "Bob!b@example.net", cmd: "PRIVMSG", params: []string{"Matus", "\x01ACTION waves\x01"}}, "")
	dm := e.conversation(t, ul.ID, "bob")
	if dm.Kind != "dm" || dm.Muted {
		t.Fatalf("query = %+v", dm)
	}
	e.waitItem(t, dm, "the action", func(it *store.Item) bool { return strings.Contains(it.Summary, "waves") })
	// CTCP requests are not answered.
	e.fake.deliver("", fakeLine{source: "Bob!b@example.net", cmd: "PRIVMSG", params: []string{"Matus", "\x01VERSION\x01"}}, "")

	// A message typed in most: two lines, echoed by the server, stored once with the server's ID.
	e.send(t, ul.ID, "bob", &event.MessageEventContent{MsgType: event.MsgText, Body: "hi bob\nsecond line"})
	waitFor(t, "the sent lines", func() bool { return len(e.fake.got("PRIVMSG")) >= 2 })
	sent := e.fake.got("PRIVMSG")
	if sent[0].Params[0] != "Bob" || sent[0].Params[1] != "hi bob" || sent[1].Params[1] != "second line" {
		t.Fatalf("sent = %+v", sent)
	}
	// The send is stored under the echo's server msgid, and the echoes add no items of their own
	// (the core stores the user's item when it sends).
	dmKey := networkid.PortalKey{ID: "bob", Receiver: ul.ID}
	waitFor(t, "the sent message under its server ID", func() bool {
		last, _ := e.br.DB.Message.GetLastPartAtOrBeforeTime(ctx, dmKey, time.Now().Add(time.Minute))
		return last != nil && last.SenderID == "127.0.0.1/matus" && isServerMsgID(last.ID)
	})
	time.Sleep(300 * time.Millisecond)
	for _, it := range e.items(dm) {
		if it.FromMe {
			t.Fatalf("an echo became an item: %+v", it)
		}
	}
	for _, m := range e.fake.got("PRIVMSG") {
		if strings.Contains(m.Params[1], "VERSION") {
			t.Fatal("answered a CTCP request")
		}
	}
	// /me becomes an action.
	e.send(t, ul.ID, "#most", &event.MessageEventContent{MsgType: event.MsgText, Body: "/me is here"})
	waitFor(t, "the action sent", func() bool {
		for _, m := range e.fake.got("PRIVMSG") {
			if m.Params[0] == "#most" && m.Params[1] == "\x01ACTION is here\x01" {
				return true
			}
		}
		return false
	})

	// Bob reacts to the first channel message with a client tag.
	var target string
	e.fake.locked(func() { target = e.fake.history["#most"][len(e.fake.history["#most"])-1].msgid })
	e.fake.deliver("", fakeLine{source: "bob!b@example.net", cmd: "TAGMSG", params: []string{"#most"}, tags: map[string]string{"+draft/react": "👍", "+draft/reply": target}}, "")
	e.waitItem(t, ch, "the reaction", func(it *store.Item) bool { return it.Summary == "hello everyone" && len(it.Reactions) == 1 })

	// Marking the query read sends MARKREAD.
	p, _ := e.br.GetExistingPortalByKey(ctx, networkid.PortalKey{ID: "bob", Receiver: ul.ID})
	last, _ := e.br.DB.Message.GetLastPartAtOrBeforeTime(ctx, p.PortalKey, time.Now().Add(time.Minute))
	if res := e.br.QueueMatrixEvent(ctx, localmx.ReadReceiptEvent(p.MXID, last.MXID)); res.Error != nil {
		t.Fatal(res.Error)
	}
	waitFor(t, "MARKREAD", func() bool {
		for _, m := range e.fake.got("MARKREAD") {
			if strings.EqualFold(m.Params[0], "bob") && strings.HasPrefix(m.Params[1], "timestamp=") {
				return true
			}
		}
		return false
	})
	meta := ul.Metadata.(*UserLoginMetadata)
	if !meta.Tags || !meta.ReadMarker || !meta.History || len(meta.Channels) != 1 {
		t.Fatalf("metadata = %+v", meta)
	}
}

// TestRefusedPassword shows the server's refusal on the login screen.
func TestRefusedPassword(t *testing.T) {
	e := startEnv(t, true)
	e.fake.locked(func() { e.fake.accounts["matus"] = "secret" })
	_, err := e.login(t, FlowServer, map[string]string{FieldNick: "matus", FieldAuth: OptSASL, FieldPassword: "wrong"}, "")
	if err == nil || !strings.Contains(err.Error(), "refused the password") {
		t.Fatalf("err = %v", err)
	}
	_, err = e.login(t, FlowServer, map[string]string{FieldNick: "matus", FieldAuth: OptServerPwd, FieldPassword: "wrong"}, "")
	if err == nil || !strings.Contains(err.Error(), "refused the password") {
		t.Fatalf("PASS err = %v", err)
	}
}

// TestSASLExternal signs in with a client certificate pasted in the second step.
func TestSASLExternal(t *testing.T) {
	e := startEnv(t, true)
	e.fake.locked(func() { e.fake.external = true })
	ul, err := e.login(t, FlowServer, map[string]string{FieldNick: "matus", FieldAuth: OptSASLCert}, clientCertPEM(t))
	if err != nil {
		t.Fatal(err)
	}
	if ul.Metadata.(*UserLoginMetadata).CertPEM == "" {
		t.Fatal("certificate not kept")
	}
	waitFor(t, "connected", func() bool { return e.state(t, ul) == status.StateConnected })
}

// TestSojuNetworks logs in to a bouncer once and gets a connection per upstream network.
func TestSojuNetworks(t *testing.T) {
	e := startEnv(t, false)
	e.fake.locked(func() {
		e.fake.accounts["matus"] = "pw"
		e.fake.accounts["matus/libera"] = "pw"
		e.fake.accounts["matus/oftc"] = "pw"
		e.fake.caps["soju.im/bouncer-networks"] = ""
		e.fake.networks = []BouncerNetwork{{ID: "1", Name: "libera", Host: "irc.libera.chat"}, {ID: "2", Name: "oftc", Host: "irc.oftc.net"}}
	})
	ul, err := e.login(t, FlowBouncer, map[string]string{FieldHost: "", FieldTLS: OptPlain, FieldUsername: "matus", FieldPassword: "pw"}, "")
	if err != nil {
		t.Fatal(err)
	}
	meta := ul.Metadata.(*UserLoginMetadata)
	if len(meta.Networks) != 2 || meta.Stay != StayAlways || meta.BouncerAuth != "sasl" {
		t.Fatalf("metadata = %+v", meta)
	}
	waitFor(t, "both networks connected", func() bool { return e.state(t, ul) == status.StateConnected })
	e.fake.deliver("1", fakeLine{source: "alice!a@example.net", cmd: "PRIVMSG", params: []string{"matus", "on libera"}}, "")
	e.fake.deliver("2", fakeLine{source: "alice!a@example.net", cmd: "PRIVMSG", params: []string{"matus", "on oftc"}}, "")
	libera := e.conversation(t, ul.ID, portalID("1", "alice"))
	oftc := e.conversation(t, ul.ID, portalID("2", "alice"))
	e.waitItem(t, libera, "libera's message", func(it *store.Item) bool { return it.Summary == "on libera" })
	e.waitItem(t, oftc, "oftc's message", func(it *store.Item) bool { return it.Summary == "on oftc" })
	if libera.ID == oftc.ID {
		t.Fatal("two networks share a conversation")
	}
	// The bouncer joins channels itself: most sends no JOIN.
	if len(e.fake.got("JOIN")) != 0 {
		t.Fatal("joined channels on a bouncer")
	}
}

// TestReplayWithoutDuplicates reconnects after a drop; a server without msgid replays the same
// messages (as ZNC does) and they are not stored twice.
func TestReplayWithoutDuplicates(t *testing.T) {
	e := startEnv(t, false)
	e.fake.locked(func() {
		delete(e.fake.caps, "message-tags")
		delete(e.fake.caps, "draft/chathistory")
		delete(e.fake.caps, "sasl")
	})
	ul, err := e.login(t, FlowServer, map[string]string{FieldHost: "", FieldTLS: OptPlain, FieldNick: "matus", FieldAuth: OptNone}, "")
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "connected", func() bool { return e.state(t, ul) == status.StateConnected })
	line := fakeLine{ts: time.Now().Add(-time.Minute).Truncate(time.Millisecond), source: "alice!a@example.net", cmd: "PRIVMSG", params: []string{"matus", "replayed"}}
	e.fake.deliver("", line, "")
	dm := e.conversation(t, ul.ID, "alice")
	e.waitItem(t, dm, "the message", func(it *store.Item) bool { return it.Summary == "replayed" })
	var conns int
	e.fake.locked(func() { conns = e.fake.conns })
	e.fake.dropAll()
	waitFor(t, "a reconnect", func() bool {
		var n int
		e.fake.locked(func() { n = e.fake.conns })
		return n > conns && e.state(t, ul) == status.StateConnected
	})
	e.fake.deliver("", line, "")
	e.fake.deliver("", fakeLine{source: "alice!a@example.net", cmd: "PRIVMSG", params: []string{"matus", "after"}}, "")
	e.waitItem(t, dm, "the new message", func(it *store.Item) bool { return it.Summary == "after" })
	n := 0
	for _, it := range e.items(dm) {
		if it.Summary == "replayed" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("replayed message stored %d times", n)
	}
}

// TestPauseWhileClosed closes a While most is open connection after the app leaves the screen,
// and opens it again when the app returns (irc.md "Battery and connection").
func TestPauseWhileClosed(t *testing.T) {
	e := startEnv(t, false)
	e.fake.locked(func() { delete(e.fake.caps, "sasl") })
	ul, err := e.login(t, FlowServer, map[string]string{FieldHost: "", FieldTLS: OptPlain, FieldNick: "matus", FieldAuth: OptNone, FieldChannels: "#most"}, "")
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "connected", func() bool { return e.state(t, ul) == status.StateConnected })
	c := ul.Client.(*IRCClient)
	if !c.HasOpenConnection() {
		t.Fatal("no open connection")
	}
	if checked, unanswered := c.Wake(context.Background()); !checked || unanswered {
		t.Fatalf("keepalive = %v %v", checked, unanswered)
	}
	e.ic.SetVisible(false)
	waitFor(t, "paused", func() bool { return e.state(t, ul) == StatePaused })
	if c.HasOpenConnection() || len(e.fake.got("QUIT")) == 0 {
		t.Fatal("still connected while paused")
	}
	e.ic.SetVisible(true)
	waitFor(t, "connected again", func() bool { return e.state(t, ul) == status.StateConnected })
	waitFor(t, "rejoined", func() bool { return len(e.fake.got("JOIN")) >= 2 })
}

// TestKeepaliveUnanswered reports an unanswered PING so the core resets the connection.
func TestKeepaliveUnanswered(t *testing.T) {
	e := startEnv(t, false)
	e.fake.locked(func() { delete(e.fake.caps, "sasl") })
	ul, err := e.login(t, FlowServer, map[string]string{FieldHost: "", FieldTLS: OptPlain, FieldNick: "matus", FieldAuth: OptNone}, "")
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "connected", func() bool { return e.state(t, ul) == status.StateConnected })
	c := ul.Client.(*IRCClient)
	e.fake.locked(func() { e.fake.dropPings = true })
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	if checked, unanswered := c.Wake(ctx); !checked || !unanswered {
		t.Fatalf("keepalive = %v %v", checked, unanswered)
	}
	var conns int
	e.fake.locked(func() { conns = e.fake.conns; e.fake.dropPings = false })
	if !c.Reset() {
		t.Fatal("no reset")
	}
	waitFor(t, "a new connection", func() bool {
		var n int
		e.fake.locked(func() { n = e.fake.conns })
		return n > conns
	})
}

// TestStartQuery starts a query with a nick without sending anything.
func TestStartQuery(t *testing.T) {
	e := startEnv(t, false)
	e.fake.locked(func() { delete(e.fake.caps, "sasl") })
	ul, err := e.login(t, FlowServer, map[string]string{FieldHost: "", FieldTLS: OptPlain, FieldNick: "matus", FieldAuth: OptNone}, "")
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "connected", func() bool { return e.state(t, ul) == status.StateConnected })
	resp, err := ul.Client.(*IRCClient).ResolveIdentifier(context.Background(), "Carol", true)
	if err != nil || resp.Chat == nil || resp.Chat.PortalKey.ID != "carol" || resp.UserID != "127.0.0.1/carol" {
		t.Fatalf("resolve = %+v, %v", resp, err)
	}
	if len(e.fake.got("PRIVMSG")) != 0 {
		t.Fatal("starting a query sent a message")
	}
	if _, err = ul.Client.(*IRCClient).ResolveIdentifier(context.Background(), "9lives", true); err == nil {
		t.Fatal("a nick may not start with a digit")
	}
}

// TestNickServIdentify signs in to NickServ after connecting; the echo of IDENTIFY, which carries
// the password, never becomes a conversation.
func TestNickServIdentify(t *testing.T) {
	ctx := context.Background()
	e := startEnv(t, false)
	e.fake.locked(func() { delete(e.fake.caps, "sasl") })
	ul, err := e.login(t, FlowServer, map[string]string{FieldHost: "", FieldTLS: OptPlain, FieldNick: "matus", FieldAuth: OptNickServ, FieldPassword: "pw"}, "")
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "IDENTIFY", func() bool {
		for _, m := range e.fake.got("PRIVMSG") {
			if m.Params[0] == "NickServ" && m.Params[1] == "IDENTIFY matus pw" {
				return true
			}
		}
		return false
	})
	time.Sleep(300 * time.Millisecond)
	native := localmx.RoomIDFor(Network, networkid.PortalKey{ID: "nickserv", Receiver: ul.ID})
	if id, _, _ := e.st.ConversationIDByNativeID(ctx, string(native)); id != 0 {
		t.Fatal("the IDENTIFY echo became a conversation")
	}
}
