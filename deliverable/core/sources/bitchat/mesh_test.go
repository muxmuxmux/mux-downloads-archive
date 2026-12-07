package bitchat

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rs/zerolog"
)

// An in-memory mesh: no Bluetooth, just links that carry frames in order.

type recorder struct {
	mu       sync.Mutex
	peers    map[PeerID]PeerInfo
	public   []string
	private  []string
	privFrom []PeerInfo
	status   map[string][]string
	nearby   int
}

func newRecorder() *recorder {
	return &recorder{peers: map[PeerID]PeerInfo{}, status: map[string][]string{}}
}

func (r *recorder) PeerSeen(p PeerInfo) { r.mu.Lock(); r.peers[p.ID] = p; r.mu.Unlock() }
func (r *recorder) PublicMessage(from PeerInfo, id, text string, ts time.Time) {
	r.mu.Lock()
	r.public = append(r.public, from.Nickname+": "+text)
	r.mu.Unlock()
}
func (r *recorder) PrivateMessage(from PeerInfo, id, text string, ts time.Time) {
	r.mu.Lock()
	r.private = append(r.private, text)
	r.privFrom = append(r.privFrom, from)
	r.mu.Unlock()
}
func (r *recorder) MessageStatus(id, status, errMsg string) {
	r.mu.Lock()
	r.status[id] = append(r.status[id], status)
	r.mu.Unlock()
}
func (r *recorder) NearbyChanged(n int) { r.mu.Lock(); r.nearby = n; r.mu.Unlock() }

func (r *recorder) snapshot(f func(r *recorder) bool) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return f(r)
}

type testNode struct {
	*Node
	name string
	rec  *recorder
	net  *testNet
}

type testNet struct {
	mu     sync.Mutex
	nodes  map[string]*testNode
	pipes  map[string]chan []byte // "from>to" → frames in order
	frames map[string]int         // frames sent per node
	mtu    int
	wg     sync.WaitGroup
}

func newTestNet(t *testing.T, mtu int, names ...string) *testNet {
	n := &testNet{nodes: map[string]*testNode{}, pipes: map[string]chan []byte{}, frames: map[string]int{}, mtu: mtu}
	for _, name := range names {
		id, err := NewIdentity(nil)
		if err != nil {
			t.Fatal(err)
		}
		rec := newRecorder()
		tn := &testNode{name: name, rec: rec, net: n}
		from := name
		tn.Node = NewNode(Options{Identity: id, Nickname: name, Events: rec, Log: zerolog.Nop(),
			JitterMin: time.Millisecond, JitterMax: 5 * time.Millisecond,
			Send: func(link string, frame []byte) { n.send(from, link, frame) }})
		n.nodes[name] = tn
		tn.Start()
	}
	t.Cleanup(n.stop)
	return n
}

// connect links two nodes both ways; each side names the link after the other node.
func (n *testNet) connect(a, b string) {
	for _, dir := range [][2]string{{a, b}, {b, a}} {
		ch := make(chan []byte, 1024)
		n.mu.Lock()
		n.pipes[dir[0]+">"+dir[1]] = ch
		n.mu.Unlock()
		to, link := n.nodes[dir[1]], dir[0]
		n.wg.Add(1)
		go func() {
			defer n.wg.Done()
			for f := range ch {
				to.Receive(link, f)
			}
		}()
	}
	n.nodes[a].LinkUp(b, n.mtu)
	n.nodes[b].LinkUp(a, n.mtu)
}

func (n *testNet) send(from, link string, frame []byte) {
	n.mu.Lock()
	ch := n.pipes[from+">"+link]
	n.frames[from]++
	n.mu.Unlock()
	if ch != nil {
		ch <- frame
	}
}

func (n *testNet) stop() {
	for _, tn := range n.nodes {
		tn.Stop()
	}
	n.mu.Lock()
	for _, ch := range n.pipes {
		close(ch)
	}
	n.pipes = map[string]chan []byte{}
	n.mu.Unlock()
	n.wg.Wait()
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func (tn *testNode) knows(other *testNode) bool {
	return tn.rec.snapshot(func(r *recorder) bool { _, ok := r.peers[other.ID()]; return ok })
}

func (tn *testNode) hasStatus(id, status string) bool {
	return tn.rec.snapshot(func(r *recorder) bool {
		for _, s := range r.status[id] {
			if s == status {
				return true
			}
		}
		return false
	})
}

func TestMeshHandshakePrivateMessageAndReceipts(t *testing.T) {
	net := newTestNet(t, 512, "alice", "bob")
	a, b := net.nodes["alice"], net.nodes["bob"]
	net.connect("alice", "bob")
	waitFor(t, "announcements", func() bool { return a.knows(b) && b.knows(a) })
	if a.Nearby() != 1 || b.Nearby() != 1 {
		t.Fatalf("nearby = %d, %d", a.Nearby(), b.Nearby())
	}

	id := NewMessageID(nil)
	a.SendPrivate(b.ID(), id, "hello bob")
	waitFor(t, "bob's private message", func() bool {
		return b.rec.snapshot(func(r *recorder) bool { return len(r.private) == 1 })
	})
	b.rec.snapshot(func(r *recorder) bool {
		if r.private[0] != "hello bob" || r.privFrom[0].ID != a.ID() || r.privFrom[0].Fingerprint != a.opts.Identity.Fingerprint() {
			t.Errorf("bob got %q from %+v", r.private[0], r.privFrom[0])
		}
		return true
	})
	waitFor(t, "delivered", func() bool { return a.hasStatus(id, "delivered") })
	if !a.hasStatus(id, "sent") {
		t.Error("never marked sent")
	}

	b.SendReadReceipts(a.ID(), []string{id})
	waitFor(t, "read", func() bool { return a.hasStatus(id, "read") })

	// The reply rides the session bob already has.
	reply := NewMessageID(nil)
	b.SendPrivate(a.ID(), reply, "hi alice")
	waitFor(t, "alice's reply", func() bool {
		return a.rec.snapshot(func(r *recorder) bool { return len(r.private) == 1 && r.private[0] == "hi alice" })
	})
	waitFor(t, "reply delivered", func() bool { return b.hasStatus(reply, "delivered") })
}

func TestMeshCrossedHandshake(t *testing.T) {
	net := newTestNet(t, 512, "alice", "bob")
	a, b := net.nodes["alice"], net.nodes["bob"]
	net.connect("alice", "bob")
	waitFor(t, "announcements", func() bool { return a.knows(b) && b.knows(a) })
	// Both start a session at once; the smaller ID stays the initiator and both messages arrive.
	a.SendPrivate(b.ID(), "A1", "from alice")
	b.SendPrivate(a.ID(), "B1", "from bob")
	waitFor(t, "both delivered", func() bool { return a.hasStatus("A1", "delivered") && b.hasStatus("B1", "delivered") })
}

func TestMeshRelayThroughThirdNode(t *testing.T) {
	net := newTestNet(t, 512, "alice", "bob", "carol")
	a, b, c := net.nodes["alice"], net.nodes["bob"], net.nodes["carol"]
	net.connect("alice", "bob")
	net.connect("bob", "carol")
	waitFor(t, "relayed announcements", func() bool { return a.knows(c) && c.knows(a) })

	id := NewMessageID(nil)
	a.SendPrivate(c.ID(), id, "via bob")
	waitFor(t, "carol's private message", func() bool {
		return c.rec.snapshot(func(r *recorder) bool { return len(r.private) == 1 && r.private[0] == "via bob" })
	})
	waitFor(t, "delivered through bob", func() bool { return a.hasStatus(id, "delivered") })
	if b.rec.snapshot(func(r *recorder) bool { return len(r.private) != 0 }) {
		t.Fatal("bob, the relay, read a private message")
	}

	if _, err := a.SendPublic("hello mesh"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "public message at carol", func() bool {
		return c.rec.snapshot(func(r *recorder) bool { return len(r.public) == 1 && r.public[0] == "alice: hello mesh" })
	})
}

func TestMeshDedupe(t *testing.T) {
	// A triangle (alice, bob, carol) where every node hears every packet twice, and dave behind bob.
	net := newTestNet(t, 512, "alice", "bob", "carol", "dave")
	net.connect("alice", "bob")
	net.connect("bob", "carol")
	net.connect("carol", "alice")
	net.connect("bob", "dave")
	a, d := net.nodes["alice"], net.nodes["dave"]
	waitFor(t, "dave hears alice", func() bool { return d.knows(a) && a.knows(d) })
	for i := 0; i < 5; i++ {
		if _, err := a.SendPublic(fmt.Sprintf("msg %d", i)); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"bob", "carol", "dave"} {
		tn := net.nodes[name]
		waitFor(t, name+" hears all", func() bool { return tn.rec.snapshot(func(r *recorder) bool { return len(r.public) >= 5 }) })
	}
	time.Sleep(300 * time.Millisecond)
	for _, name := range []string{"bob", "carol", "dave"} {
		if n := len(net.nodes[name].rec.public); n != 5 {
			t.Errorf("%s handled %d public messages, want 5", name, n)
		}
	}
	if len(a.rec.public) != 0 {
		t.Errorf("alice handled her own message %d times", len(a.rec.public))
	}
}

func TestMeshFragments(t *testing.T) {
	// Small links force fragments; the message is reassembled after a relay.
	net := newTestNet(t, 185, "alice", "bob", "carol")
	net.connect("alice", "bob")
	net.connect("bob", "carol")
	a, c := net.nodes["alice"], net.nodes["carol"]
	waitFor(t, "relayed announcements", func() bool { return a.knows(c) && c.knows(a) })
	long := strings.Repeat("The quick brown fox jumps over the lazy dog. ", 40) + "Ünïcödé ✓"
	if _, err := a.SendPublic(long); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the long message at carol", func() bool {
		return c.rec.snapshot(func(r *recorder) bool { return len(r.public) == 1 && r.public[0] == "alice: "+long })
	})
	// A long private message is split into 255-byte pieces, each its own message.
	parts := SplitPrivate(long)
	for i, p := range parts {
		a.SendPrivate(c.ID(), fmt.Sprintf("P%d", i), p)
	}
	// Relays jitter each packet, so the pieces may arrive in any order.
	want := append([]string(nil), parts...)
	sort.Strings(want)
	waitFor(t, "every piece", func() bool {
		return c.rec.snapshot(func(r *recorder) bool {
			got := append([]string(nil), r.private...)
			sort.Strings(got)
			return strings.Join(got, "|") == strings.Join(want, "|")
		})
	})
}

func TestMeshRejectsForgedAnnouncement(t *testing.T) {
	net := newTestNet(t, 512, "alice", "bob")
	a, b := net.nodes["alice"], net.nodes["bob"]
	net.connect("alice", "bob")
	waitFor(t, "announcements", func() bool { return a.knows(b) })

	// mallory claims bob's peer ID with her own keys: the ID does not match her Noise key.
	mallory, _ := NewIdentity(nil)
	ann, _ := (&Announcement{Nickname: "bob (real)", NoiseKey: mallory.NoisePublic, SigningKey: mallory.SigningPublic()}).Encode()
	p := &Packet{Version: 1, Type: TypeAnnounce, TTL: 7, Timestamp: uint64(time.Now().UnixMilli()), Sender: b.ID(), Payload: ann}
	_ = mallory.Sign(p)
	frame, _ := p.Encode(false)
	a.Receive("bob", frame)

	// And a correctly derived announcement with a bad signature.
	p2 := &Packet{Version: 1, Type: TypeAnnounce, TTL: 7, Timestamp: uint64(time.Now().UnixMilli()) + 1, Sender: mallory.PeerID(), Payload: ann}
	_ = mallory.Sign(p2)
	p2.Signature[0] ^= 0xff
	frame2, _ := p2.Encode(false)
	a.Receive("bob", frame2)

	time.Sleep(200 * time.Millisecond)
	a.rec.snapshot(func(r *recorder) bool {
		if r.peers[b.ID()].Nickname != "bob" {
			t.Errorf("bob renamed to %q", r.peers[b.ID()].Nickname)
		}
		if _, ok := r.peers[mallory.PeerID()]; ok {
			t.Error("a badly signed announcement was accepted")
		}
		return true
	})
}

func TestPadding(t *testing.T) {
	for _, n := range []int{0, 1, 100, 239, 240, 241, 600, 2032, 2033, 3000} {
		data := make([]byte, n)
		for i := range data {
			data[i] = byte(i%7 + 1)
		}
		padded := Pad(data, blockSize(n))
		if got := Unpad(padded); len(got) != n && len(padded) != n {
			t.Errorf("%d: round trip gave %d", n, len(got))
		}
	}
	p := &Packet{Version: 1, Type: TypeNoiseEncrypted, TTL: 7, Sender: PeerID{1}, Payload: []byte("x")}
	frame, _ := p.Encode(true)
	if len(frame) != 256 {
		t.Fatalf("padded noise frame is %d bytes", len(frame))
	}
	back, err := Decode(frame)
	if err != nil || string(back.Payload) != "x" {
		t.Fatalf("decode padded: %v", err)
	}
}

func TestCompressedRoundTripAndSignature(t *testing.T) {
	id, _ := NewIdentity(nil)
	text := strings.Repeat("aaaa bbbb cccc ", 30)
	p := &Packet{Version: 1, Type: TypeMessage, TTL: 7, Timestamp: 1, Sender: id.PeerID(), Payload: []byte(text)}
	if err := id.Sign(p); err != nil {
		t.Fatal(err)
	}
	frame, _ := p.Encode(false)
	if frame[11]&FlagIsCompressed == 0 {
		t.Fatal("a repetitive payload was not compressed")
	}
	back, err := Decode(frame)
	if err != nil || string(back.Payload) != text {
		t.Fatalf("decode: %v", err)
	}
	if !Verify(back, id.SigningPublic()) {
		t.Fatal("signature over a compressed packet does not verify")
	}
}
