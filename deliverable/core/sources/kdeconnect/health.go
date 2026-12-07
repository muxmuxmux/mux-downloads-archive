package kdeconnect

import (
	"errors"
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Self-healing (kdeconnect.md "Self-healing"): a supervisor reopens the TCP listener and the UDP
// discovery socket with backoff, probes the listener and announces again on interface changes.

// backoff is an exponential retry schedule; the zero value retries at once.
type backoff struct {
	fails int
	next  time.Time
}

func (b *backoff) due(now time.Time) bool { return !now.Before(b.next) }

func (b *backoff) failed(now time.Time, min, max time.Duration) time.Duration {
	d := min
	for i := 0; i < b.fails && d < max; i++ {
		d *= 2
	}
	if d > max {
		d = max
	}
	b.fails++
	b.next = now.Add(d)
	return d
}

// errClass names an error without its addresses, for logs.
func errClass(err error) string {
	if err == nil {
		return ""
	}
	var errno syscall.Errno
	if errors.As(err, &errno) {
		return errno.Error()
	}
	if errors.Is(err, net.ErrClosed) {
		return "closed"
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return "timeout"
	}
	return fmt.Sprintf("%T", err)
}

// temporaryAccept: an accept error after which the listener still works.
func temporaryAccept(err error) bool {
	var errno syscall.Errno
	if errors.As(err, &errno) {
		switch errno {
		case syscall.EMFILE, syscall.ENFILE, syscall.ENOBUFS, syscall.ENOMEM, syscall.ECONNABORTED, syscall.EINTR:
			return true
		}
	}
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

func (n *Node) listen(network, addr string) (net.Listener, error) {
	if n.opts.Listen != nil {
		return n.opts.Listen(network, addr)
	}
	return net.Listen(network, addr)
}

func (n *Node) networkKey() string {
	if n.opts.NetworkKey != nil {
		return n.opts.NetworkKey()
	}
	ifs, err := net.Interfaces()
	if err != nil {
		return "" // Android limits the list; the app reports network changes instead.
	}
	var parts []string
	for _, ifc := range ifs {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := ifc.Addrs()
		for _, a := range addrs {
			if ipn, ok := a.(*net.IPNet); ok && ipn.IP.To4() != nil {
				parts = append(parts, ifc.Name+"/"+ipn.String())
			}
		}
	}
	sort.Strings(parts)
	return strings.Join(parts, ",")
}

func (n *Node) probe(port int) error {
	if n.opts.Probe != nil {
		return n.opts.Probe(port)
	}
	c, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), 2*time.Second)
	if err != nil {
		return err
	}
	return c.Close()
}

// Reasons the supervisor runs (kdeconnect.md "Self-healing").
const (
	kickFailure  = 1 << iota // a listener or socket failed: reopen it
	kickNetwork              // the network changed: announce, probe and rebind
	kickMaintain             // returning on screen or a background wake-up: probe and repair
	kickMode                 // the app went on or off screen
)

// Timer is the supervisor's one timer; tests count them.
type Timer interface {
	C() <-chan time.Time
	Stop() bool
}

type realTimer struct{ t *time.Timer }

func (t realTimer) C() <-chan time.Time { return t.t.C }
func (t realTimer) Stop() bool          { return t.t.Stop() }

func (n *Node) newTimer(d time.Duration) Timer {
	if n.opts.NewTimer != nil {
		return n.opts.NewTimer(d)
	}
	return realTimer{time.NewTimer(d)}
}

func (n *Node) kickHealth(reasons ...int) {
	n.mu.Lock()
	h := n.health
	for _, r := range reasons {
		n.kicks |= r
	}
	if len(reasons) == 0 {
		n.kicks |= kickFailure
	}
	n.mu.Unlock()
	select {
	case h <- struct{}{}:
	default:
	}
}

// SetForeground runs the periodic check only while the app is on screen; returning checks at once.
func (n *Node) SetForeground(on bool) {
	n.mu.Lock()
	changed := n.foreground != on
	n.foreground = on
	running := n.running
	mode := n.mode
	n.mu.Unlock()
	if !changed || !running {
		return
	}
	select {
	case mode <- struct{}{}:
	default:
	}
	n.log.Info().Bool("foreground", on).Msg("KDE Connect health checks follow the app")
	if on {
		n.kickHealth(kickMode, kickMaintain)
	} else {
		n.kickHealth(kickMode)
	}
}

// NetworkChanged is a network event from the platform: announce, probe and rebind.
func (n *Node) NetworkChanged() {
	n.Announce()
	n.kickHealth(kickNetwork)
}

// Maintain probes and repairs once; Core calls it on its background wake-ups. In the background
// it also announces, at most every wakeAnnounceEvery of wall-clock time: the monotonic clock
// stops while the phone sleeps, so the stored time drops its monotonic reading.
func (n *Node) Maintain() {
	n.kickHealth(kickMaintain)
	now := n.now().Round(0)
	n.mu.Lock()
	due := !n.foreground && n.running &&
		(n.lastWakeAnnounce.IsZero() || now.Sub(n.lastWakeAnnounce) >= wakeAnnounceEvery || now.Before(n.lastWakeAnnounce))
	if due {
		n.lastWakeAnnounce = now
	}
	n.mu.Unlock()
	if due {
		n.Announce()
	}
}

type checkSet struct {
	periodic      bool
	network       bool
	full          bool
	ignoreBackoff bool
}

// supervise runs the checks when kicked and, only while on screen, every HealthInterval.
func (n *Node) supervise(stop, kick chan struct{}) {
	defer n.wg.Done()
	lastTick := time.Now()
	for {
		var timer Timer
		var tick <-chan time.Time
		if d, ok := n.nextCheck(time.Now(), lastTick); ok {
			timer = n.newTimer(d)
			tick = timer.C()
		}
		periodic, stopped := false, false
		select {
		case <-stop:
			stopped = true
		case <-tick:
			periodic = true
		case <-kick:
		}
		if timer != nil {
			timer.Stop()
		}
		if stopped {
			return
		}
		now := time.Now()
		n.mu.Lock()
		kicks, fg := n.kicks, n.foreground
		n.kicks = 0
		n.mu.Unlock()
		if periodic {
			if now.Sub(lastTick) < n.opts.HealthInterval {
				periodic = false
			} else {
				lastTick = now
			}
		}
		if kicks&kickMode != 0 && fg {
			lastTick = now
		}
		c := checkSet{periodic: periodic, network: kicks&kickNetwork != 0,
			full: periodic || kicks&(kickNetwork|kickMaintain) != 0, ignoreBackoff: !fg}
		n.checkTCP(now, c)
		n.checkUDP(now, c)
		if c.network {
			n.checkInterfaces()
		}
	}
}

func (n *Node) nextCheck(now, lastTick time.Time) (time.Duration, bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if !n.foreground || !n.running {
		return 0, false
	}
	next := lastTick.Add(n.opts.HealthInterval)
	if n.tcp == nil && n.tcpRetry.fails > 0 && n.tcpRetry.next.Before(next) {
		next = n.tcpRetry.next
	}
	if n.udp == nil && n.udpRetry.fails > 0 && n.udpRetry.fails < udpRetryFast && n.udpRetry.next.Before(next) {
		next = n.udpRetry.next
	}
	if d := next.Sub(now); d > time.Millisecond {
		return d, true
	}
	return time.Millisecond, true
}

// udpRetryFast is how many backoff retries a lost UDP socket gets on screen before only the
// periodic check retries; a port held by another app is then retried every HealthInterval.
const udpRetryFast = 6

// checkTCP reopens a failed listener and probes a running one.
func (n *Node) checkTCP(now time.Time, c checkSet) {
	n.mu.Lock()
	if !n.running {
		n.mu.Unlock()
		return
	}
	l := n.tcp
	port := n.TCPPort()
	if l != nil {
		n.mu.Unlock()
		if !c.full {
			return
		}
		if err := n.probe(port); err != nil {
			n.mu.Lock()
			n.probeFails++
			fails := n.probeFails
			n.mu.Unlock()
			n.log.Warn().Str("error", errClass(err)).Int("tcp_port", port).Int("failures", fails).Msg("KDE Connect listener self-probe failed")
			if fails >= 2 || !c.periodic {
				_ = l.Close() // the accept loop reports it and reopening follows
			}
			return
		}
		n.mu.Lock()
		recovered := n.probeFails > 0
		n.probeFails = 0
		n.mu.Unlock()
		if recovered {
			n.log.Info().Int("tcp_port", port).Msg("KDE Connect listener self-probe recovered")
		}
		return
	}
	if !c.ignoreBackoff && !n.tcpRetry.due(now) {
		n.mu.Unlock()
		return
	}
	n.mu.Unlock()
	host := ""
	network := "tcp"
	if n.opts.Loopback {
		host, network = "127.0.0.1", "tcp4"
	}
	next, err := n.listen(network, net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		next, err = n.listenTCP()
	}
	n.mu.Lock()
	if err != nil {
		wait := n.tcpRetry.failed(now, n.opts.RetryMin, n.opts.RetryMax)
		n.mu.Unlock()
		n.log.Warn().Str("error", errClass(err)).Dur("retry_in", wait).Msg("KDE Connect listener could not reopen")
		return
	}
	if !n.running {
		n.mu.Unlock()
		_ = next.Close()
		return
	}
	n.tcp = next
	newPort := next.Addr().(*net.TCPAddr).Port
	n.tcpPort.Store(int32(newPort))
	n.tcpRetry, n.probeFails = backoff{}, 0
	n.wg.Add(1)
	go n.acceptLoop(next)
	n.mu.Unlock()
	n.log.Info().Int("tcp_port", newPort).Bool("port_changed", newPort != port).Msg("KDE Connect listener reopened")
	n.Announce()
}

// checkUDP binds the discovery socket again when it was lost or taken at start.
func (n *Node) checkUDP(now time.Time, c checkSet) {
	n.mu.Lock()
	if !n.running || n.udp != nil {
		n.mu.Unlock()
		return
	}
	if !c.ignoreBackoff && (!n.udpRetry.due(now) || n.udpRetry.fails >= udpRetryFast && !c.full) {
		n.mu.Unlock()
		return
	}
	n.mu.Unlock()
	pc, err := n.listenUDP()
	n.mu.Lock()
	if err != nil {
		wait := n.udpRetry.failed(now, n.opts.RetryMin, n.opts.RetryMax)
		fails := n.udpRetry.fails
		n.mu.Unlock()
		if fails <= udpRetryFast {
			n.log.Warn().Str("error", errClass(err)).Dur("retry_in", wait).Msg("KDE Connect discovery socket could not rebind")
		}
		return
	}
	if !n.running {
		n.mu.Unlock()
		_ = pc.Close()
		return
	}
	retried := n.udpRetry.fails > 0
	n.udp = pc
	n.udpRetry = backoff{}
	n.wg.Add(1)
	go n.udpLoop(pc)
	n.mu.Unlock()
	n.log.Info().Bool("after_failures", retried).Msg("KDE Connect discovery socket bound")
	n.Announce()
}

// checkInterfaces logs a network event that changed the interfaces or their addresses.
func (n *Node) checkInterfaces() {
	key := n.networkKey()
	n.mu.Lock()
	changed := n.running && key != n.netKey
	n.netKey = key
	n.mu.Unlock()
	if changed {
		n.log.Info().Bool("has_network", key != "").Msg("KDE Connect network changed; announcing again")
	}
}
