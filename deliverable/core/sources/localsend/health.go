package localsend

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

// Self-healing (localsend.md "Self-healing"): a supervisor reopens the transfer listener and the
// discovery socket with backoff, probes the listener, rejoins a quiet group and follows interface
// changes where no managed link supplies them.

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

func (p *Peer) listen(network, addr string) (net.Listener, error) {
	if p.opt.Listen != nil {
		return p.opt.Listen(network, addr)
	}
	return net.Listen(network, addr)
}

func (p *Peer) joinMulticast(interfaces []net.Interface) (Multicast, error) {
	if p.opt.JoinMulticast != nil {
		return p.opt.JoinMulticast(interfaces)
	}
	return listenUDP(MulticastGroup, DefaultPort, interfaces)
}

func (p *Peer) networkKey() string {
	if p.opt.NetworkKey != nil {
		return p.opt.NetworkKey()
	}
	return interfacesKey()
}

// interfacesKey lists the multicast interfaces with their IPv4 addresses, sorted.
func interfacesKey() string {
	var parts []string
	for _, ifi := range multicastInterfaces() {
		addrs, _ := ifi.Addrs()
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil {
				parts = append(parts, ifi.Name+"/"+strconv.Itoa(ifi.Index)+"/"+n.String())
			}
		}
	}
	sort.Strings(parts)
	return strings.Join(parts, ",")
}

func (p *Peer) probe(port int) error {
	if p.opt.Probe != nil {
		return p.opt.Probe(port)
	}
	c, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), 2*time.Second)
	if err != nil {
		return err
	}
	return c.Close()
}

// Reasons the supervisor runs (localsend.md "Self-healing").
const (
	kickFailure  = 1 << iota // a listener or socket failed: reopen it
	kickNetwork              // the network changed: rejoin, announce and probe
	kickMaintain             // returning on screen or a background wake-up: probe and repair
	kickMode                 // the app went on or off screen: start or stop the periodic check
)

// Timer is the supervisor's one timer; tests count them.
type Timer interface {
	C() <-chan time.Time
	Stop() bool
}

type realTimer struct{ t *time.Timer }

func (t realTimer) C() <-chan time.Time { return t.t.C }
func (t realTimer) Stop() bool          { return t.t.Stop() }

func (p *Peer) newTimer(d time.Duration) Timer {
	if p.opt.NewTimer != nil {
		return p.opt.NewTimer(d)
	}
	return realTimer{time.NewTimer(d)}
}

// kickHealth runs the supervisor now for the reasons given.
func (p *Peer) kickHealth(reasons ...int) {
	p.mu.Lock()
	for _, r := range reasons {
		p.kicks |= r
	}
	if len(reasons) == 0 {
		p.kicks |= kickFailure
	}
	p.mu.Unlock()
	select {
	case p.health <- struct{}{}:
	default:
	}
}

// SetForeground starts the periodic check while the app is on screen and stops it in the
// background, where only events run the checks. Returning on screen checks at once.
func (p *Peer) SetForeground(on bool) {
	p.mu.Lock()
	changed := p.foreground != on
	p.foreground = on
	p.mu.Unlock()
	if !changed {
		return
	}
	p.log.Info().Bool("foreground", on).Msg("LocalSend health checks follow the app")
	if on {
		p.kickHealth(kickMode, kickMaintain)
	} else {
		p.kickHealth(kickMode)
	}
}

// NetworkChanged is a network event from the platform: rejoin, announce and probe.
func (p *Peer) NetworkChanged() { p.kickHealth(kickNetwork) }

// Maintain probes and repairs once; Core calls it on its background wake-ups.
func (p *Peer) Maintain() { p.kickHealth(kickMaintain) }

// supervise runs the checks when kicked and, only while on screen, every HealthInterval. In the
// background and once stopped it holds no timer.
func (p *Peer) supervise() {
	defer p.wg.Done()
	lastTick := time.Now()
	for {
		var timer Timer
		var tick <-chan time.Time
		if d, ok := p.nextCheck(time.Now(), lastTick); ok {
			timer = p.newTimer(d)
			tick = timer.C()
		}
		periodic := false
		select {
		case <-p.ctx.Done():
		case <-tick:
			periodic = true
		case <-p.health:
		}
		if timer != nil {
			timer.Stop()
		}
		if p.ctx.Err() != nil {
			return
		}
		now := time.Now()
		p.mu.Lock()
		kicks, fg := p.kicks, p.foreground
		p.kicks = 0
		p.mu.Unlock()
		if periodic {
			if now.Sub(lastTick) < p.opt.HealthInterval {
				periodic = false // an early retry, not the periodic check
			} else {
				lastTick = now
			}
		}
		if kicks&kickMode != 0 && fg {
			lastTick = now
		}
		p.check(now, checkSet{
			periodic: periodic,
			network:  kicks&kickNetwork != 0,
			full:     periodic || kicks&(kickNetwork|kickMaintain) != 0,
			// In the background only events run checks, so a retry need not wait for its backoff.
			ignoreBackoff: !fg,
		})
	}
}

type checkSet struct {
	periodic      bool // the on-screen check: also the quiet-group rejoin
	network       bool // a network event
	full          bool // probe, rejoin and ask for a link, beyond repairing failures
	ignoreBackoff bool
}

// nextCheck is the earlier of the next periodic check and a due retry, only while on screen.
func (p *Peer) nextCheck(now, lastTick time.Time) (time.Duration, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.foreground || p.stopped {
		return 0, false
	}
	next := lastTick.Add(p.opt.HealthInterval)
	if p.ln == nil && p.listenRetry.fails > 0 && p.listenRetry.next.Before(next) {
		next = p.listenRetry.next
	}
	if p.mc == nil && p.opt.Multicast == nil && p.joinRetry.fails > 0 && p.joinRetry.next.Before(next) {
		next = p.joinRetry.next
	}
	d := next.Sub(now)
	if d < time.Millisecond {
		d = time.Millisecond
	}
	return d, true
}

func (p *Peer) check(now time.Time, c checkSet) {
	p.checkListener(now, c)
	if c.network && !p.opt.ManagedLink {
		p.checkInterfaces()
	}
	p.checkDiscovery(now, c)
}

// checkListener reopens a failed listener and probes a running one.
func (p *Peer) checkListener(now time.Time, c checkSet) {
	p.mu.Lock()
	if p.stopped {
		p.mu.Unlock()
		return
	}
	ln, port := p.ln, p.port
	if ln != nil {
		p.mu.Unlock()
		if !c.full {
			return
		}
		if err := p.probe(port); err != nil {
			p.mu.Lock()
			p.probeFails++
			fails := p.probeFails
			p.mu.Unlock()
			p.log.Warn().Str("error", errClass(err)).Int("port", port).Int("failures", fails).Msg("LocalSend listener self-probe failed")
			if fails >= 2 || !c.periodic {
				// Serving ends with the listener; its goroutine reports it and reopening follows.
				// Outside the on-screen check there is no second probe soon, so one failure decides.
				_ = ln.Close()
			}
			return
		}
		p.mu.Lock()
		if p.probeFails > 0 {
			p.log.Info().Int("port", port).Msg("LocalSend listener self-probe recovered")
		}
		p.probeFails = 0
		p.mu.Unlock()
		return
	}
	if !c.ignoreBackoff && !p.listenRetry.due(now) {
		p.mu.Unlock()
		return
	}
	p.mu.Unlock()
	next, err := p.reopenListener(port)
	p.mu.Lock()
	if err != nil {
		wait := p.listenRetry.failed(now, p.opt.RetryMin, p.opt.RetryMax)
		p.mu.Unlock()
		p.log.Warn().Str("error", errClass(err)).Dur("retry_in", wait).Msg("LocalSend listener could not reopen")
		return
	}
	if p.stopped {
		p.mu.Unlock()
		_ = next.Close()
		return
	}
	newPort := next.Addr().(*net.TCPAddr).Port
	p.port = newPort
	p.probeFails = 0
	p.listenRetry = backoff{}
	p.serveLocked(next)
	p.mu.Unlock()
	p.log.Info().Int("port", newPort).Bool("port_changed", newPort != port).Msg("LocalSend listener reopened")
	if newPort != port {
		p.Announce()
	}
}

// reopenListener prefers the previous port, then the configured address, then any free port.
func (p *Peer) reopenListener(port int) (net.Listener, error) {
	host := ""
	if p.opt.ListenAddr != "" {
		if h, _, err := net.SplitHostPort(p.opt.ListenAddr); err == nil {
			host = h
		}
	}
	ln, err := p.listen("tcp", net.JoinHostPort(host, strconv.Itoa(port)))
	if err == nil {
		return ln, nil
	}
	if p.opt.ListenAddr != "" {
		return p.listen("tcp", p.opt.ListenAddr)
	}
	return p.listen("tcp", ":0")
}

// checkInterfaces follows a reported network change where no managed link describes it. An event
// that leaves the interfaces and addresses unchanged only announces again.
func (p *Peer) checkInterfaces() {
	key := p.networkKey()
	p.mu.Lock()
	if p.stopped {
		p.mu.Unlock()
		return
	}
	if key == p.netKey {
		p.mu.Unlock()
		p.Announce()
		return
	}
	p.netKey = key
	p.linkEpoch++
	p.devices = map[string]*Device{}
	p.announceSent, p.announceReceived, p.lastConfirmed = time.Time{}, time.Time{}, time.Time{}
	if p.opt.Multicast == nil && p.mc != nil {
		_ = p.mc.Close()
		p.mc = nil
	}
	p.joinRetry = backoff{}
	p.mu.Unlock()
	p.log.Info().Bool("has_network", key != "").Msg("LocalSend network changed; rejoining discovery")
	p.discoveryChanged()
	p.refresh(false)
}

// checkDiscovery rejoins a lost or quiet group and asks for a missing managed link.
func (p *Peer) checkDiscovery(now time.Time, c checkSet) {
	p.mu.Lock()
	if p.stopped {
		p.mu.Unlock()
		return
	}
	if p.opt.ManagedLink && !p.link.IPv4.IsValid() {
		first := !p.waitingLink
		p.waitingLink = true
		p.mu.Unlock()
		if c.full || first {
			if first {
				p.log.Info().Msg("LocalSend waiting for a Wi-Fi link; asking the app")
			}
			if p.opt.NeedLink != nil {
				p.opt.NeedLink()
			}
		}
		return
	}
	if p.opt.Multicast != nil {
		p.mu.Unlock()
		return
	}
	if p.mc == nil {
		if !c.ignoreBackoff && !p.joinRetry.due(now) {
			p.mu.Unlock()
			return
		}
		retried := p.joinRetry.fails > 0
		err := p.tryRejoinLocked()
		if err == nil && p.mc == nil {
			// Nothing to join on (no interface yet); the next network event tries again.
			p.mu.Unlock()
			return
		}
		if err != nil {
			wait := p.joinRetry.failed(now, p.opt.RetryMin, p.opt.RetryMax)
			p.mu.Unlock()
			p.log.Warn().Str("error", errClass(err)).Dur("retry_in", wait).Msg("LocalSend discovery could not rejoin")
			return
		}
		p.mu.Unlock()
		p.log.Info().Bool("after_failures", retried).Msg("LocalSend discovery rejoined")
		p.Announce()
		return
	}
	if c.network {
		// The link change or checkInterfaces already announced.
		p.mu.Unlock()
		return
	}
	heard := p.mcJoined
	if p.announceReceived.After(heard) {
		heard = p.announceReceived
	}
	// The quiet-group rejoin runs only in the on-screen check.
	if !c.periodic || now.Sub(heard) < p.opt.QuietRejoin {
		p.mu.Unlock()
		return
	}
	_ = p.mc.Close()
	p.mc = nil
	err := p.tryRejoinLocked()
	if err != nil {
		p.joinRetry.failed(now, p.opt.RetryMin, p.opt.RetryMax)
	}
	p.mu.Unlock()
	if err != nil {
		p.log.Warn().Str("error", errClass(err)).Msg("LocalSend discovery was quiet and could not rejoin")
		return
	}
	p.log.Info().Dur("quiet", p.opt.QuietRejoin).Msg("LocalSend discovery was quiet; rejoined and announcing")
	p.Announce()
}
