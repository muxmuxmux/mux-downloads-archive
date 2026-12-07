package kdeconnect

import (
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rs/zerolog"
)

// crashListener is a loopback listener whose Accept can be made to fail for good.
type crashListener struct {
	net.Listener
	fail chan struct{}
	once sync.Once
}

func (l *crashListener) Accept() (net.Conn, error) {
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

func (l *crashListener) crash() { l.once.Do(func() { close(l.fail) }) }

type listenFixture struct {
	mu     sync.Mutex
	opened []*crashListener
	refuse int
}

func (f *listenFixture) listen(network, addr string) (net.Listener, error) {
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
	l := &crashListener{Listener: ln, fail: make(chan struct{})}
	f.opened = append(f.opened, l)
	return l, nil
}

func (f *listenFixture) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.opened)
}

func (f *listenFixture) last() *crashListener {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.opened[len(f.opened)-1]
}

func newSupervisedPeer(t *testing.T, mod func(*Options)) *peer {
	t.Helper()
	id, err := NewIdentity(nil)
	if err != nil {
		t.Fatal(err)
	}
	rec := newRecorder()
	o := Options{Identity: id, Name: "most", DeviceType: "phone", Events: rec, Log: zerolog.Nop(), Loopback: true,
		PairTimeout: 300 * time.Millisecond, RetryMin: 5 * time.Millisecond, RetryMax: 20 * time.Millisecond}
	mod(&o)
	n, err := NewNode(o)
	if err != nil {
		t.Fatal(err)
	}
	if err = n.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(n.Stop)
	return &peer{Node: n, rec: rec, id: id}
}

func TestListenerCrashReopensAndLinks(t *testing.T) {
	f := &listenFixture{}
	phone := newSupervisedPeer(t, func(o *Options) { o.Listen = f.listen; o.Foreground = true })
	desk := newPeer(t, "Laptop", "laptop", nil, nil)
	f.mu.Lock()
	f.refuse = 2
	f.mu.Unlock()
	f.last().crash()
	waitFor(t, "the listener reopened after failed retries", func() bool { return f.count() == 2 })
	// The computer reaches the reopened listener from the next announcement.
	linkPeers(t, phone, desk)
}

func TestListenerSelfProbeReopens(t *testing.T) {
	f := &listenFixture{}
	var failing atomic.Bool
	newSupervisedPeer(t, func(o *Options) {
		o.Listen = f.listen
		o.Foreground = true
		o.HealthInterval = 15 * time.Millisecond
		o.Probe = func(int) error {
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
	waitFor(t, "the unresponsive listener replaced", func() bool { return f.count() >= 2 })
}

func TestDiscoverySocketLossRebinds(t *testing.T) {
	phone := newSupervisedPeer(t, func(o *Options) { o.Foreground = true })
	desk := newPeer(t, "Laptop", "laptop", nil, nil)
	first := phone.UDPAddr()
	phone.mu.Lock()
	_ = phone.udp.Close() // the socket fails under the node
	phone.mu.Unlock()
	waitFor(t, "the discovery socket rebound", func() bool { a := phone.UDPAddr(); return a != "" && a != first })
	// The rebound socket hears the computer's announcement and the phone connects.
	linkPeers(t, desk, phone)
}

func TestNetworkChangeAnnouncesAgain(t *testing.T) {
	observer, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer observer.Close()
	var key atomic.Value
	key.Store("fixture0/192.0.2.10/24")
	phone := newSupervisedPeer(t, func(o *Options) {
		o.Addresses = []string{observer.LocalAddr().String()}
		o.Foreground = true
		o.HealthInterval = 15 * time.Millisecond
		o.NetworkKey = func() string { return key.Load().(string) }
	})
	read := func(wait time.Duration) bool {
		buf := make([]byte, 64<<10)
		_ = observer.SetReadDeadline(time.Now().Add(wait))
		_, _, err := observer.ReadFrom(buf)
		return err == nil
	}
	if !read(time.Second) {
		t.Fatal("no announcement at start")
	}
	if read(80 * time.Millisecond) {
		t.Fatal("announced again without a network change")
	}
	key.Store("fixture0/198.51.100.10/24")
	if read(80 * time.Millisecond) {
		t.Fatal("interfaces were polled instead of following events")
	}
	phone.NetworkChanged()
	if !read(time.Second) {
		t.Fatal("no announcement after the network changed")
	}
}

func TestBackoffDoubles(t *testing.T) {
	var b backoff
	now := time.Unix(0, 0)
	want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 5 * time.Second}
	for _, w := range want {
		if got := b.failed(now, time.Second, 5*time.Second); got != w {
			t.Fatalf("backoff %v, want %v", got, w)
		}
	}
}

type timerCounter struct{ made, live atomic.Int32 }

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
	ct.t = time.AfterFunc(d, func() { ct.done(); ct.c <- time.Now() })
	return ct
}

func (ct *countedTimer) done()               { ct.once.Do(func() { ct.n.live.Add(-1) }) }
func (ct *countedTimer) C() <-chan time.Time { return ct.c }
func (ct *countedTimer) Stop() bool          { s := ct.t.Stop(); ct.done(); return s }

func TestBackgroundDoesNotPoll(t *testing.T) {
	var probes, keys atomic.Int32
	timers := &timerCounter{}
	phone := newSupervisedPeer(t, func(o *Options) {
		o.HealthInterval = 5 * time.Millisecond
		o.NewTimer = timers.new
		o.Probe = func(int) error { probes.Add(1); return nil }
		o.NetworkKey = func() string { keys.Add(1); return "fixture" }
	})
	time.Sleep(60 * time.Millisecond)
	if probes.Load() != 0 || keys.Load() != 1 || timers.made.Load() != 0 {
		t.Fatalf("background polled: probes %d, interface checks %d, timers %d", probes.Load(), keys.Load(), timers.made.Load())
	}
	phone.NetworkChanged()
	waitFor(t, "the network event's probe", func() bool { return probes.Load() == 1 && keys.Load() == 2 })
	time.Sleep(30 * time.Millisecond)
	if probes.Load() != 1 || timers.made.Load() != 0 {
		t.Fatalf("the event kept running: probes %d, timers %d", probes.Load(), timers.made.Load())
	}
}

func TestForegroundStartsAndBackgroundStopsTheProbe(t *testing.T) {
	var probes atomic.Int32
	timers := &timerCounter{}
	phone := newSupervisedPeer(t, func(o *Options) {
		o.HealthInterval = 5 * time.Millisecond
		o.NewTimer = timers.new
		o.Probe = func(int) error { probes.Add(1); return nil }
	})
	phone.SetForeground(true)
	waitFor(t, "periodic probes on screen", func() bool { return probes.Load() >= 3 })
	phone.SetForeground(false)
	waitFor(t, "the timer released", func() bool { return timers.live.Load() == 0 })
	time.Sleep(20 * time.Millisecond) // a check already under way may finish
	n := probes.Load()
	time.Sleep(40 * time.Millisecond)
	if probes.Load() != n {
		t.Fatal("still probing in the background")
	}
}

func TestStoppedNodeHoldsNoTimer(t *testing.T) {
	timers := &timerCounter{}
	phone := newSupervisedPeer(t, func(o *Options) {
		o.Foreground = true
		o.HealthInterval = 5 * time.Millisecond
		o.NewTimer = timers.new
	})
	waitFor(t, "the on-screen timer", func() bool { return timers.made.Load() >= 2 })
	phone.Stop()
	if live := timers.live.Load(); live != 0 {
		t.Fatalf("%d timers alive after stop", live)
	}
}

// durationTimers counts the timers made for one duration.
type durationTimers struct {
	all        timerCounter
	d          time.Duration
	made, live atomic.Int32
}

func (dt *durationTimers) new(d time.Duration) Timer {
	t := dt.all.new(d)
	if d != dt.d {
		return t
	}
	dt.made.Add(1)
	dt.live.Add(1)
	return &durationTimer{Timer: t, dt: dt}
}

type durationTimer struct {
	Timer
	dt   *durationTimers
	once sync.Once
}

func (t *durationTimer) Stop() bool {
	s := t.Timer.Stop()
	t.once.Do(func() { t.dt.live.Add(-1) })
	return s
}

func TestAnnouncementTimerRunsOnlyOnScreen(t *testing.T) {
	timers := &durationTimers{d: announceEvery}
	phone := newSupervisedPeer(t, func(o *Options) {
		o.Foreground = true
		o.NewTimer = timers.new
	})
	waitFor(t, "the 5-minute announcement timer on screen", func() bool { return timers.live.Load() == 1 })
	phone.SetForeground(false)
	waitFor(t, "the announcement timer released", func() bool { return timers.live.Load() == 0 })
	made := timers.made.Load()
	phone.Maintain()
	phone.NetworkChanged()
	time.Sleep(40 * time.Millisecond)
	if timers.made.Load() != made || timers.live.Load() != 0 {
		t.Fatalf("an announcement timer ran in the background: made %d, live %d", timers.made.Load()-made, timers.live.Load())
	}
	phone.SetForeground(true)
	waitFor(t, "the timer back on screen", func() bool { return timers.live.Load() == 1 })
}

func TestBackgroundStartHasNoAnnouncementTimer(t *testing.T) {
	timers := &durationTimers{d: announceEvery}
	newSupervisedPeer(t, func(o *Options) { o.NewTimer = timers.new })
	time.Sleep(40 * time.Millisecond)
	if timers.made.Load() != 0 {
		t.Fatalf("%d announcement timers in the background", timers.made.Load())
	}
}

func TestBackgroundWakeAnnouncesAtMostEvery15WallMinutes(t *testing.T) {
	observer, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer observer.Close()
	var clock atomic.Value
	clock.Store(time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC))
	advance := func(d time.Duration) { clock.Store(clock.Load().(time.Time).Add(d)) }
	phone := newSupervisedPeer(t, func(o *Options) {
		o.Addresses = []string{observer.LocalAddr().String()}
		o.Now = func() time.Time { return clock.Load().(time.Time) }
	})
	read := func(wait time.Duration) bool {
		buf := make([]byte, 64<<10)
		_ = observer.SetReadDeadline(time.Now().Add(wait))
		_, _, err := observer.ReadFrom(buf)
		return err == nil
	}
	if !read(time.Second) {
		t.Fatal("no announcement at start")
	}
	phone.Maintain()
	if !read(time.Second) {
		t.Fatal("the first background wake-up did not announce")
	}
	advance(14 * time.Minute)
	phone.Maintain()
	if read(80 * time.Millisecond) {
		t.Fatal("a wake-up announced within 15 minutes")
	}
	// The phone slept: 15 wall-clock minutes passed though almost no time ran in the process.
	advance(time.Minute)
	phone.Maintain()
	if !read(time.Second) {
		t.Fatal("a wake-up 15 wall-clock minutes later did not announce")
	}
	phone.Maintain()
	if read(80 * time.Millisecond) {
		t.Fatal("a second wake-up at the same time announced")
	}
	// A network event announces whatever the wake-up throttle says.
	phone.NetworkChanged()
	if !read(time.Second) {
		t.Fatal("no announcement after a background network event")
	}
}
