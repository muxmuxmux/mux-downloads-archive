package localsend

import (
	"context"
	"net"
	"net/netip"
	"sync"
	"time"
)

// DiscoveryLink is the current Android Wi-Fi interface and IPv4 address with prefix length.
type DiscoveryLink struct {
	Interface string
	Index     int
	Network   uint64
	IPv4      netip.Prefix
}

type discoveryScan struct {
	generation uint64
	cancel     context.CancelFunc
}

// DiscoveryStatus contains aggregate discovery state only.
type DiscoveryStatus struct {
	Interface               string `json:"interface,omitempty"`
	AnnounceSentSeconds     *int64 `json:"announce_sent_seconds,omitempty"`
	AnnounceReceivedSeconds *int64 `json:"announce_received_seconds,omitempty"`
	Scanning                bool   `json:"scanning"`
	Nearby                  int    `json:"nearby"`
}

func (p *Peer) DiscoveryStatus() DiscoveryStatus {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	age := func(t time.Time) *int64 {
		if t.IsZero() {
			return nil
		}
		seconds := int64(now.Sub(t).Seconds())
		return &seconds
	}
	status := DiscoveryStatus{Interface: p.link.Interface, Scanning: p.scanning, AnnounceSentSeconds: age(p.announceSent), AnnounceReceivedSeconds: age(p.announceReceived)}
	for _, d := range p.devices {
		if now.Sub(d.LastSeen) <= p.opt.DeviceTTL {
			status.Nearby++
		}
	}
	return status
}

func (p *Peer) discoveryChanged() {
	if p.opt.Events != nil {
		p.opt.Events.DevicesChanged()
	}
}

// SetDiscoveryLink rejoins multicast on an Android Wi-Fi change without restarting the TCP server.
func (p *Peer) SetDiscoveryLink(link DiscoveryLink) {
	p.mu.Lock()
	if p.stopped || p.link == link {
		p.mu.Unlock()
		return
	}
	p.link = link
	p.linkEpoch++
	p.announceSent, p.announceReceived, p.lastConfirmed = time.Time{}, time.Time{}, time.Time{}
	if p.scan.cancel != nil {
		p.scan.cancel()
	}
	p.scan.generation++
	p.scanning = false
	p.devices = map[string]*Device{}
	if p.opt.Multicast == nil {
		if p.mc != nil {
			_ = p.mc.Close()
		}
		p.mc = nil
	}
	p.waitingLink = false
	p.mu.Unlock()
	p.log.Info().Bool("wifi", link.IPv4.IsValid()).Str("interface", link.Interface).Msg("LocalSend Wi-Fi link changed")
	p.discoveryChanged()
	if link.IPv4.IsValid() {
		p.refresh(false)
		p.kickHealth(kickNetwork)
	}
}

// HasLink reports whether discovery has the network it needs: always without a managed link.
func (p *Peer) HasLink() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return !p.opt.ManagedLink || p.link.IPv4.IsValid()
}

func (p *Peer) rejoinLocked() {
	_ = p.tryRejoinLocked()
}

// tryRejoinLocked joins the group on the current interfaces when the peer has no socket.
func (p *Peer) tryRejoinLocked() error {
	if p.mc != nil || p.opt.Multicast != nil {
		return nil
	}
	var interfaces []net.Interface
	if p.opt.ManagedLink {
		if !p.link.IPv4.IsValid() || p.link.Index <= 0 {
			return nil
		}
		interfaces = []net.Interface{{Index: p.link.Index, Name: p.link.Interface}}
	} else {
		interfaces = multicastInterfaces()
	}
	mc, err := p.joinMulticast(interfaces)
	if err != nil {
		return err
	}
	p.mc = mc
	p.mcJoined = time.Now()
	p.joinRetry = backoff{}
	p.startListening(mc)
	return nil
}

// Refresh is an explicit scan even if another peer is already visible.
func (p *Peer) Refresh() { p.refresh(true) }

// Resume renews announcements and falls back to a scan when the new announcement goes unanswered.
func (p *Peer) Resume() {
	p.mu.Lock()
	if p.opt.ManagedLink && !p.stopped && p.opt.Multicast == nil && p.mc != nil {
		_ = p.mc.Close()
		p.mc = nil
	}
	p.mu.Unlock()
	p.refresh(false)
	p.kickHealth(kickMaintain)
}

func (p *Peer) refresh(force bool) {
	p.mu.Lock()
	if p.stopped || p.opt.ManagedLink && !p.link.IPv4.IsValid() {
		p.mu.Unlock()
		return
	}
	p.rejoinLocked()
	if p.scanning && !force {
		p.mu.Unlock()
		p.Announce()
		return
	}
	if p.scan.cancel != nil {
		p.scan.cancel()
	}
	ctx, cancel := context.WithCancel(p.ctx)
	p.scan.cancel = cancel
	p.scan.generation++
	generation := p.scan.generation
	p.scanning = true
	started := time.Now()
	link, epoch := p.link, p.linkEpoch
	p.wg.Add(1)
	p.mu.Unlock()
	p.Announce()
	p.discoveryChanged()
	go func() {
		defer p.wg.Done()
		defer cancel()
		defer func() {
			p.mu.Lock()
			current := p.scan.generation == generation
			if current {
				p.scanning = false
				p.scan.cancel = nil
			}
			p.mu.Unlock()
			if current {
				p.discoveryChanged()
			}
		}()
		timer := time.NewTimer(p.opt.FallbackDelay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		p.mu.Lock()
		confirmed := p.lastConfirmed.After(started)
		p.mu.Unlock()
		if !force && confirmed {
			return
		}
		var hosts []string
		switch {
		case p.opt.ScanHosts != nil:
			hosts = p.opt.ScanHosts()
		case p.opt.ManagedLink:
			hosts = subnetHosts(link.IPv4)
		default:
			hosts = localSubnetHosts()
		}
		p.scanHosts(ctx, hosts, epoch)
	}()
}

func (p *Peer) scanHosts(ctx context.Context, hosts []string, epoch uint64) {
	var wg sync.WaitGroup
scan:
	for _, h := range hosts {
		select {
		case <-ctx.Done():
			break scan
		case p.scanSlots <- struct{}{}:
		}
		wg.Add(1)
		go func(host string) {
			defer wg.Done()
			defer func() { <-p.scanSlots }()
			https, cancel := context.WithTimeout(ctx, time.Second)
			_, err := p.register(https, host, p.opt.ScanPort, "https", "", epoch)
			cancel()
			if err == nil || ctx.Err() != nil {
				return
			}
			http, cancel := context.WithTimeout(ctx, time.Second)
			defer cancel()
			_, _ = p.register(http, host, p.opt.ScanPort, "http", "", epoch)
		}(h)
	}
	wg.Wait()
}

func subnetHosts(prefix netip.Prefix) []string {
	if !prefix.IsValid() || !prefix.Addr().Is4() {
		return nil
	}
	own := prefix.Addr()
	if prefix.Bits() < 24 {
		prefix = netip.PrefixFrom(own, 24)
	}
	base := prefix.Masked().Addr()
	var hosts []string
	size := 1 << (32 - prefix.Bits())
	for address, i := base.Next(), 1; i < size-1; address, i = address.Next(), i+1 {
		if address != own {
			hosts = append(hosts, address.String())
		}
	}
	return hosts
}

func localSubnetHosts() []string {
	seen := map[string]bool{}
	own := map[string]bool{}
	var hosts []string
	for _, ifi := range multicastInterfaces() {
		addrs, _ := ifi.Addrs()
		for _, a := range addrs {
			prefix, err := netip.ParsePrefix(a.String())
			if err != nil || !prefix.Addr().Is4() {
				continue
			}
			own[prefix.Addr().String()] = true
			for _, h := range subnetHosts(prefix) {
				if !seen[h] {
					seen[h] = true
					hosts = append(hosts, h)
				}
			}
		}
	}
	var out []string
	for _, h := range hosts {
		if !own[h] {
			out = append(out, h)
		}
	}
	return out
}
