package localsend

import (
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// failingListener is a real loopback listener whose Accept can be made to fail, as a listener
// does when the network under it goes away.
type failingListener struct {
	net.Listener
	fail chan struct{}
	once sync.Once
}

func (l *failingListener) Accept() (net.Conn, error) {
	type result struct {
		c   net.Conn
		err error
	}
	got := make(chan result, 1)
	go func() {
		c, err := l.Listener.Accept()
		got <- result{c, err}
	}()
	select {
	case r := <-got:
		return r.c, r.err
	case <-l.fail:
		return nil, errors.New("fixture: accept failed")
	}
}

func (l *failingListener) crash() { l.once.Do(func() { close(l.fail) }) }

type listenerFixture struct {
	mu        sync.Mutex
	listeners []*failingListener
	refuse    int // the next n listens fail
}

func (f *listenerFixture) listen(network, addr string) (net.Listener, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.refuse > 0 {
		f.refuse--
		return nil, errors.New("fixture: address in use")
	}
	ln, err := net.Listen(network, addr)
	if err != nil {
		return nil, err
	}
	fl := &failingListener{Listener: ln, fail: make(chan struct{})}
	f.listeners = append(f.listeners, fl)
	return fl, nil
}

func (f *listenerFixture) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.listeners)
}

func (f *listenerFixture) last() *failingListener {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.listeners[len(f.listeners)-1]
}

func reachable(port int) bool {
	c, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", itoa(port)), time.Second)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

func itoa(n int) string { return strconv.Itoa(n) }

func TestListenerCrashReopensWithBackoff(t *testing.T) {
	f := &listenerFixture{}
	peer := startPeer(t, 0, "Fictional phone", NewMemoryBus(), func(o *Options) {
		o.Listen = f.listen
		o.Foreground = true
		o.RetryMin = 5 * time.Millisecond
		o.RetryMax = 20 * time.Millisecond
	})
	port := peer.Port()
	if f.count() != 1 || !reachable(port) {
		t.Fatal("the listener did not start")
	}
	f.mu.Lock()
	f.refuse = 2 // the first reopenings fail, then backoff retries succeed
	f.mu.Unlock()
	f.last().crash()
	waitUntil(t, "listener reopened after failed retries", func() bool { return f.count() == 2 && reachable(peer.Port()) })
	if peer.Port() != port {
		t.Fatalf("reopened on another port: %d, was %d", peer.Port(), port)
	}
	// The reopened server still answers LocalSend requests; registering with oneself is refused
	// only after the server answered with this device's certificate.
	_, err := peer.register(peer.ctx, "127.0.0.1", peer.Port(), "https", "", 0)
	if err == nil || !strings.Contains(err.Error(), "this device") {
		t.Fatalf("the reopened server did not answer: %v", err)
	}
}

func TestListenerSelfProbeReopens(t *testing.T) {
	f := &listenerFixture{}
	var failing atomic.Bool
	peer := startPeer(t, 0, "Fictional phone", NewMemoryBus(), func(o *Options) {
		o.Listen = f.listen
		o.Foreground = true
		o.HealthInterval = 15 * time.Millisecond
		o.RetryMin = 5 * time.Millisecond
		o.Probe = func(port int) error {
			if failing.Load() {
				return errors.New("fixture: probe refused")
			}
			return nil
		}
	})
	time.Sleep(50 * time.Millisecond)
	if f.count() != 1 {
		t.Fatal("a healthy listener was reopened")
	}
	failing.Store(true)
	waitUntil(t, "unresponsive listener replaced", func() bool { return f.count() >= 2 })
	failing.Store(false)
	waitUntil(t, "replacement serving", func() bool { return reachable(peer.Port()) })
}

// joinFixture hands out MemoryBus members as the discovery socket and counts the joins.
type joinFixture struct {
	bus     *MemoryBus
	mu      sync.Mutex
	members []Multicast
	fail    int
}

func (j *joinFixture) join([]net.Interface) (Multicast, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.fail > 0 {
		j.fail--
		return nil, errors.New("fixture: no such device")
	}
	m := j.bus.Join("127.0.0.1")
	j.members = append(j.members, m)
	return m, nil
}

func (j *joinFixture) count() int {
	j.mu.Lock()
	defer j.mu.Unlock()
	return len(j.members)
}

func (j *joinFixture) last() Multicast {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.members[len(j.members)-1]
}

func waitAnnouncement(t *testing.T, observer Multicast, fp, what string) {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		select {
		case pkt, ok := <-observer.Packets():
			if !ok {
				t.Fatalf("%s: observer closed", what)
			}
			var got Info
			if json.Unmarshal(pkt.Data, &got) == nil && got.wantsAnswer() && got.Fingerprint == fp {
				return
			}
		case <-deadline:
			t.Fatalf("%s: no announcement", what)
		}
	}
}

func TestNetworkChangeRejoinsAndAnnounces(t *testing.T) {
	bus := NewMemoryBus()
	j := &joinFixture{bus: bus}
	var key atomic.Value
	key.Store("fixture0/1/192.0.2.10/24")
	peer := startPeer(t, 0, "Fictional laptop", bus, func(o *Options) {
		o.Multicast = nil
		o.JoinMulticast = j.join
		o.NetworkKey = func() string { return key.Load().(string) }
		o.ScanHosts = func() []string { return nil }
		o.Foreground = true
		o.HealthInterval = 15 * time.Millisecond
		o.FallbackDelay = 5 * time.Millisecond
		o.RetryMin = 5 * time.Millisecond
	})
	if j.count() != 1 {
		t.Fatalf("joins at start: %d", j.count())
	}
	time.Sleep(50 * time.Millisecond)
	if j.count() != 1 {
		t.Fatal("rejoined without a network change")
	}
	peer.saw(Device{Fingerprint: "fixture-old-route", Alias: "Fictional desktop", IP: "192.0.2.20", Port: DefaultPort, Protocol: "https"})
	observer := bus.Join("127.0.0.2")
	defer observer.Close()
	key.Store("fixture0/1/198.51.100.10/24")
	time.Sleep(50 * time.Millisecond)
	if j.count() != 1 {
		t.Fatal("interfaces were polled instead of following events")
	}
	peer.NetworkChanged()
	waitUntil(t, "rejoin after the address changed", func() bool { return j.count() == 2 })
	waitAnnouncement(t, observer, peer.Fingerprint(), "network change")
	if len(peer.Devices()) != 0 {
		t.Fatal("routes from the previous network were kept")
	}
}

func TestDiscoverySocketLossRejoins(t *testing.T) {
	bus := NewMemoryBus()
	j := &joinFixture{bus: bus}
	peer := startPeer(t, 0, "Fictional laptop", bus, func(o *Options) {
		o.Multicast = nil
		o.JoinMulticast = j.join
		o.NetworkKey = func() string { return "fixture" }
		o.Foreground = true // on screen, failed rejoins are retried with backoff
		o.HealthInterval = time.Hour
		o.RetryMin = 5 * time.Millisecond
	})
	observer := bus.Join("127.0.0.2")
	defer observer.Close()
	j.mu.Lock()
	j.fail = 2
	j.mu.Unlock()
	_ = j.last().Close() // the socket fails under the peer
	waitUntil(t, "rejoin after the socket closed", func() bool { return j.count() == 2 })
	waitAnnouncement(t, observer, peer.Fingerprint(), "socket rejoin")
}

func TestQuietDiscoveryRejoins(t *testing.T) {
	bus := NewMemoryBus()
	j := &joinFixture{bus: bus}
	startPeer(t, 0, "Fictional laptop", bus, func(o *Options) {
		o.Multicast = nil
		o.JoinMulticast = j.join
		o.NetworkKey = func() string { return "fixture" }
		o.Foreground = true
		o.HealthInterval = 10 * time.Millisecond
		o.QuietRejoin = 30 * time.Millisecond
	})
	waitUntil(t, "quiet group rejoined", func() bool { return j.count() >= 2 })
}

func TestManagedPeerAsksForMissingLink(t *testing.T) {
	var asks atomic.Int32
	peer := startPeer(t, 0, "Fictional phone", NewMemoryBus(), func(o *Options) {
		o.ManagedLink = true
		o.ScanHosts = func() []string { return nil }
		o.Foreground = true
		o.HealthInterval = 10 * time.Millisecond
		o.NeedLink = func() { asks.Add(1) }
	})
	if peer.HasLink() {
		t.Fatal("a managed peer without a link reported one")
	}
	waitUntil(t, "link requested", func() bool { return asks.Load() >= 2 })
	peer.SetDiscoveryLink(DiscoveryLink{Interface: "fixture", Index: 1, Network: 7, IPv4: netip.MustParsePrefix("127.0.0.1/24")})
	if !peer.HasLink() {
		t.Fatal("link not applied")
	}
	n := asks.Load()
	time.Sleep(50 * time.Millisecond)
	if asks.Load() != n {
		t.Fatal("kept asking for a link it has")
	}
}

func TestBackoffDoubles(t *testing.T) {
	var b backoff
	now := time.Unix(0, 0)
	var got []time.Duration
	for i := 0; i < 5; i++ {
		got = append(got, b.failed(now, time.Second, 5*time.Second))
	}
	want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 5 * time.Second, 5 * time.Second}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("backoff %v, want %v", got, want)
		}
	}
	if b.due(now) || !b.due(now.Add(5*time.Second)) {
		t.Fatal("due ignores the schedule")
	}
}

// timerCounter is a timer factory that counts the timers alive.
type timerCounter struct {
	made, live atomic.Int32
}

type countedTimer struct {
	t    *time.Timer
	c    chan time.Time
	n    *timerCounter
	once sync.Once
}

func (tc *timerCounter) new(d time.Duration) Timer {
	tc.made.Add(1)
	tc.live.Add(1)
	ct := &countedTimer{c: make(chan time.Time, 1), n: tc}
	ct.t = time.AfterFunc(d, func() {
		ct.done()
		ct.c <- time.Now()
	})
	return ct
}

func (ct *countedTimer) done()               { ct.once.Do(func() { ct.n.live.Add(-1) }) }
func (ct *countedTimer) C() <-chan time.Time { return ct.c }
func (ct *countedTimer) Stop() bool {
	stopped := ct.t.Stop()
	ct.done()
	return stopped
}

func TestBackgroundDoesNotPoll(t *testing.T) {
	var probes, keys atomic.Int32
	timers := &timerCounter{}
	bus := NewMemoryBus()
	j := &joinFixture{bus: bus}
	peer := startPeer(t, 0, "Fictional laptop", bus, func(o *Options) {
		o.Multicast = nil
		o.JoinMulticast = j.join
		o.HealthInterval = 5 * time.Millisecond
		o.QuietRejoin = 5 * time.Millisecond
		o.NewTimer = timers.new
		o.Probe = func(int) error { probes.Add(1); return nil }
		o.NetworkKey = func() string { keys.Add(1); return "fixture" }
	})
	time.Sleep(60 * time.Millisecond)
	if probes.Load() != 0 || keys.Load() != 1 || j.count() != 1 || timers.made.Load() != 0 {
		t.Fatalf("background polled: probes %d, interface checks %d, joins %d, timers %d",
			probes.Load(), keys.Load(), j.count(), timers.made.Load())
	}
	// A background wake-up probes once and arms nothing.
	peer.Maintain()
	waitUntil(t, "maintenance probe", func() bool { return probes.Load() == 1 })
	time.Sleep(30 * time.Millisecond)
	if probes.Load() != 1 || timers.made.Load() != 0 || j.count() != 1 {
		t.Fatalf("maintenance kept running: probes %d, timers %d, joins %d", probes.Load(), timers.made.Load(), j.count())
	}
}

func TestForegroundStartsAndBackgroundStopsTheProbe(t *testing.T) {
	var probes atomic.Int32
	timers := &timerCounter{}
	peer := startPeer(t, 0, "Fictional phone", NewMemoryBus(), func(o *Options) {
		o.HealthInterval = 5 * time.Millisecond
		o.NewTimer = timers.new
		o.Probe = func(int) error { probes.Add(1); return nil }
	})
	peer.SetForeground(true)
	waitUntil(t, "periodic probes on screen", func() bool { return probes.Load() >= 3 })
	peer.SetForeground(false)
	waitUntil(t, "the timer released in the background", func() bool { return timers.live.Load() == 0 })
	time.Sleep(20 * time.Millisecond) // a check already under way may finish
	n := probes.Load()
	time.Sleep(40 * time.Millisecond)
	if probes.Load() != n || timers.live.Load() != 0 {
		t.Fatalf("still probing in the background: %d -> %d, live timers %d", n, probes.Load(), timers.live.Load())
	}
}

func TestStoppedPeerHoldsNoTimer(t *testing.T) {
	timers := &timerCounter{}
	peer := startPeer(t, 0, "Fictional phone", NewMemoryBus(), func(o *Options) {
		o.Foreground = true
		o.HealthInterval = 5 * time.Millisecond
		o.NewTimer = timers.new
	})
	waitUntil(t, "the on-screen timer", func() bool { return timers.made.Load() >= 2 })
	peer.Stop()
	if live := timers.live.Load(); live != 0 {
		t.Fatalf("%d timers alive after stop", live)
	}
	made := timers.made.Load()
	time.Sleep(30 * time.Millisecond)
	if timers.made.Load() != made {
		t.Fatal("a stopped peer made a timer")
	}
}

func TestBackgroundListenerRetriesOnEvents(t *testing.T) {
	f := &listenerFixture{}
	timers := &timerCounter{}
	peer := startPeer(t, 0, "Fictional phone", NewMemoryBus(), func(o *Options) {
		o.Listen = f.listen
		o.NewTimer = timers.new
		o.RetryMin = time.Millisecond
	})
	f.mu.Lock()
	f.refuse = 2 // the previous port and the configured address both fail once
	f.mu.Unlock()
	f.last().crash()
	time.Sleep(50 * time.Millisecond)
	if f.count() != 1 || timers.made.Load() != 0 {
		t.Fatalf("background retried on a timer: listens %d, timers %d", f.count(), timers.made.Load())
	}
	peer.NetworkChanged()
	waitUntil(t, "reopened on the network event", func() bool { return f.count() == 2 && reachable(peer.Port()) })
}
