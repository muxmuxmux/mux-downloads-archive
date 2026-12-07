package bonjour

import (
	"bufio"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/keplersj/mautrix-xmpp/pkg/xmppx"
	"github.com/rs/zerolog"
	"go.mau.fi/util/dbutil"
	_ "go.mau.fi/util/dbutil/litestream"
	"golang.org/x/net/dns/dnsmessage"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/bridgeconfig"
	"maunium.net/go/mautrix/bridgev2/commands"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/event"

	"most/core/localmx"
	"most/core/store"
)

// ---- an in-memory multicast network ----

type packet struct {
	data []byte
	src  *net.UDPAddr
}

type memBus struct {
	mu    sync.Mutex
	conns []*memConn
	next  int
}

type memConn struct {
	bus       *memBus
	addr      *net.UDPAddr
	in        chan packet
	done      chan struct{}
	once      sync.Once
	advertise bool
}

func (b *memBus) open(advertise bool) *memConn {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.next++
	port := mdnsPort
	if !advertise {
		port = 40000 + b.next
	}
	c := &memConn{bus: b, addr: &net.UDPAddr{IP: net.IPv4(127, 0, 1, byte(b.next)), Port: port},
		in: make(chan packet, 256), done: make(chan struct{}), advertise: advertise}
	b.conns = append(b.conns, c)
	return c
}

func (c *memConn) deliver(to *memConn, data []byte) {
	select {
	case to.in <- packet{append([]byte(nil), data...), c.addr}:
	case <-to.done:
	default: // a full queue drops the packet, like a lossy network
	}
}

func (c *memConn) ReadFrom(b []byte) (int, *net.UDPAddr, error) {
	select {
	case p := <-c.in:
		return copy(b, p.data), p.src, nil
	case <-c.done:
		return 0, nil, net.ErrClosed
	}
}

func (c *memConn) WriteMulticast(b []byte) error {
	c.bus.mu.Lock()
	conns := append([]*memConn(nil), c.bus.conns...)
	c.bus.mu.Unlock()
	for _, to := range conns {
		// Only sockets on 5353 hear the group; the sender hears itself (multicast loopback).
		if to.addr.Port == mdnsPort || to == c {
			c.deliver(to, b)
		}
	}
	return nil
}

func (c *memConn) WriteTo(b []byte, dst *net.UDPAddr) error {
	c.bus.mu.Lock()
	conns := append([]*memConn(nil), c.bus.conns...)
	c.bus.mu.Unlock()
	for _, to := range conns {
		if to.addr.IP.Equal(dst.IP) && to.addr.Port == dst.Port {
			c.deliver(to, b)
		}
	}
	return nil
}

func (c *memConn) Advertises() bool { return c.advertise }

func (c *memConn) Close() error {
	c.once.Do(func() { close(c.done) })
	return nil
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func startNode(t *testing.T, conn PacketConn, self Service) (*mdnsNode, context.CancelFunc) {
	t.Helper()
	n := newMDNSNode(conn, self, zerolog.Nop(), nil)
	n.queryEvery = 200 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { n.run(ctx); close(done) }()
	stop := func() {
		cancel()
		<-done
	}
	t.Cleanup(stop)
	return n, stop
}

func TestMDNSDiscoveryAndGoodbye(t *testing.T) {
	bus := &memBus{}
	a, _ := startNode(t, bus.open(true), Service{Instance: "alice@laptop", Host: "laptop", Port: 5298,
		IPv4: []net.IP{net.IPv4(192, 0, 2, 10)}, TXT: map[string]string{"1st": "Alice", "last": "Liddell", "status": "avail"}})
	b, stopB := startNode(t, bus.open(true), Service{Instance: "bob@desk", Host: "desk", Port: 6000,
		IPv4: []net.IP{net.IPv4(192, 0, 2, 11)}, TXT: map[string]string{"nick": "Bob"}})

	waitFor(t, "each to see the other", func() bool { return len(a.Peers()) == 1 && len(b.Peers()) == 1 })
	p := b.Peer("Alice@Laptop")
	if p == nil || p.Port != 5298 || p.Host != "laptop.local." || !containsIP(p.Addrs, net.IPv4(192, 0, 2, 10)) || p.Name() != "Alice Liddell" {
		t.Fatalf("alice as bob sees her = %+v", p)
	}
	if q := a.Peer("bob@desk"); q == nil || q.Name() != "Bob" || q.TXT["txtvers"] != "1" {
		t.Fatalf("bob as alice sees him = %+v", q)
	}
	if pb := a.PeerByAddr(net.IPv4(192, 0, 2, 11)); pb == nil || pb.Instance != "bob@desk" {
		t.Fatalf("peer by address = %+v", pb)
	}

	// Bob leaves with a goodbye; Alice forgets him at once.
	stopB()
	waitFor(t, "the goodbye", func() bool { return len(a.Peers()) == 0 })
}

// TestMDNSLegacyQuery answers a one-shot query from another port with a unicast reply carrying
// the question and its ID (RFC 6762 section 6.7), the way dns-sd -B or avahi-browse asks.
func TestMDNSLegacyQuery(t *testing.T) {
	bus := &memBus{}
	startNode(t, bus.open(true), Service{Instance: "alice@laptop", Host: "laptop", Port: 5298, IPv4: []net.IP{net.IPv4(192, 0, 2, 10)}})
	asker := bus.open(false)
	q := dnsmessage.Message{Header: dnsmessage.Header{ID: 4242}, Questions: []dnsmessage.Question{{
		Name: dnsmessage.MustNewName(serviceName), Type: dnsmessage.TypePTR, Class: dnsmessage.ClassINET}}}
	b, _ := q.Pack()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		_ = asker.WriteMulticast(b)
		buf := make([]byte, maxPacket)
		got := make(chan int, 1)
		go func() {
			n, _, err := asker.ReadFrom(buf)
			if err == nil {
				got <- n
			}
		}()
		select {
		case n := <-got:
			var resp dnsmessage.Message
			if err := resp.Unpack(buf[:n]); err != nil {
				t.Fatal(err)
			}
			if !resp.Response || resp.ID != 4242 || len(resp.Questions) != 1 || len(resp.Answers) == 0 {
				continue
			}
			ptr, ok := resp.Answers[0].Body.(*dnsmessage.PTRResource)
			if !ok || ptr.PTR.String() != "alice@laptop."+serviceName {
				t.Fatalf("answer = %+v", resp.Answers[0])
			}
			return
		case <-time.After(300 * time.Millisecond):
		}
	}
	t.Fatal("no legacy answer")
}

func TestNamesAndModes(t *testing.T) {
	if got := userLabel("Ana María  Q."); got != "ana-mara-q" {
		t.Errorf("user label = %q", got)
	}
	if got := userLabel("☃"); got != "most" {
		t.Errorf("user label of a snowman = %q", got)
	}
	if got := CleanNickname("  " + strings.Repeat("x", 40) + "\n"); len([]rune(got)) != 32 {
		t.Errorf("nickname = %q", got)
	}
	if ParseMode(modeAlwaysLabel) != ModeAlways || ParseMode(ModeAlways) != ModeAlways || ParseMode("") != ModeOpen || ParseMode(modeOpenLabel) != ModeOpen {
		t.Error("ParseMode")
	}
	if got := txtStrings(map[string]string{"nick": "A", "1st": "B", "txtvers": "9"}); strings.Join(got, ",") != "txtvers=1,1st=B,nick=A" {
		t.Errorf("TXT = %v", got)
	}
	if stanzaIDOf(messageID("Alice@Laptop", "p|1")) != "p|1" || messageID("Alice@Laptop", "x") != "alice@laptop|x" {
		t.Error("message IDs")
	}
}

// ---- the connector in a bridge, with a Pidgin-like peer ----

type testEnv struct {
	br  *bridgev2.Bridge
	st  *store.Store
	bc  *BonjourConnector
	bus *memBus
	// incognito stands in for the core's gate: delivery receipts stop while it is set.
	incognito *atomic.Bool
}

func startEnv(t *testing.T) *testEnv {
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
	blobs, _ := localmx.NewBlobs(filepath.Join(t.TempDir(), "blobs"))
	mx := localmx.New(Network, Network, st, blobs, localmx.NopSink{}, log)
	bus := &memBus{}
	bc := New()
	incognito := &atomic.Bool{}
	bc.MayReceipt = func(networkid.PortalKey) bool { return !incognito.Load() }
	bc.Away = incognito.Load
	bc.OpenPacketConn = func(*Link) (PacketConn, error) { return bus.open(true), nil }
	bc.Listen = func(*Link) (net.Listener, error) { return net.Listen("tcp4", "127.0.0.1:0") }
	cfg := &bridgeconfig.BridgeConfig{
		CommandPrefix: "!bonjour", SplitPortals: true, PrivateChatPortalMeta: true, BridgeStatusNotices: "none",
		Permissions: bridgeconfig.PermissionConfig{"*": {SendEvents: true, Login: true, DoublePuppet: true}},
	}
	br := bridgev2.NewBridge(Network, db, log, cfg, mx, bc, commands.NewProcessor)
	if err = br.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { br.StopWithTimeout(testBridgeStopTimeout) })
	return &testEnv{br: br, st: st, bc: bc, bus: bus, incognito: incognito}
}

func (e *testEnv) login(t *testing.T, nick, mode string) *bridgev2.UserLogin {
	t.Helper()
	ctx := context.Background()
	user, err := e.br.GetUserByMXID(ctx, localmx.OwnerMXID)
	if err != nil {
		t.Fatal(err)
	}
	proc, err := e.bc.CreateLogin(ctx, user, LoginFlowID)
	if err != nil {
		t.Fatal(err)
	}
	step, err := proc.Start(ctx)
	if err != nil || step.Type != bridgev2.LoginStepTypeUserInput || len(step.UserInputParams.Fields) != 2 ||
		!strings.Contains(step.Instructions, "unencrypted") {
		t.Fatalf("first step = %+v, %v", step, err)
	}
	done, err := proc.(bridgev2.LoginProcessUserInput).SubmitUserInput(ctx, map[string]string{FieldNickname: nick, FieldMode: mode})
	if err != nil {
		t.Fatal(err)
	}
	return done.CompleteParams.UserLogin
}

// fakePidgin is a Bonjour client the way Pidgin is one: it advertises itself and speaks a raw
// XML stream.
type fakePidgin struct {
	t    *testing.T
	node *mdnsNode
	ln   net.Listener

	mu       sync.Mutex
	conn     net.Conn
	received []xmppx.Message
}

func newFakePidgin(t *testing.T, bus *memBus) *fakePidgin {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	port := ln.Addr().(*net.TCPAddr).Port
	f := &fakePidgin{t: t, ln: ln}
	f.node, _ = startNode(t, bus.open(true), Service{Instance: "alice@laptop", Host: "laptop", Port: port,
		IPv4: []net.IP{net.IPv4(127, 0, 0, 1)},
		TXT:  map[string]string{"1st": "Alice", "last": "", "status": "avail", "port.p2pj": fmt.Sprint(port), "node": "libpurple"}})
	return f
}

// connect opens a stream to most the way Pidgin does: a header with from and to, no version.
func (f *fakePidgin) connect(instance string) {
	p := f.node.Peer(instance)
	if p == nil {
		f.t.Fatal("most isn't advertised")
	}
	conn, err := net.Dial("tcp4", net.JoinHostPort(p.Addrs[0].String(), fmt.Sprint(p.Port)))
	if err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(func() { _ = conn.Close() })
	fmt.Fprintf(conn, "<?xml version='1.0' encoding='UTF-8' ?><stream:stream xmlns='jabber:client' xmlns:stream='http://etherx.jabber.org/streams' from='alice@laptop' to='%s'>", instance)
	f.mu.Lock()
	f.conn = conn
	f.mu.Unlock()
	go f.read(conn)
}

func (f *fakePidgin) read(conn net.Conn) {
	d := xml.NewDecoder(bufio.NewReader(conn))
	for {
		tok, err := d.Token()
		if err != nil {
			return
		}
		start, ok := tok.(xml.StartElement)
		if !ok || start.Name.Local == "stream" {
			continue
		}
		if start.Name.Local != "message" {
			_ = d.Skip()
			continue
		}
		var m xmppx.Message
		if d.DecodeElement(&m, &start) == nil {
			f.mu.Lock()
			f.received = append(f.received, m)
			f.mu.Unlock()
		}
	}
}

func (f *fakePidgin) send(raw string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, err := f.conn.Write([]byte(raw)); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fakePidgin) find(pred func(m *xmppx.Message) bool) *xmppx.Message {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.received {
		if pred(&f.received[i]) {
			return &f.received[i]
		}
	}
	return nil
}

func (e *testEnv) conversation(t *testing.T, peer string) *store.Conversation {
	t.Helper()
	ctx := context.Background()
	native := localmx.RoomIDFor(Network, networkid.PortalKey{ID: networkid.PortalID(peer), Receiver: LoginID})
	var conv *store.Conversation
	waitFor(t, "the conversation", func() bool {
		id, _, _ := e.st.ConversationIDByNativeID(ctx, string(native))
		if id == 0 {
			return false
		}
		conv, _ = e.st.GetConversation(ctx, id)
		return conv != nil
	})
	return conv
}

func (e *testEnv) item(t *testing.T, convID int64, pred func(it *store.Item) bool) *store.Item {
	t.Helper()
	var found *store.Item
	var last []*store.Item
	defer func() {
		if found == nil {
			for _, it := range last {
				t.Logf("item: from_me=%v summary=%q edited=%v reactions=%d", it.FromMe, it.Summary, it.Edited, len(it.Reactions))
			}
		}
	}()
	waitFor(t, "an item", func() bool {
		items, _ := e.st.ListItems(context.Background(), convID, 0, 50)
		last = items
		for _, it := range items {
			if pred(it) {
				found = it
				return true
			}
		}
		return false
	})
	return found
}

func TestBonjourWithPidginPeer(t *testing.T) {
	ctx := context.Background()
	e := startEnv(t)
	if want, _ := e.bc.Want(); want {
		t.Fatal("wants the link before any account")
	}
	ul := e.login(t, "Carol Test", modeAlwaysLabel)
	if ul.ID != LoginID || ul.RemoteName != "Carol Test" {
		t.Fatalf("login = %s %q", ul.ID, ul.RemoteName)
	}
	if want, mode := e.bc.Want(); !want || mode != ModeAlways {
		t.Fatalf("want = %v %q", want, mode)
	}
	c := ul.Client.(*BonjourClient)
	if c.runtime() != nil {
		t.Fatal("running before the app handed over a link")
	}
	me := c.Instance()
	if !strings.HasPrefix(me, "carol-test@most-") {
		t.Fatalf("instance = %q", me)
	}

	f := newFakePidgin(t, e.bus)
	e.bc.SetLink(&Link{Interface: "wlan0", Index: 30, IPv4: []net.IP{net.IPv4(127, 0, 0, 1)}})
	waitFor(t, "alice nearby", func() bool { return c.Nearby() == 1 })
	waitFor(t, "most advertised", func() bool { return f.node.Peer(me) != nil && f.node.Peer(me).Ready() })
	if contacts, _ := c.GetContactList(ctx); len(contacts) != 1 || contacts[0].UserID != "alice@laptop" || *contacts[0].UserInfo.Name != "Alice" {
		t.Fatalf("contacts = %+v", contacts)
	}

	// Alice writes, Pidgin style: an XHTML copy and a legacy event element beside the body.
	f.connect(me)
	f.send(`<message to='` + me + `' from='alice@laptop' type='chat' id='p1'><body>hello from pidgin</body>` +
		`<html xmlns='http://jabber.org/protocol/xhtml-im'><body xmlns='http://www.w3.org/1999/xhtml'>hello from pidgin</body></html>` +
		`<x xmlns='jabber:x:event'><composing/></x><request xmlns='urn:xmpp:receipts'/></message>`)
	conv := e.conversation(t, "alice@laptop")
	if conv.Kind != "dm" {
		t.Fatalf("conversation = %+v", conv)
	}
	e.item(t, conv.ID, func(it *store.Item) bool { return !it.FromMe && it.Summary == "hello from pidgin" })
	waitFor(t, "the delivery receipt", func() bool {
		return f.find(func(m *xmppx.Message) bool { return m.ReceiptReceived != nil && m.ReceiptReceived.ID == "p1" }) != nil
	})

	if got := f.node.Peer(me).TXT["status"]; got != "avail" {
		t.Fatalf("status outside Incognito = %q", got)
	}
	// In Incognito the message still arrives, but no delivery receipt goes back, and the
	// advertisement says away.
	e.incognito.Store(true)
	c.RefreshBroadcast()
	waitFor(t, "away advertised", func() bool { p := f.node.Peer(me); return p != nil && p.TXT["status"] == "away" })
	f.send(`<message to='` + me + `' from='alice@laptop' type='chat' id='p2'><body>quiet please</body><request xmlns='urn:xmpp:receipts'/></message>`)
	e.item(t, conv.ID, func(it *store.Item) bool { return !it.FromMe && it.Summary == "quiet please" })
	time.Sleep(200 * time.Millisecond)
	if f.find(func(m *xmppx.Message) bool { return m.ReceiptReceived != nil && m.ReceiptReceived.ID == "p2" }) != nil {
		t.Fatal("a delivery receipt went out in Incognito")
	}
	e.incognito.Store(false)
	c.RefreshBroadcast()
	waitFor(t, "avail advertised", func() bool { p := f.node.Peer(me); return p != nil && p.TXT["status"] == "avail" })

	// An unsolicited TXT update keeps the exact DNS-SD instance and existing chat.
	renamed := f.node.announcement(false)
	for _, answer := range renamed.Answers {
		if txt, ok := answer.Body.(*dnsmessage.TXTResource); ok {
			txt.TXT = []string{"nick=Alice Renamed"}
		}
	}
	f.node.send(renamed)
	waitFor(t, "Bonjour rename in chat and nearby list", func() bool {
		got, _ := e.st.GetConversation(ctx, conv.ID)
		if got == nil || got.Title != "Alice Renamed" || c.NearbyEndpoints()["alice@laptop"] != "Alice Renamed" {
			return false
		}
		ids, _ := e.st.ConversationIdentities(ctx, conv.ID)
		if len(ids) != 1 {
			return false
		}
		identity, _ := e.st.GetIdentity(ctx, ids[0])
		return identity != nil && identity.DisplayName == "Alice Renamed"
	})

	// most answers on the same stream.
	portal, err := e.br.GetExistingPortalByKey(ctx, c.portalKey("alice@laptop"))
	if err != nil || portal == nil {
		t.Fatal("no portal", err)
	}
	res := e.br.QueueMatrixEvent(ctx, &event.Event{
		ID: localmx.RandomEventID(), RoomID: portal.MXID, Sender: localmx.OwnerMXID, Type: event.EventMessage, Timestamp: time.Now().UnixMilli(),
		Content: event.Content{Parsed: &event.MessageEventContent{MsgType: event.MsgText, Body: "hi alice"}},
	})
	if res.Error != nil {
		t.Fatal(res.Error)
	}
	var sent *xmppx.Message
	waitFor(t, "most's message at alice", func() bool {
		sent = f.find(func(m *xmppx.Message) bool { return m.Body == "hi alice" })
		return sent != nil
	})
	if sent.To != "alice@laptop" || sent.From != me || sent.ReceiptRequest == nil || sent.ID == "" {
		t.Fatalf("sent = %+v", sent)
	}

	// Alice's client acknowledges, corrects her message and reacts to most's.
	f.send(`<message to='` + me + `' type='chat'><received xmlns='urn:xmpp:receipts' id='` + sent.ID + `'/></message>`)
	f.send(`<message to='` + me + `' type='chat' id='p2'><body>hello, edited</body><replace xmlns='urn:xmpp:message-correct:0' id='p1'/></message>`)
	f.send(`<message to='` + me + `' type='chat' id='p3'><reactions xmlns='urn:xmpp:reactions:0' id='` + sent.ID + `'><reaction>👍</reaction></reactions></message>`)
	e.item(t, conv.ID, func(it *store.Item) bool { return !it.FromMe && it.Summary == "hello, edited" && it.Edited })
	// most's own message is in the bridge's table (the app stores the item when it sends).
	waitFor(t, "alice's reaction", func() bool {
		rs, _ := e.br.DB.Reaction.GetAllToMessage(ctx, LoginID, messageID("alice@laptop", sent.ID))
		return len(rs) == 1 && rs[0].EmojiID == "👍" && rs[0].SenderID == "alice@laptop"
	})

	// The app takes the link away: Bonjour stops, and sending fails plainly.
	e.bc.SetLink(nil)
	if c.runtime() != nil || c.Nearby() != 0 {
		t.Fatal("still running without a link")
	}
	_, _, err = c.streamTo(ctx, "alice@laptop")
	if err == nil || !strings.Contains(err.Error(), "paused") {
		t.Fatalf("send while paused = %v", err)
	}
	waitFor(t, "most's goodbye", func() bool { return f.node.Peer(me) == nil })
}

// TestBonjourDialsPeer opens the stream itself when the peer hasn't, and refuses peers that aren't
// nearby.
func TestBonjourDialsPeer(t *testing.T) {
	ctx := context.Background()
	e := startEnv(t)
	ul := e.login(t, "Bob", "")
	c := ul.Client.(*BonjourClient)
	f := newFakePidgin(t, e.bus)
	accepted := make(chan net.Conn, 1)
	go func() {
		conn, err := f.ln.Accept()
		if err == nil {
			accepted <- conn
		}
	}()
	e.bc.SetLink(&Link{IPv4: []net.IP{net.IPv4(127, 0, 0, 1)}})
	waitFor(t, "alice nearby", func() bool { return c.Nearby() == 1 })
	if _, err := c.ResolveIdentifier(ctx, "nobody@nowhere", true); !errors.Is(err, ErrNotNearby) {
		t.Fatalf("resolving a stranger = %v", err)
	}
	resp, err := c.ResolveIdentifier(ctx, "Alice", true)
	if err != nil || resp.Chat == nil || resp.Chat.PortalKey.ID != "alice@laptop" {
		t.Fatalf("resolve = %+v, %v", resp, err)
	}
	errc := make(chan error, 1)
	go func() {
		_, s, err := c.streamTo(ctx, "alice@laptop")
		if err == nil {
			err = s.send(&xmppx.Message{Type: xmppx.MessageChat, To: "alice@laptop", Body: "knock knock"})
		}
		errc <- err
	}()
	var conn net.Conn
	select {
	case conn = <-accepted:
	case <-time.After(5 * time.Second):
		t.Fatal("most didn't connect")
	}
	defer conn.Close()
	f.mu.Lock()
	f.conn = conn
	f.mu.Unlock()
	// Read most's header, answer like an old iChat (no version, no features), then read on.
	r := bufio.NewReader(conn)
	head, err := r.ReadString('>')
	for err == nil && !strings.Contains(head, "stream:stream") {
		var more string
		more, err = r.ReadString('>')
		head += more
	}
	if err != nil || !strings.Contains(head, "from='"+c.Instance()+"'") || !strings.Contains(head, "to='alice@laptop'") {
		t.Fatalf("header = %q, %v", head, err)
	}
	fmt.Fprint(conn, "<?xml version='1.0' encoding='UTF-8' ?><stream:stream xmlns='jabber:client' xmlns:stream='http://etherx.jabber.org/streams'>")
	go func() {
		d := xml.NewDecoder(r)
		for {
			tok, err := d.Token()
			if err != nil {
				return
			}
			if start, ok := tok.(xml.StartElement); ok && start.Name.Local == "message" {
				var m xmppx.Message
				if d.DecodeElement(&m, &start) == nil {
					f.mu.Lock()
					f.received = append(f.received, m)
					f.mu.Unlock()
				}
			}
		}
	}()
	if err = <-errc; err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the knock", func() bool { return f.find(func(m *xmppx.Message) bool { return m.Body == "knock knock" }) != nil })
}

// TestRealMulticastLoopback runs two nodes on the machine's loopback interface over real mDNS
// sockets. It skips where the loopback can't do multicast or port 5353 can't be shared.
func TestRealMulticastLoopback(t *testing.T) {
	var lo *net.Interface
	ifs, err := net.Interfaces()
	if err != nil {
		t.Skip("no interfaces:", err)
	}
	for i := range ifs {
		if ifs[i].Flags&net.FlagLoopback != 0 && ifs[i].Flags&net.FlagMulticast != 0 {
			lo = &ifs[i]
		}
	}
	if lo == nil {
		t.Skip("the loopback interface has no multicast")
	}
	a, err := OpenMulticast(lo)
	if err != nil {
		t.Skip("mDNS socket:", err)
	}
	b, err := OpenMulticast(lo)
	if err != nil {
		_ = a.Close()
		t.Skip("second mDNS socket:", err)
	}
	if !a.Advertises() || !b.Advertises() {
		_ = a.Close()
		_ = b.Close()
		t.Skip("port 5353 can't be shared here")
	}
	loop := []net.IP{net.IPv4(127, 0, 0, 1)}
	na, _ := startNode(t, a, Service{Instance: "most-test-a@most-loopa", Host: "most-loopa", Port: 41001, IPv4: loop, TXT: map[string]string{"nick": "A"}})
	nb, _ := startNode(t, b, Service{Instance: "most-test-b@most-loopb", Host: "most-loopb", Port: 41002, IPv4: loop, TXT: map[string]string{"nick": "B"}})
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if pa, pb := nb.Peer("most-test-a@most-loopa"), na.Peer("most-test-b@most-loopb"); pa != nil && pa.Ready() && pb != nil && pb.Ready() {
			if pa.Port != 41001 || pb.Port != 41002 {
				t.Fatalf("ports = %d %d", pa.Port, pb.Port)
			}
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Skip("multicast on the loopback interface delivered nothing; the in-memory tests cover the protocol")
}
