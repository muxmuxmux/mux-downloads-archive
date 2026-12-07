package localsend

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	stdlog "log"
	"net"
	"net/http"
	"os"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/rs/zerolog"
)

// Device is another LocalSend device heard on the network.
type Device struct {
	Fingerprint   string    `json:"fingerprint"`
	Alias         string    `json:"alias"`
	Model         string    `json:"model,omitempty"`
	Type          string    `json:"type"`
	IP            string    `json:"ip"`
	Port          int       `json:"port"`
	Protocol      string    `json:"protocol"`
	LastSeen      time.Time `json:"-"`
	Authenticated bool      `json:"-"`
}

func (d Device) baseURL() string { return d.origin() + apiPrefix }

func (d Device) origin() string {
	scheme := "https"
	if d.Protocol == "http" {
		scheme = "http"
	}
	return scheme + "://" + net.JoinHostPort(d.IP, strconv.Itoa(d.Port))
}

// Events is what the peer reports. The methods run on the peer's goroutines and must not block for
// long; Offer's decision comes back through Peer.Respond.
type Events interface {
	// DevicesChanged: a device was heard for the first time or changed its alias or address.
	DevicesChanged()
	// Offer: a device asks to send files; the user decides with Peer.Respond.
	Offer(o Offer)
	// OfferEnded: an offer or its transfer is over: "declined", "timeout", "cancelled", "done",
	// "failed" or "stopped".
	OfferEnded(offerID, reason string)
	// FileReceived hands over one complete, checked file. The handler owns path from then on.
	FileReceived(o Offer, f FileMeta, path string) error
	// TextReceived hands over one text message of an accepted offer.
	TextReceived(o Offer, f FileMeta, text string) error
}

// Offer is an incoming transfer waiting for the user's Accept.
type Offer struct {
	ID     string     `json:"id"`
	Device Device     `json:"device"`
	Files  []FileMeta `json:"files"`
	// Verified: the sender proved its fingerprint with its client certificate.
	Verified bool  `json:"verified"`
	Text     bool  `json:"text"`
	Size     int64 `json:"size"`
}

// Options configure a peer.
type Options struct {
	Identity    *Identity
	Alias       string
	DeviceModel string
	DeviceType  string
	// ListenAddr is the HTTPS server's address; empty is ":53317", falling back to any free port.
	ListenAddr string
	// Multicast carries announcements; nil joins the UDP group.
	Multicast Multicast
	// ManagedLink waits for the Android Wi-Fi link before joining multicast or scanning.
	ManagedLink bool
	// ScanHosts lists the addresses the HTTP fallback tries; nil is the device's own subnets.
	ScanHosts func() []string
	// ScanPort is the port the HTTP fallback tries; 0 is 53317.
	ScanPort int
	// PIN, when set, is required from senders.
	PIN string
	// TempFile creates the file an upload is written to.
	TempFile func() (*os.File, error)
	Events   Events
	// RequireCertificate protects a fingerprint the user explicitly verified.
	RequireCertificate func(context.Context, string) (bool, error)
	Log                zerolog.Logger
	// OfferTimeout declines an unanswered offer; 0 is 2 minutes.
	OfferTimeout time.Duration
	// OfferHeld is how long a device must hold an outgoing offer before its text counts as shown
	// (localsend.md "Sending"); 0 is 2 seconds.
	OfferHeld time.Duration
	// DeviceTTL is how long a device stays nearby after it was last heard; 0 is 5 minutes.
	DeviceTTL time.Duration
	// FallbackDelay is how long Refresh waits for multicast answers before the HTTP fallback; 0 is
	// 3 seconds.
	FallbackDelay time.Duration

	// HealthInterval is how often the supervisor probes the listener and checks discovery while the
	// app is on screen; 0 is 30 seconds (localsend.md "Self-healing").
	HealthInterval time.Duration
	// Foreground: the app is on screen at start. SetForeground follows it afterwards.
	Foreground bool
	// NewTimer makes the supervisor's timer; nil is time.NewTimer.
	NewTimer func(time.Duration) Timer
	// QuietRejoin rejoins the group when nothing was heard for this long; 0 is 10 minutes.
	QuietRejoin time.Duration
	// RetryMin and RetryMax bound the exponential backoff of reopening; 0 is 1 second and 1 minute.
	RetryMin, RetryMax time.Duration
	// Listen opens the transfer listener; nil is net.Listen.
	Listen func(network, addr string) (net.Listener, error)
	// JoinMulticast joins the group on the interfaces; nil is the UDP group.
	JoinMulticast func(interfaces []net.Interface) (Multicast, error)
	// NetworkKey describes the interfaces and addresses without a managed link, compared on each
	// network event; nil lists them.
	NetworkKey func() string
	// Probe checks that the listener on port accepts connections; nil dials it on loopback.
	Probe func(port int) error
	// NeedLink asks the platform to supply the managed link again while it is missing.
	NeedLink func()
}

// Limits of an incoming offer (localsend.md "Receiving").
const (
	MaxOfferFiles = 1000
	MaxOfferBytes = 4 << 30
	maxJSONBody   = 8 << 20
)

// Peer is one running LocalSend device.
type Peer struct {
	opt         Options
	fingerprint string
	cert        tls.Certificate
	log         zerolog.Logger

	mu      sync.Mutex
	alias   string
	devices map[string]*Device
	in      *inSession
	pins    map[string]int // wrong PIN tries per sender address

	ln               net.Listener
	srv              *http.Server
	mc               Multicast
	port             int
	ctx              context.Context
	cancel           context.CancelFunc
	wg               sync.WaitGroup
	scanning         bool
	link             DiscoveryLink
	scan             discoveryScan
	announceSent     time.Time
	announceReceived time.Time
	lastConfirmed    time.Time
	linkEpoch        uint64
	scanSlots        chan struct{}
	stopped          bool

	// Self-healing state (health.go).
	health      chan struct{}
	mcJoined    time.Time
	netKey      string
	listenRetry backoff
	joinRetry   backoff
	probeFails  int
	waitingLink bool
	foreground  bool
	kicks       int
}

// NewPeer prepares a peer; Start runs it.
func NewPeer(opt Options) (*Peer, error) {
	cert, err := opt.Identity.TLS()
	if err != nil {
		return nil, err
	}
	if opt.DeviceType == "" {
		opt.DeviceType = "mobile"
	}
	if opt.OfferTimeout == 0 {
		opt.OfferTimeout = 2 * time.Minute
	}
	if opt.DeviceTTL == 0 {
		opt.DeviceTTL = 5 * time.Minute
	}
	if opt.FallbackDelay == 0 {
		opt.FallbackDelay = 3 * time.Second
	}
	if opt.ScanPort == 0 {
		opt.ScanPort = DefaultPort
	}
	if opt.HealthInterval == 0 {
		opt.HealthInterval = 30 * time.Second
	}
	if opt.QuietRejoin == 0 {
		opt.QuietRejoin = 10 * time.Minute
	}
	if opt.RetryMin == 0 {
		opt.RetryMin = time.Second
	}
	if opt.RetryMax == 0 {
		opt.RetryMax = time.Minute
	}
	if opt.TempFile == nil {
		opt.TempFile = func() (*os.File, error) { return os.CreateTemp("", "localsend-*") }
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Peer{opt: opt, fingerprint: opt.Identity.Fingerprint(), cert: cert, log: opt.Log, alias: cleanAlias(opt.Alias),
		devices: map[string]*Device{}, scanSlots: make(chan struct{}, 32), pins: map[string]int{}, ctx: ctx, cancel: cancel,
		health: make(chan struct{}, 1), foreground: opt.Foreground}, nil
}

// Fingerprint is this device's fingerprint.
func (p *Peer) Fingerprint() string { return p.fingerprint }

// Port is the port the server listens on, once started.
func (p *Peer) Port() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.port
}

// SetAlias changes the name announced from now on.
func (p *Peer) SetAlias(alias string) {
	p.mu.Lock()
	p.alias = cleanAlias(alias)
	p.mu.Unlock()
}

// Start listens for transfers and announcements, and announces this device once.
func (p *Peer) Start() error {
	addr := p.opt.ListenAddr
	if addr == "" {
		addr = ":" + strconv.Itoa(DefaultPort)
	}
	ln, err := p.listen("tcp", addr)
	if err != nil && p.opt.ListenAddr == "" {
		// 53317 is taken (another LocalSend app); a free port is announced instead.
		ln, err = p.listen("tcp", ":0")
	}
	if err != nil {
		return err
	}
	mc := p.opt.Multicast
	if mc == nil && !p.opt.ManagedLink {
		// Without a network that takes multicast (no Wi-Fi yet), LocalSend still serves; the
		// supervisor joins the group again later.
		if mc, err = p.joinMulticast(multicastInterfaces()); err != nil {
			p.log.Warn().Str("error", errClass(err)).Msg("LocalSend: no multicast; only the HTTP fallback finds devices")
			mc = nil
		}
	}
	p.mu.Lock()
	p.mc, p.port = mc, ln.Addr().(*net.TCPAddr).Port
	if mc != nil {
		p.mcJoined = time.Now()
	}
	if !p.opt.ManagedLink {
		p.netKey = p.networkKey()
	}
	p.serveLocked(ln)
	p.mu.Unlock()
	if mc != nil {
		p.startListening(mc)
	}
	p.wg.Add(1)
	go p.supervise()
	p.Announce()
	return nil
}

func (p *Peer) newServer() *http.Server {
	srv := &http.Server{
		Handler:           p.handler(),
		ReadHeaderTimeout: 15 * time.Second,
		TLSConfig: &tls.Config{
			Certificates: []tls.Certificate{p.cert},
			// A sender's certificate is asked for, not required: it proves the sender's fingerprint
			// when given (localsend.md "Device identity on the wire").
			ClientAuth: tls.RequestClientCert,
			MinVersion: tls.VersionTLS12,
		},
		// Handshake errors (scanners, the self-probe's bare TCP connection) are not logged.
		ErrorLog: stdlog.New(io.Discard, "", 0),
	}
	srv.SetKeepAlivesEnabled(true)
	return srv
}

// serveLocked serves transfers on ln until it fails; the supervisor then opens a new listener.
func (p *Peer) serveLocked(ln net.Listener) {
	srv := p.newServer()
	p.ln, p.srv = ln, srv
	p.wg.Add(1)
	go func() {
		defer p.wg.Done()
		err := srv.ServeTLS(ln, "", "")
		p.mu.Lock()
		current := !p.stopped && p.ln == ln
		if current {
			p.ln = nil
			p.listenRetry = backoff{}
		}
		p.mu.Unlock()
		_ = ln.Close()
		if current {
			p.log.Warn().Str("error", errClass(err)).Int("port", p.Port()).Msg("LocalSend listener stopped; reopening")
			p.kickHealth()
		}
	}()
}

func (p *Peer) startListening(mc Multicast) {
	p.wg.Add(1)
	go func() {
		defer p.wg.Done()
		p.listenMulticast(mc)
		p.mu.Lock()
		lost := p.mc == mc && !p.stopped
		if lost {
			p.mc = nil
			p.joinRetry = backoff{}
		}
		p.mu.Unlock()
		_ = mc.Close()
		if lost {
			p.log.Warn().Msg("LocalSend discovery socket closed; rejoining")
			p.kickHealth()
		}
	}()
}

// Stop ends every transfer, stops listening and leaves the group.
func (p *Peer) Stop() {
	p.mu.Lock()
	if p.stopped {
		p.mu.Unlock()
		return
	}
	p.stopped = true
	if p.scan.cancel != nil {
		p.scan.cancel()
	}
	srv, mc, in := p.srv, p.mc, p.in
	p.in = nil
	p.mu.Unlock()
	p.cancel()
	p.kickHealth()
	if in != nil {
		in.end()
		p.opt.Events.OfferEnded(in.offer.ID, "stopped")
	}
	if srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = srv.Shutdown(ctx)
		cancel()
		_ = srv.Close()
	}
	if mc != nil {
		_ = mc.Close()
	}
	p.wg.Wait()
}

// info is this device's description; announce sets the multicast announcement flag.
func (p *Peer) info(announce *bool) Info {
	p.mu.Lock()
	alias, port := p.alias, p.port
	p.mu.Unlock()
	in := Info{Alias: alias, Version: ProtocolVersion, DeviceType: strp(p.opt.DeviceType), Fingerprint: p.fingerprint,
		Port: port, Protocol: "https", Announce: announce}
	if p.opt.DeviceModel != "" {
		in.DeviceModel = strp(p.opt.DeviceModel)
	}
	if announce != nil {
		in.Announcement = announce
	}
	return in
}

// Announce sends this device's announcement to the group, asking others to answer.
func (p *Peer) Announce() {
	p.mu.Lock()
	mc := p.mc
	p.mu.Unlock()
	if mc == nil {
		return
	}
	yes := true
	data, _ := json.Marshal(p.info(&yes))
	if err := mc.Send(data); err == nil {
		p.mu.Lock()
		if mc == p.mc {
			p.announceSent = time.Now()
		}
		p.mu.Unlock()
	}
}

// listenMulticast handles the group's announcements until it closes.
func (p *Peer) listenMulticast(mc Multicast) {
	for pkt := range mc.Packets() {
		var in Info
		if json.Unmarshal(pkt.Data, &in) != nil || in.Fingerprint == "" || SameFingerprint(in.Fingerprint, p.fingerprint) {
			continue
		}
		if pkt.From == nil || pkt.From.To4() == nil {
			continue
		}
		p.mu.Lock()
		if p.stopped || p.mc != mc || p.opt.ManagedLink && !p.link.IPv4.IsValid() {
			p.mu.Unlock()
			continue
		}
		epoch := p.linkEpoch
		p.announceReceived = time.Now()
		p.mu.Unlock()
		ip := pkt.From.String()
		port := in.Port
		if port <= 0 || port > 65535 {
			port = DefaultPort
		}
		protocol := in.Protocol
		if protocol != "http" {
			protocol = "https"
		}
		p.sawOnLink(Device{Fingerprint: in.Fingerprint, Alias: cleanAlias(in.Alias), Model: in.model(), Type: in.deviceType(),
			IP: ip, Port: port, Protocol: protocol}, &epoch, false)
		if in.wantsAnswer() {
			d := Device{Fingerprint: in.Fingerprint, IP: ip, Port: port, Protocol: protocol}
			p.wg.Add(1)
			go func() {
				defer p.wg.Done()
				p.answer(d, epoch)
			}()
		}
	}
}

// answer replies to an announcement: by HTTP register first, else by a multicast reply.
func (p *Peer) answer(d Device, epoch uint64) {
	ctx, cancel := context.WithTimeout(p.ctx, 5*time.Second)
	defer cancel()
	if _, err := p.register(ctx, d.IP, d.Port, d.Protocol, d.Fingerprint, epoch); err == nil {
		return
	}
	p.mu.Lock()
	mc, current := p.mc, p.linkEpoch == epoch
	p.mu.Unlock()
	if mc != nil && current && p.ctx.Err() == nil {
		no := false
		data, _ := json.Marshal(p.info(&no))
		_ = mc.Send(data)
	}
}

// saw records a device heard now.
func (p *Peer) saw(d Device) { p.sawOnLink(d, nil, false) }

func (p *Peer) sawOnLink(d Device, epoch *uint64, registered bool) {
	if d.Fingerprint == "" || SameFingerprint(d.Fingerprint, p.fingerprint) {
		return
	}
	d.LastSeen = time.Now()
	key := normFP(d.Fingerprint)
	p.mu.Lock()
	if p.stopped || p.opt.ManagedLink && !p.link.IPv4.IsValid() || epoch != nil && *epoch != p.linkEpoch {
		p.mu.Unlock()
		return
	}
	if registered || d.Authenticated {
		p.lastConfirmed = d.LastSeen
	}
	old := p.devices[key]
	if old != nil && old.Authenticated && !d.Authenticated {
		p.mu.Unlock()
		return
	}
	if d.Alias == "" && old != nil {
		d.Alias = old.Alias
	}
	if d.Type == "" {
		d.Type = "desktop"
		if old != nil {
			d.Type = old.Type
		}
	}
	if d.Model == "" && old != nil {
		d.Model = old.Model
	}
	changed := old == nil || old.Authenticated != d.Authenticated || old.Alias != d.Alias || old.IP != d.IP || old.Port != d.Port ||
		time.Since(old.LastSeen) > p.opt.DeviceTTL
	p.devices[key] = &d
	p.mu.Unlock()
	if changed && p.opt.Events != nil {
		p.opt.Events.DevicesChanged()
	}
}

// Devices lists the devices heard recently, by alias.
func (p *Peer) Devices() []Device {
	p.mu.Lock()
	defer p.mu.Unlock()
	cutoff := time.Now().Add(-p.opt.DeviceTTL)
	var out []Device
	for _, d := range p.devices {
		if d.LastSeen.After(cutoff) {
			out = append(out, *d)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Alias != out[j].Alias {
			return out[i].Alias < out[j].Alias
		}
		return out[i].Fingerprint < out[j].Fingerprint
	})
	return out
}

// Device returns a nearby device by fingerprint.
func (p *Peer) Device(fingerprint string) (Device, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	d := p.devices[normFP(fingerprint)]
	if d == nil || time.Since(d.LastSeen) > p.opt.DeviceTTL {
		return Device{}, false
	}
	return *d, true
}

// register sends this device's info to ip:port and records the device that answers. expect, when
// set, is the fingerprint the server's certificate must have.
func (p *Peer) register(ctx context.Context, ip string, port int, protocol, expect string, epoch uint64) (Device, error) {
	body, _ := json.Marshal(p.info(nil))
	d := Device{IP: ip, Port: port, Protocol: protocol, Fingerprint: expect}
	client, got := p.client(d)
	// Discovery requests stay at the selected address and do not follow redirects.
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	p.mu.Lock()
	link := p.link
	current := p.linkEpoch == epoch
	p.mu.Unlock()
	if !current {
		return Device{}, context.Canceled
	}
	if p.opt.ManagedLink {
		dialer := &net.Dialer{LocalAddr: &net.TCPAddr{IP: net.IP(link.IPv4.Addr().AsSlice())}}
		client.Transport.(*http.Transport).DialContext = dialer.DialContext
	}
	defer client.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.baseURL()+"register", bytes.NewReader(body))
	if err != nil {
		return Device{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return Device{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Device{}, fmt.Errorf("register: HTTP %d", resp.StatusCode)
	}
	var in Info
	if err = json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&in); err != nil {
		return Device{}, err
	}
	fp := got.get()
	if protocol == "http" {
		fp = in.Fingerprint
	}
	if fp == "" || SameFingerprint(fp, p.fingerprint) {
		return Device{}, errors.New("register: no fingerprint, or this device")
	}
	d = Device{Fingerprint: fp, Alias: cleanAlias(in.Alias), Model: in.model(), Type: in.deviceType(), IP: ip, Port: port, Protocol: protocol, Authenticated: protocol != "http"}
	if err := ctx.Err(); err != nil {
		return Device{}, err
	}
	p.sawOnLink(d, &epoch, true)
	return d, nil
}

// ErrFingerprint: the server's certificate is not the device's.
var ErrFingerprint = errors.New("the device's certificate does not match its fingerprint")

// seenFingerprint is the server certificate's fingerprint. A handshake on a connection the transport
// dials in the background may write it while the request's own result reads it.
type seenFingerprint struct {
	mu sync.Mutex
	fp string
}

func (s *seenFingerprint) set(fp string) {
	s.mu.Lock()
	s.fp = fp
	s.mu.Unlock()
}

func (s *seenFingerprint) get() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.fp
}

// client is an HTTP client for one device. It presents this device's certificate, and checks the
// server's against d.Fingerprint when set; got receives the server's fingerprint.
func (p *Peer) client(d Device) (*http.Client, *seenFingerprint) {
	got := &seenFingerprint{}
	expect := d.Fingerprint
	cfg := &tls.Config{
		// Self-signed certificates: the fingerprint, not a CA, says who the server is.
		InsecureSkipVerify: true,
		MinVersion:         tls.VersionTLS12,
		GetClientCertificate: func(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
			return &p.cert, nil
		},
		VerifyConnection: func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 {
				return ErrFingerprint
			}
			fp := CertFingerprint(cs.PeerCertificates[0].Raw)
			got.set(fp)
			if expect != "" && !SameFingerprint(fp, expect) {
				return ErrFingerprint
			}
			return nil
		},
	}
	tr := &http.Transport{
		TLSClientConfig:     cfg,
		DialContext:         (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
		TLSHandshakeTimeout: 10 * time.Second,
		MaxIdleConnsPerHost: 2,
		IdleConnTimeout:     30 * time.Second,
		ForceAttemptHTTP2:   false,
	}
	return &http.Client{Transport: tr}, got
}

func normFP(fp string) string {
	b := []byte(fp)
	for i, c := range b {
		if c >= 'a' && c <= 'z' {
			b[i] = c - 'a' + 'A'
		}
	}
	return string(b)
}
