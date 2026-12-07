package bonjour

import (
	"context"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/rs/zerolog"
	"golang.org/x/net/dns/dnsmessage"
)

// mDNS (RFC 6762) and DNS-SD (RFC 6763) for the one service link-local XMPP uses, _presence._tcp
// (XEP-0174). It is a small responder and browser of its own on golang.org/x/net's DNS codec:
// the Go mDNS libraries list interfaces with net.Interfaces, which Android 11 and later refuse,
// and they do far more than one service needs.

const (
	serviceName = "_presence._tcp.local."
	mdnsPort    = 5353
	// TTLs as RFC 6762 section 10 recommends: 120 s for records with a host name, 75 min for others.
	hostTTL  = 120
	otherTTL = 4500
	// cacheFlush marks a unique record (RFC 6762 section 10.2); unicastResponse marks a question
	// asking for one (section 5.4).
	cacheFlush      = 0x8000
	unicastResponse = 0x8000
	// maxPacket is the largest mDNS packet read or written.
	maxPacket = 9000
)

var mdnsGroup = net.IPv4(224, 0, 0, 251)

// PacketConn is the multicast socket mDNS runs on: the real one bound to port 5353 on the Wi-Fi
// interface, or an in-memory one in tests.
type PacketConn interface {
	// ReadFrom reads one packet and who sent it.
	ReadFrom(b []byte) (int, *net.UDPAddr, error)
	// WriteMulticast sends a packet to the mDNS group.
	WriteMulticast(b []byte) error
	// WriteTo sends a packet to one address (a legacy unicast answer).
	WriteTo(b []byte, dst *net.UDPAddr) error
	// Advertises reports whether the socket is bound to port 5353, so it can answer and announce.
	// A socket that had to take another port can still browse.
	Advertises() bool
	Close() error
}

// Service is this device's advertised presence.
type Service struct {
	// Instance is the DNS-SD instance name, "user@host".
	Instance string
	// Host is the host label; its address record is Host + ".local.".
	Host string
	Port int
	IPv4 []net.IP
	TXT  map[string]string
}

func (s *Service) instanceFQDN() string { return s.Instance + "." + serviceName }
func (s *Service) hostFQDN() string     { return s.Host + ".local." }

// Peer is another Bonjour chat client on the local network.
type Peer struct {
	Instance string
	Host     string
	Port     int
	Addrs    []net.IP
	TXT      map[string]string
	expires  time.Time
}

// Name is the peer's display name: its nick, else first and last name, else the user part of its
// instance name.
func (p *Peer) Name() string {
	if n := strings.TrimSpace(p.TXT["nick"]); n != "" {
		return n
	}
	if n := strings.TrimSpace(strings.TrimSpace(p.TXT["1st"]) + " " + strings.TrimSpace(p.TXT["last"])); n != "" {
		return n
	}
	if at := strings.IndexByte(p.Instance, '@'); at > 0 {
		return p.Instance[:at]
	}
	return p.Instance
}

// Ready reports whether the peer can be reached: it has a port and an address.
func (p *Peer) Ready() bool { return p.Port > 0 && len(p.Addrs) > 0 }

func (p *Peer) clone() *Peer {
	c := *p
	c.Addrs = append([]net.IP(nil), p.Addrs...)
	c.TXT = make(map[string]string, len(p.TXT))
	for k, v := range p.TXT {
		c.TXT[k] = v
	}
	return &c
}

// mdnsNode advertises one service and browses for others.
type mdnsNode struct {
	conn PacketConn
	self Service
	// txtMu guards self.TXT, which setStatus changes while the node runs.
	txtMu sync.Mutex
	log   zerolog.Logger
	// onChange is called, outside the lock, when a peer appears, changes or goes.
	onChange func()
	// Timings; tests shorten them.
	queryEvery time.Duration
	now        func() time.Time

	mu    sync.Mutex
	peers map[string]*Peer // by lowercased instance name
	// hosts maps a lowercased host FQDN to its addresses, which may arrive before the SRV record.
	hosts map[string][]net.IP
	// lastAsk is when the node last asked for a peer's missing records; it asks at most once a
	// second, however many packets arrive.
	lastAsk time.Time
}

func newMDNSNode(conn PacketConn, self Service, log zerolog.Logger, onChange func()) *mdnsNode {
	return &mdnsNode{
		conn: conn, self: self, log: log, onChange: onChange,
		queryEvery: time.Minute, now: time.Now,
		peers: map[string]*Peer{}, hosts: map[string][]net.IP{},
	}
}

// run reads packets and sends announcements and queries until ctx ends, then says goodbye.
func (n *mdnsNode) run(ctx context.Context) {
	go n.readLoop()
	// Announce and query at once, again after 1 s and 3 s (RFC 6762 sections 5.2 and 8.3), then
	// query every minute and drop peers whose records expired.
	steps := []time.Duration{0, time.Second, 2 * time.Second}
	for i := 0; ctx.Err() == nil; i++ {
		wait := n.queryEvery
		if i < len(steps) {
			wait = steps[i]
		}
		select {
		case <-ctx.Done():
		case <-time.After(wait):
			if i < len(steps) && n.conn.Advertises() {
				n.send(n.announcement(false))
			}
			n.send(n.query(dnsmessage.Question{Name: mustName(serviceName), Type: dnsmessage.TypePTR, Class: dnsmessage.ClassINET}))
			n.expire()
		}
	}
	if n.conn.Advertises() {
		n.send(n.announcement(true))
	}
	_ = n.conn.Close()
}

func (n *mdnsNode) readLoop() {
	buf := make([]byte, maxPacket)
	for {
		size, src, err := n.conn.ReadFrom(buf)
		if err != nil {
			return
		}
		var msg dnsmessage.Message
		if err = msg.Unpack(buf[:size]); err != nil {
			continue
		}
		if msg.Response {
			n.learn(&msg)
		} else if n.conn.Advertises() {
			n.answer(&msg, src)
		}
	}
}

func (n *mdnsNode) send(msg *dnsmessage.Message) {
	if msg == nil {
		return
	}
	b, err := msg.Pack()
	if err != nil {
		n.log.Warn().Err(err).Msg("Bonjour: failed to pack an mDNS message")
		return
	}
	if err = n.conn.WriteMulticast(b); err != nil {
		n.log.Debug().Err(err).Msg("Bonjour: failed to send an mDNS message")
	}
}

func mustName(s string) dnsmessage.Name {
	name, err := dnsmessage.NewName(s)
	if err != nil {
		return dnsmessage.MustNewName("invalid.local.")
	}
	return name
}

func (n *mdnsNode) query(qs ...dnsmessage.Question) *dnsmessage.Message {
	return &dnsmessage.Message{Questions: qs}
}

// records are this device's records: PTR, SRV, TXT and its addresses; a goodbye has TTL 0.
func (n *mdnsNode) records(goodbye bool) (ptr, srv, txt dnsmessage.Resource, addrs []dnsmessage.Resource) {
	ttl := func(t uint32) uint32 {
		if goodbye {
			return 0
		}
		return t
	}
	unique := dnsmessage.Class(uint16(dnsmessage.ClassINET) | cacheFlush)
	inst := mustName(n.self.instanceFQDN())
	host := mustName(n.self.hostFQDN())
	ptr = dnsmessage.Resource{
		Header: dnsmessage.ResourceHeader{Name: mustName(serviceName), Class: dnsmessage.ClassINET, TTL: ttl(otherTTL)},
		Body:   &dnsmessage.PTRResource{PTR: inst},
	}
	srv = dnsmessage.Resource{
		Header: dnsmessage.ResourceHeader{Name: inst, Class: unique, TTL: ttl(hostTTL)},
		Body:   &dnsmessage.SRVResource{Port: uint16(n.self.Port), Target: host},
	}
	txt = dnsmessage.Resource{
		Header: dnsmessage.ResourceHeader{Name: inst, Class: unique, TTL: ttl(otherTTL)},
		Body:   &dnsmessage.TXTResource{TXT: n.txt()},
	}
	for _, ip := range n.self.IPv4 {
		if v4 := ip.To4(); v4 != nil {
			var a [4]byte
			copy(a[:], v4)
			addrs = append(addrs, dnsmessage.Resource{
				Header: dnsmessage.ResourceHeader{Name: host, Class: unique, TTL: ttl(hostTTL)},
				Body:   &dnsmessage.AResource{A: a},
			})
		}
	}
	return
}

// txtStrings encodes TXT pairs in a stable order, txtvers first (XEP-0174 section 3.3).
// txt is the advertised TXT record.
func (n *mdnsNode) txt() []string {
	n.txtMu.Lock()
	defer n.txtMu.Unlock()
	return txtStrings(n.self.TXT)
}

// setStatus changes the advertised XEP-0174 status and announces the new record, so peers see it
// at once.
func (n *mdnsNode) setStatus(status string) {
	n.txtMu.Lock()
	changed := n.self.TXT["status"] != status
	if changed {
		txt := make(map[string]string, len(n.self.TXT))
		for k, v := range n.self.TXT {
			txt[k] = v
		}
		txt["status"] = status
		n.self.TXT = txt
	}
	n.txtMu.Unlock()
	if changed && n.conn.Advertises() {
		n.send(n.announcement(false))
	}
}

func txtStrings(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		if k != "txtvers" {
			keys = append(keys, k)
		}
	}
	sortStrings(keys)
	out := []string{"txtvers=1"}
	for _, k := range keys {
		out = append(out, k+"="+m[k])
	}
	return out
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

func (n *mdnsNode) announcement(goodbye bool) *dnsmessage.Message {
	ptr, srv, txt, addrs := n.records(goodbye)
	msg := &dnsmessage.Message{Header: dnsmessage.Header{Response: true, Authoritative: true}}
	msg.Answers = append([]dnsmessage.Resource{ptr, srv, txt}, addrs...)
	return msg
}

// answer replies to the questions about this device's records.
func (n *mdnsNode) answer(q *dnsmessage.Message, src *net.UDPAddr) {
	ptr, srv, txt, addrs := n.records(false)
	inst := strings.ToLower(n.self.instanceFQDN())
	host := strings.ToLower(n.self.hostFQDN())
	var answers, extra []dnsmessage.Resource
	unicast := false
	for _, question := range q.Questions {
		name := strings.ToLower(question.Name.String())
		t := question.Type
		if uint16(question.Class)&unicastResponse != 0 {
			unicast = true
		}
		switch {
		case name == serviceName && (t == dnsmessage.TypePTR || t == dnsmessage.TypeALL):
			if n.knownAnswer(q, ptr) {
				continue
			}
			answers = append(answers, ptr)
			extra = append(extra, srv, txt)
			extra = append(extra, addrs...)
		case name == inst && (t == dnsmessage.TypeSRV || t == dnsmessage.TypeALL):
			answers = append(answers, srv)
			extra = append(extra, addrs...)
		case name == inst && t == dnsmessage.TypeTXT:
			answers = append(answers, txt)
		case name == host && (t == dnsmessage.TypeA || t == dnsmessage.TypeALL):
			answers = append(answers, addrs...)
		}
	}
	if len(answers) == 0 {
		return
	}
	resp := &dnsmessage.Message{Header: dnsmessage.Header{Response: true, Authoritative: true}, Answers: answers, Additionals: extra}
	b, err := resp.Pack()
	if err != nil {
		return
	}
	// A legacy resolver asks from another port and gets a unicast answer with its ID and question
	// (RFC 6762 section 6.7).
	if src != nil && src.Port != mdnsPort {
		resp.ID = q.ID
		resp.Questions = q.Questions
		if b, err = resp.Pack(); err == nil {
			_ = n.conn.WriteTo(b, src)
		}
		return
	}
	if unicast && src != nil {
		_ = n.conn.WriteTo(b, src)
		return
	}
	_ = n.conn.WriteMulticast(b)
}

// knownAnswer reports whether a query already lists our PTR record with enough TTL left (known-answer
// suppression, RFC 6762 section 7.1).
func (n *mdnsNode) knownAnswer(q *dnsmessage.Message, ptr dnsmessage.Resource) bool {
	want := strings.ToLower(ptr.Body.(*dnsmessage.PTRResource).PTR.String())
	for _, a := range q.Answers {
		if p, ok := a.Body.(*dnsmessage.PTRResource); ok && strings.ToLower(p.PTR.String()) == want && a.Header.TTL >= otherTTL/2 {
			return true
		}
	}
	return false
}

// learn reads peers from a response's answers and additional records, then asks for what is
// still missing.
func (n *mdnsNode) learn(msg *dnsmessage.Message) {
	own := strings.ToLower(n.self.instanceFQDN())
	now := n.now()
	changed := false
	var ask []dnsmessage.Question
	all := append(append([]dnsmessage.Resource{}, msg.Answers...), msg.Additionals...)
	n.mu.Lock()
	// Addresses first, so a SRV record in the same packet finds them.
	for _, r := range all {
		if a, ok := r.Body.(*dnsmessage.AResource); ok {
			host := strings.ToLower(r.Header.Name.String())
			ip := net.IP(append([]byte(nil), a.A[:]...))
			if r.Header.TTL == 0 {
				n.hosts[host] = removeIP(n.hosts[host], ip)
			} else if !containsIP(n.hosts[host], ip) {
				n.hosts[host] = append(n.hosts[host], ip)
			}
			for _, p := range n.peers {
				if strings.ToLower(p.Host) == host {
					p.Addrs = append([]net.IP(nil), n.hosts[host]...)
					changed = true
				}
			}
		}
	}
	for _, r := range all {
		name := strings.ToLower(r.Header.Name.String())
		switch body := r.Body.(type) {
		case *dnsmessage.PTRResource:
			if name != serviceName {
				continue
			}
			inst := body.PTR.String()
			key := strings.ToLower(inst)
			if key == own || !strings.HasSuffix(key, "."+serviceName) {
				continue
			}
			if r.Header.TTL == 0 {
				if _, ok := n.peers[key]; ok {
					delete(n.peers, key)
					changed = true
				}
				continue
			}
			p := n.peers[key]
			if p == nil {
				p = &Peer{Instance: strings.TrimSuffix(inst[:len(inst)-len(serviceName)], "."), TXT: map[string]string{}}
				n.peers[key] = p
				changed = true
			}
			p.expires = now.Add(time.Duration(r.Header.TTL) * time.Second)
		case *dnsmessage.SRVResource:
			p := n.peers[name]
			if p == nil || name == own {
				continue
			}
			if r.Header.TTL == 0 {
				delete(n.peers, name)
				changed = true
				continue
			}
			host := body.Target.String()
			if p.Port != int(body.Port) || p.Host != host {
				p.Port, p.Host = int(body.Port), host
				changed = true
			}
			p.Addrs = append([]net.IP(nil), n.hosts[strings.ToLower(host)]...)
		case *dnsmessage.TXTResource:
			p := n.peers[name]
			if p == nil || name == own {
				continue
			}
			txt := parseTXT(body.TXT)
			if !sameTXT(txt, p.TXT) {
				p.TXT = txt
				changed = true
			}
		}
	}
	asking := now.Sub(n.lastAsk) >= time.Second
	for key, p := range n.peers {
		if !asking {
			break
		}
		inst := mustName(key)
		if p.Port == 0 {
			ask = append(ask, dnsmessage.Question{Name: inst, Type: dnsmessage.TypeSRV, Class: dnsmessage.ClassINET},
				dnsmessage.Question{Name: inst, Type: dnsmessage.TypeTXT, Class: dnsmessage.ClassINET})
		} else if len(p.Addrs) == 0 && p.Host != "" {
			ask = append(ask, dnsmessage.Question{Name: mustName(p.Host), Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET})
		}
	}
	if len(ask) > 0 {
		n.lastAsk = now
	}
	n.mu.Unlock()
	if len(ask) > 0 {
		n.send(n.query(ask...))
	}
	if changed && n.onChange != nil {
		n.onChange()
	}
}

// expire drops peers whose PTR record ran out.
func (n *mdnsNode) expire() {
	now := n.now()
	changed := false
	n.mu.Lock()
	for key, p := range n.peers {
		if !p.expires.IsZero() && now.After(p.expires) {
			delete(n.peers, key)
			changed = true
		}
	}
	n.mu.Unlock()
	if changed && n.onChange != nil {
		n.onChange()
	}
}

// Peers lists the peers that can be reached.
func (n *mdnsNode) Peers() []*Peer {
	n.mu.Lock()
	defer n.mu.Unlock()
	out := make([]*Peer, 0, len(n.peers))
	for _, p := range n.peers {
		if p.Ready() {
			out = append(out, p.clone())
		}
	}
	return out
}

// Peer finds a peer by instance name.
func (n *mdnsNode) Peer(instance string) *Peer {
	n.mu.Lock()
	defer n.mu.Unlock()
	if p := n.peers[strings.ToLower(instance)+"."+serviceName]; p != nil {
		return p.clone()
	}
	return nil
}

// PeerByAddr finds the peer at an address, for a stream that did not say who it is from.
func (n *mdnsNode) PeerByAddr(ip net.IP) *Peer {
	n.mu.Lock()
	defer n.mu.Unlock()
	var found *Peer
	for _, p := range n.peers {
		if containsIP(p.Addrs, ip) {
			if found != nil {
				return nil // several peers on one host: ambiguous
			}
			found = p
		}
	}
	if found == nil {
		return nil
	}
	return found.clone()
}

func parseTXT(strs []string) map[string]string {
	out := map[string]string{}
	for _, s := range strs {
		k, v, _ := strings.Cut(s, "=")
		if k = strings.ToLower(strings.TrimSpace(k)); k != "" {
			out[k] = v
		}
	}
	return out
}

func sameTXT(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if bv, ok := b[k]; !ok || bv != v {
			return false
		}
	}
	return true
}

func containsIP(list []net.IP, ip net.IP) bool {
	for _, x := range list {
		if x.Equal(ip) {
			return true
		}
	}
	return false
}

func removeIP(list []net.IP, ip net.IP) []net.IP {
	out := list[:0]
	for _, x := range list {
		if !x.Equal(ip) {
			out = append(out, x)
		}
	}
	return out
}
