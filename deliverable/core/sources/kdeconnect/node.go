package kdeconnect

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/rs/zerolog"
)

// PairState is where a device is in pairing.
type PairState string

const (
	PairNone            PairState = "none"
	PairRequested       PairState = "requested"         // most asked, waiting for the device
	PairRequestedByPeer PairState = "requested_by_peer" // the device asked, waiting for the user
	PairPaired          PairState = "paired"
)

const (
	defaultPairTimeout = 30 * time.Second
	allowedClockSkew   = 30 * time.Minute
	// announceEvery is the on-screen announcement timer; the background has none.
	announceEvery = 5 * time.Minute
	// wakeAnnounceEvery limits background wake-ups' announcements, in wall-clock time.
	wakeAnnounceEvery    = 15 * time.Minute
	identityTimeout      = 5 * time.Second
	handshakeTimeout     = 10 * time.Second
	payloadAcceptTimeout = 30 * time.Second
	maxUnpairedLinks     = 16
	// MaxFileSize is the largest file most accepts (kdeconnect.md "Files").
	MaxFileSize = 512 << 20
)

// TrustedDevice is a paired device, with its pinned certificate (DER).
type TrustedDevice struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	Type            string `json:"type"`
	Cert            []byte `json:"cert"`
	ProtocolVersion int    `json:"protocol_version"`
}

// Device is a snapshot of a known device.
type Device struct {
	ID              string    `json:"id"`
	Name            string    `json:"name"`
	Type            string    `json:"type"`
	Reachable       bool      `json:"reachable"`
	Paired          bool      `json:"paired"`
	State           PairState `json:"state"`
	VerificationKey string    `json:"verification_key,omitempty"`
	RequestID       string    `json:"request_id,omitempty"`
	RequestExpires  int64     `json:"request_expires,omitempty"`
	Address         string    `json:"address,omitempty"`
	Fingerprint     string    `json:"fingerprint,omitempty"`
	incoming        map[string]bool
}

// Takes reports whether the device lists a packet type as incoming.
func (d Device) Takes(typ string) bool { return d.incoming[typ] }

// IncomingFile describes a file a device shares.
type IncomingFile struct {
	Name         string
	Size         int64
	CreationTime int64
	LastModified int64
}

// Events receives what the devices send. Methods run on the node's goroutines and must not call
// back into the node synchronously while holding their own locks.
type Events interface {
	DevicesChanged()
	PairRequested(d Device)
	Paired(t TrustedDevice)
	Unpaired(d Device)
	PairFailed(d Device, reason string)
	Ping(d Device, message string)
	Text(d Device, text string)
	URL(d Device, url string)
	// File reads the file's bytes from r; it returns once they are stored.
	File(d Device, f IncomingFile, r io.Reader) error
	Notification(d Device, n NotificationBody)
	// Notice is a line for the device's conversation, such as a refused file.
	Notice(d Device, text string)
}

// Options configure a node.
type Options struct {
	Identity   *Identity
	Name       string
	DeviceType string // "phone" or "desktop"
	Events     Events
	Log        zerolog.Logger
	Trusted    []TrustedDevice
	// Addresses are hosts the announcement also goes to, for networks that drop broadcasts.
	Addresses []string
	// Loopback is for tests: every socket binds 127.0.0.1 on an ephemeral port, nothing is
	// broadcast, loopback senders are accepted, and the port ranges and rate limits are off.
	Loopback    bool
	PairTimeout time.Duration
	Now         func() time.Time

	// HealthInterval is how often the supervisor probes the TCP listener and retries a missing UDP
	// socket while the app is on screen; 0 is 30 seconds (kdeconnect.md "Self-healing").
	HealthInterval time.Duration
	// Foreground: the app is on screen at start. SetForeground follows it afterwards.
	Foreground bool
	// NewTimer makes the supervisor's timer; nil is time.NewTimer.
	NewTimer func(time.Duration) Timer
	// RetryMin and RetryMax bound the exponential backoff of reopening; 0 is 1 second and 1 minute.
	RetryMin, RetryMax time.Duration
	// Listen opens the TCP listener; nil is net.Listen.
	Listen func(network, addr string) (net.Listener, error)
	// ListenPacket opens the UDP discovery socket; nil binds it with address reuse.
	ListenPacket func(network, addr string) (net.PacketConn, error)
	// Probe checks that the TCP listener on port accepts connections; nil dials it on loopback.
	Probe func(port int) error
	// NetworkKey describes the interfaces and their addresses, compared on network events; nil lists them.
	NetworkKey func() string
}

type device struct {
	id, name, typ string
	version       int
	cert          []byte // the pinned certificate when trusted, else the last one seen
	trusted       bool
	state         PairState
	pairTS        int64
	pairID        string
	pairDeadline  time.Time
	pairAnswering bool
	pairTimer     *time.Timer
	link          *link
	incoming      map[string]bool
}

type link struct {
	n       *Node
	devID   string
	conn    *tls.Conn
	cert    []byte
	dialer  string // the device ID of the side that opened the TCP connection
	started time.Time
	wmu     sync.Mutex
	once    sync.Once
}

// Node is most's KDE Connect device.
type Node struct {
	opts    Options
	cert    *tls.Certificate
	log     zerolog.Logger
	now     func() time.Time
	timeout time.Duration

	mu      sync.Mutex
	name    string
	addrs   []string
	devices map[string]*device
	tcp     net.Listener
	tcpPort atomic.Int32
	udp     net.PacketConn
	running bool
	stop    chan struct{}
	kick    chan struct{}
	// mode wakes the announcement loop when the app goes on or off screen.
	mode    chan struct{}
	wg      sync.WaitGroup
	rateIP  map[string]time.Time
	rateDev map[string]time.Time

	// Self-healing state (health.go).
	health     chan struct{}
	tcpRetry   backoff
	udpRetry   backoff
	probeFails int
	netKey     string
	foreground bool
	kicks      int
	// lastWakeAnnounce is the last background wake-up's announcement, without a monotonic reading.
	lastWakeAnnounce time.Time
}

// NewNode builds a node; Start runs it.
func NewNode(o Options) (*Node, error) {
	if o.Identity == nil || o.Events == nil {
		return nil, errors.New("kdeconnect: identity and events are required")
	}
	cert, err := o.Identity.Certificate()
	if err != nil {
		return nil, err
	}
	if o.DeviceType == "" {
		o.DeviceType = "phone"
	}
	n := &Node{opts: o, cert: cert, log: o.Log, now: o.Now, timeout: o.PairTimeout, name: CleanName(o.Name), foreground: o.Foreground,
		addrs: append([]string(nil), o.Addresses...), devices: map[string]*device{}}
	if n.now == nil {
		n.now = time.Now
	}
	if n.timeout == 0 {
		n.timeout = defaultPairTimeout
	}
	if n.opts.HealthInterval == 0 {
		n.opts.HealthInterval = 30 * time.Second
	}
	if n.opts.RetryMin == 0 {
		n.opts.RetryMin = time.Second
	}
	if n.opts.RetryMax == 0 {
		n.opts.RetryMax = time.Minute
	}
	if n.name == "" {
		n.name = "mux"
	}
	for _, t := range o.Trusted {
		if ValidDeviceID(t.ID) && len(t.Cert) > 0 {
			n.devices[t.ID] = &device{id: t.ID, name: t.Name, typ: t.Type, version: t.ProtocolVersion, cert: t.Cert,
				trusted: true, state: PairPaired}
		}
	}
	return n, nil
}

// ID is most's device ID.
func (n *Node) ID() string { return n.opts.Identity.DeviceID }

// Start opens the TCP and UDP sockets and announces the device.
func (n *Node) Start() error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.running {
		return nil
	}
	tcp, err := n.listenTCP()
	if err != nil {
		return err
	}
	n.tcp = tcp
	n.tcpPort.Store(int32(tcp.Addr().(*net.TCPAddr).Port))
	udp, err := n.listenUDP()
	if err != nil {
		n.log.Warn().Str("error", errClass(err)).Msg("KDE Connect: the discovery port is taken; announcing only")
	}
	n.udp = udp
	n.running = true
	n.stop = make(chan struct{})
	n.kick = make(chan struct{}, 1)
	n.mode = make(chan struct{}, 1)
	n.health = make(chan struct{}, 1)
	n.tcpRetry, n.udpRetry, n.probeFails, n.kicks = backoff{}, backoff{}, 0, 0
	n.netKey = n.networkKey()
	n.rateIP, n.rateDev = map[string]time.Time{}, map[string]time.Time{}
	n.wg.Add(3)
	go n.acceptLoop(tcp)
	go n.announceLoop(n.stop, n.kick, n.mode)
	go n.supervise(n.stop, n.health)
	if n.udp != nil {
		n.wg.Add(1)
		go n.udpLoop(n.udp)
	}
	n.log.Info().Str("device", n.ID()).Int("tcp_port", n.TCPPort()).Bool("udp", n.udp != nil).Msg("KDE Connect listening")
	return nil
}

func (n *Node) bindHost() string {
	if n.opts.Loopback {
		return "127.0.0.1"
	}
	return ""
}

func (n *Node) listenTCP() (net.Listener, error) {
	if n.opts.Loopback {
		return n.listen("tcp4", "127.0.0.1:0")
	}
	var last error
	for port := minTCPPort; port <= maxTCPPort; port++ {
		l, err := n.listen("tcp", ":"+strconv.Itoa(port))
		if err == nil {
			return l, nil
		}
		last = err
	}
	return nil, fmt.Errorf("kdeconnect: no free TCP port from %d to %d: %w", minTCPPort, maxTCPPort, last)
}

// listenUDP binds the discovery port with address reuse; nil and the error when it is taken.
func (n *Node) listenUDP() (net.PacketConn, error) {
	addr := ":" + strconv.Itoa(udpPort)
	if n.opts.Loopback {
		addr = "127.0.0.1:0"
	}
	if n.opts.ListenPacket != nil {
		return n.opts.ListenPacket("udp4", addr)
	}
	lc := net.ListenConfig{Control: reuseAddr}
	return lc.ListenPacket(context.Background(), "udp4", addr)
}

// TCPPort is the port links are accepted on.
func (n *Node) TCPPort() int { return int(n.tcpPort.Load()) }

// UDPAddr is the discovery socket's address, for tests.
func (n *Node) UDPAddr() string {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.udp == nil {
		return ""
	}
	return n.udp.LocalAddr().String()
}

// Running reports whether the node is listening.
func (n *Node) Running() bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.running
}

// Stop closes every socket and link.
func (n *Node) Stop() {
	n.mu.Lock()
	if !n.running {
		n.mu.Unlock()
		return
	}
	n.running = false
	close(n.stop)
	if n.tcp != nil {
		n.tcp.Close()
	}
	if n.udp != nil {
		n.udp.Close()
	}
	var links []*link
	var expired []Device
	for _, d := range n.devices {
		if d.state == PairRequestedByPeer {
			expired = append(expired, n.snapshotLocked(d))
		}
		if d.link != nil {
			links = append(links, d.link)
			d.link = nil
		}
		n.clearPairLocked(d)
	}
	n.mu.Unlock()
	for _, l := range links {
		l.close()
	}
	n.wg.Wait()
	for _, d := range expired {
		n.opts.Events.PairFailed(d, "Device disconnected")
	}
	n.opts.Events.DevicesChanged()
	n.log.Info().Msg("KDE Connect stopped")
}

// SetName changes the device name; the next announcement and links carry it.
func (n *Node) SetName(name string) {
	n.mu.Lock()
	if c := CleanName(name); c != "" {
		n.name = c
	}
	n.mu.Unlock()
	n.Announce()
}

// SetAddresses replaces the hosts the announcement also goes to.
func (n *Node) SetAddresses(addrs []string) {
	n.mu.Lock()
	n.addrs = append([]string(nil), addrs...)
	n.mu.Unlock()
	n.Announce()
}

// Announce sends the announcement now (at start, on screen, on a network change).
func (n *Node) Announce() {
	n.mu.Lock()
	kick := n.kick
	running := n.running
	n.mu.Unlock()
	if !running {
		return
	}
	select {
	case kick <- struct{}{}:
	default:
	}
}

// announceLoop announces when kicked and, only while the app is on screen, every announceEvery
// (kdeconnect.md "Announcement"). In the background no timer runs.
func (n *Node) announceLoop(stop, kick, mode chan struct{}) {
	defer n.wg.Done()
	n.announce()
	for {
		n.mu.Lock()
		fg := n.foreground
		n.mu.Unlock()
		var timer Timer
		var tick <-chan time.Time
		if fg {
			timer = n.newTimer(announceEvery)
			tick = timer.C()
		}
		var stopped, send bool
		select {
		case <-stop:
			stopped = true
		case <-tick:
			send = true
		case <-kick:
			send = true
		case <-mode:
		}
		if timer != nil {
			timer.Stop()
		}
		if stopped {
			return
		}
		if send {
			n.announce()
		}
	}
}

func (n *Node) identityBody(full bool) IdentityBody {
	n.mu.Lock()
	name := n.name
	n.mu.Unlock()
	b := IdentityBody{DeviceID: n.ID(), DeviceName: name, DeviceType: n.opts.DeviceType, ProtocolVersion: ProtocolVersion}
	if full {
		b.IncomingCapabilities, b.OutgoingCapabilities = IncomingCapabilities, OutgoingCapabilities
	}
	return b
}

func (n *Node) announcement() []byte {
	b := n.identityBody(true)
	b.TCPPort = n.TCPPort()
	return NewPacket(TypeIdentity, b).Encode()
}

// announce sends the identity to the broadcast addresses and the user's hosts.
func (n *Node) announce() {
	n.mu.Lock()
	addrs := append([]string(nil), n.addrs...)
	n.mu.Unlock()
	var targets []string
	if !n.opts.Loopback {
		targets = append(targets, broadcastTargets()...)
	}
	for _, a := range addrs {
		if _, _, err := net.SplitHostPort(a); err != nil {
			a = net.JoinHostPort(a, strconv.Itoa(udpPort))
		}
		targets = append(targets, a)
	}
	for _, t := range targets {
		if err := n.sendAnnouncement(t); err != nil {
			n.log.Debug().Err(err).Msg("KDE Connect: announcement not sent")
		}
	}
}

// AnnounceTo sends the announcement to one host:port.
func (n *Node) AnnounceTo(addr string) error { return n.sendAnnouncement(addr) }

func (n *Node) sendAnnouncement(addr string) error {
	ua, err := net.ResolveUDPAddr("udp4", addr)
	if err != nil {
		return err
	}
	msg := n.announcement()
	n.mu.Lock()
	pc := n.udp
	n.mu.Unlock()
	if pc != nil {
		_, err = pc.WriteTo(msg, ua)
		return err
	}
	c, err := net.ListenPacket("udp4", net.JoinHostPort(n.bindHost(), "0"))
	if err != nil {
		return err
	}
	defer c.Close()
	_, err = c.WriteTo(msg, ua)
	return err
}

// broadcastTargets are the limited broadcast and each IPv4 interface's broadcast address. The
// interface list may be unavailable (Android limits it); the limited broadcast is always sent.
func broadcastTargets() []string {
	port := strconv.Itoa(udpPort)
	out := []string{net.JoinHostPort("255.255.255.255", port)}
	ifs, err := net.Interfaces()
	if err != nil {
		return out
	}
	for _, ifc := range ifs {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagBroadcast == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := ifc.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipn, ok := a.(*net.IPNet)
			if !ok || ipn.IP.To4() == nil {
				continue
			}
			ip, mask := ipn.IP.To4(), ipn.Mask
			if len(mask) == net.IPv6len {
				mask = mask[12:]
			}
			bc := make(net.IP, 4)
			for i := range bc {
				bc[i] = ip[i] | ^mask[i]
			}
			out = append(out, net.JoinHostPort(bc.String(), port))
		}
	}
	return out
}

// rateLimited allows one event per key each 500 ms (kdeconnect.md "Announcement").
func (n *Node) rateLimited(m map[string]time.Time, key string) bool {
	if n.opts.Loopback {
		return false
	}
	now := n.now()
	n.mu.Lock()
	defer n.mu.Unlock()
	if len(m) > 1024 {
		for k, t := range m {
			if now.Sub(t) > 500*time.Millisecond {
				delete(m, k)
			}
		}
	}
	if t, ok := m[key]; ok && now.Sub(t) < 500*time.Millisecond {
		return true
	}
	m[key] = now
	return false
}

func (n *Node) udpLoop(pc net.PacketConn) {
	defer n.wg.Done()
	buf := make([]byte, 64<<10)
	for {
		sz, from, err := pc.ReadFrom(buf)
		if err != nil {
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				continue
			}
			n.mu.Lock()
			lost := n.running && n.udp == pc
			if lost {
				n.udp = nil
				n.udpRetry = backoff{}
			}
			n.mu.Unlock()
			if lost {
				_ = pc.Close()
				n.log.Warn().Str("error", errClass(err)).Msg("KDE Connect discovery socket closed; rebinding")
				n.kickHealth()
			}
			return
		}
		ua, ok := from.(*net.UDPAddr)
		if !ok || (ua.IP.IsLoopback() && !n.opts.Loopback) {
			continue
		}
		if n.rateLimited(n.rateIP, ua.IP.String()) {
			continue
		}
		p, err := ParsePacket(bytes.TrimSpace(buf[:sz]))
		if err != nil || p.Type != TypeIdentity {
			continue
		}
		var b IdentityBody
		if p.Decode(&b) != nil || !ValidDeviceID(b.DeviceID) || b.DeviceID == n.ID() {
			continue
		}
		if b.ProtocolVersion < ProtocolVersion {
			n.log.Debug().Int("version", b.ProtocolVersion).Msg("KDE Connect: ignoring a device with an older protocol")
			continue
		}
		if !n.opts.Loopback && (b.TCPPort < minTCPPort || b.TCPPort > maxTCPPort) {
			continue
		}
		if n.rateLimited(n.rateDev, b.DeviceID) || !n.needsIdentity(b) {
			continue
		}
		host := ua.IP.String()
		if v4 := ua.IP.To4(); v4 != nil {
			host = v4.String()
		}
		go n.dial(host, b.TCPPort, b.DeviceID, b.ProtocolVersion, ua)
	}
}

func (n *Node) needsIdentity(b IdentityBody) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	d := n.devices[b.DeviceID]
	if d == nil || d.link == nil {
		return true
	}
	// Discovery only prompts a new handshake. The secure identity supplies the accepted name.
	name := CleanName(b.DeviceName)
	return d.trusted && name != "" && name != d.name
}

func keepAlive(c net.Conn) {
	if tc, ok := c.(*net.TCPConn); ok {
		_ = tc.SetKeepAliveConfig(net.KeepAliveConfig{Enable: true, Idle: 30 * time.Second, Interval: 10 * time.Second, Count: 3})
		_ = tc.SetNoDelay(true)
	}
}

// dial connects to a device that announced itself: a plain connection packet, then most is the
// TLS server.
func (n *Node) dial(host string, port int, deviceID string, version int, from *net.UDPAddr) {
	if !n.Running() {
		return
	}
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(host, strconv.Itoa(port)), 5*time.Second)
	if err != nil {
		n.log.Debug().Err(err).Msg("KDE Connect: could not connect; asking for a reverse connection")
		// The device may reach most where most cannot reach it.
		_ = n.sendAnnouncement(from.String())
		return
	}
	keepAlive(conn)
	cp := n.identityBody(false)
	cp.TargetDeviceID, cp.TargetProtocolVersion = deviceID, version
	_ = conn.SetDeadline(time.Now().Add(handshakeTimeout))
	if _, err = conn.Write(NewPacket(TypeIdentity, cp).Encode()); err != nil {
		conn.Close()
		return
	}
	tc := tls.Server(conn, n.tlsConfig(deviceID, true))
	if err = tc.Handshake(); err != nil {
		n.log.Debug().Err(err).Msg("KDE Connect: TLS handshake failed")
		conn.Close()
		return
	}
	n.secured(tc, deviceID, version, n.ID())
}

func (n *Node) acceptLoop(l net.Listener) {
	defer n.wg.Done()
	delay := 5 * time.Millisecond
	for {
		conn, err := l.Accept()
		if err != nil {
			if temporaryAccept(err) && n.Running() {
				// Out of file descriptors and the like: wait and keep the listener.
				time.Sleep(delay)
				if delay *= 2; delay > time.Second {
					delay = time.Second
				}
				continue
			}
			n.mu.Lock()
			lost := n.running && n.tcp == l
			if lost {
				n.tcp = nil
				n.tcpRetry = backoff{}
			}
			n.mu.Unlock()
			_ = l.Close()
			if lost {
				n.log.Warn().Str("error", errClass(err)).Int("tcp_port", n.TCPPort()).Msg("KDE Connect listener stopped; reopening")
				n.kickHealth()
			}
			return
		}
		delay = 5 * time.Millisecond
		go n.accepted(conn)
	}
}

// accepted handles a device connecting to most: its plain connection packet, then most is the TLS
// client.
func (n *Node) accepted(conn net.Conn) {
	host, _, _ := net.SplitHostPort(conn.RemoteAddr().String())
	if n.rateLimited(n.rateIP, "tcp/"+host) {
		conn.Close()
		return
	}
	keepAlive(conn)
	_ = conn.SetDeadline(time.Now().Add(identityTimeout))
	line, err := readPlainLine(conn, maxIdentityPacket)
	if err != nil {
		conn.Close()
		return
	}
	p, err := ParsePacket(line)
	var b IdentityBody
	if err != nil || p.Type != TypeIdentity || p.Decode(&b) != nil || !ValidDeviceID(b.DeviceID) || b.DeviceID == n.ID() {
		conn.Close()
		return
	}
	if (b.TargetDeviceID != "" && b.TargetDeviceID != n.ID()) ||
		(b.TargetProtocolVersion != 0 && b.TargetProtocolVersion != ProtocolVersion) || b.ProtocolVersion < ProtocolVersion {
		n.log.Debug().Msg("KDE Connect: a connection for another device or protocol")
		conn.Close()
		return
	}
	_ = conn.SetDeadline(time.Now().Add(handshakeTimeout))
	tc := tls.Client(conn, n.tlsConfig(b.DeviceID, false))
	if err = tc.Handshake(); err != nil {
		n.log.Debug().Err(err).Msg("KDE Connect: TLS handshake failed")
		conn.Close()
		return
	}
	n.secured(tc, b.DeviceID, b.ProtocolVersion, b.DeviceID)
}

// readPlainLine reads up to a newline byte by byte, so nothing past it (the TLS handshake) is
// consumed.
func readPlainLine(r io.Reader, max int) ([]byte, error) {
	var line []byte
	one := make([]byte, 1)
	for len(line) <= max {
		if _, err := io.ReadFull(r, one); err != nil {
			return nil, err
		}
		if one[0] == '\n' {
			if len(bytes.TrimSpace(line)) == 0 {
				line = line[:0]
				continue
			}
			return line, nil
		}
		line = append(line, one[0])
	}
	return nil, errors.New("kdeconnect: identity too large")
}

// pinned is a trusted device's certificate, or nil.
func (n *Node) pinned(id string) []byte {
	n.mu.Lock()
	defer n.mu.Unlock()
	if d := n.devices[id]; d != nil && d.trusted {
		return d.cert
	}
	return nil
}

// tlsConfig checks the peer's certificate: it must name the device ID, and must be the pinned one
// for a paired device. Each side asks for the other's certificate.
func (n *Node) tlsConfig(deviceID string, server bool) *tls.Config {
	return n.tlsConfigFor(deviceID, "", server)
}

func (n *Node) tlsConfigFor(deviceID, fingerprint string, server bool) *tls.Config {
	cfg := &tls.Config{
		Certificates:       []tls.Certificate{*n.cert},
		MinVersion:         tls.VersionTLS12,
		InsecureSkipVerify: true, // self-signed; checked below
		VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
			if len(raw) == 0 {
				return errors.New("kdeconnect: no certificate")
			}
			c, err := x509.ParseCertificate(raw[0])
			if err != nil {
				return err
			}
			if c.Subject.CommonName != deviceID {
				return errors.New("kdeconnect: the certificate does not name the device")
			}
			if pin := n.pinned(deviceID); (pin != nil && !bytes.Equal(pin, raw[0])) ||
				(fingerprint != "" && CertFingerprint(raw[0]) != fingerprint) {
				n.log.Warn().Str("device", deviceID).Msg("KDE Connect: a paired device presented another certificate")
				return errors.New("kdeconnect: the certificate changed")
			}
			return nil
		},
	}
	if server {
		cfg.ClientAuth = tls.RequireAnyClientCert
	}
	return cfg
}

// secured exchanges the full identities over TLS and adds the link.
func (n *Node) secured(tc *tls.Conn, deviceID string, version int, dialer string) {
	_ = tc.SetDeadline(time.Now().Add(identityTimeout))
	if _, err := tc.Write(NewPacket(TypeIdentity, n.identityBody(true)).Encode()); err != nil {
		tc.Close()
		return
	}
	line, err := readPlainLine(tc, maxIdentityPacket)
	if err != nil {
		tc.Close()
		return
	}
	p, err := ParsePacket(line)
	var b IdentityBody
	if err != nil || p.Type != TypeIdentity || p.Decode(&b) != nil || CleanName(b.DeviceName) == "" {
		n.log.Debug().Msg("KDE Connect: no valid identity after the handshake")
		tc.Close()
		return
	}
	if b.DeviceID != deviceID || b.ProtocolVersion != version {
		n.log.Debug().Msg("KDE Connect: the identity changed during the handshake")
		tc.Close()
		return
	}
	_ = tc.SetDeadline(time.Time{})
	state := tc.ConnectionState()
	if len(state.PeerCertificates) == 0 {
		tc.Close()
		return
	}
	l := &link{n: n, devID: deviceID, conn: tc, cert: state.PeerCertificates[0].Raw, dialer: dialer, started: n.now()}
	if !n.addLink(l, b) {
		tc.Close()
		return
	}
	n.wg.Add(1)
	go l.readLoop()
	n.opts.Events.DevicesChanged()
}

func (n *Node) addLink(l *link, b IdentityBody) bool {
	n.mu.Lock()
	if !n.running {
		n.mu.Unlock()
		return false
	}
	d := n.devices[l.devID]
	if d == nil {
		unpaired := 0
		for _, o := range n.devices {
			if !o.trusted && o.link != nil {
				unpaired++
			}
		}
		if unpaired >= maxUnpairedLinks {
			n.mu.Unlock()
			return false
		}
		d = &device{id: l.devID, state: PairNone}
		n.devices[l.devID] = d
	}
	old := d.link
	name := CleanName(b.DeviceName)
	renamed := d.trusted && name != "" && name != d.name
	if !renamed && old != nil && n.now().Sub(old.started) < 5*time.Second && old.dialer != l.dialer {
		// Both sides connected at once: both keep the link the larger device ID opened.
		preferred := n.ID()
		if l.devID > preferred {
			preferred = l.devID
		}
		if old.dialer == preferred {
			n.mu.Unlock()
			return false
		}
	}
	if name != "" {
		d.name = name
	}
	d.typ, d.version = b.DeviceType, b.ProtocolVersion
	d.incoming = map[string]bool{}
	for _, c := range b.IncomingCapabilities {
		d.incoming[c] = true
	}
	var expired Device
	if !d.trusted {
		if old != nil {
			if d.state == PairRequestedByPeer {
				expired = n.snapshotLocked(d)
			}
			n.clearPairLocked(d)
		}
		d.cert = l.cert
	}
	d.link = l
	n.mu.Unlock()
	if old != nil {
		old.close()
	}
	if expired.RequestID != "" {
		n.opts.Events.PairFailed(expired, "Device disconnected")
	}
	n.log.Info().Str("device", l.devID).Bool("paired", d.trusted).Msg("KDE Connect: device connected")
	return true
}

func (l *link) close() {
	l.once.Do(func() { l.conn.Close() })
}

func (l *link) readLoop() {
	n := l.n
	defer n.wg.Done()
	r := newLineReader(l.conn)
	for {
		line, err := r.next(maxPacket)
		if err != nil {
			break
		}
		p, err := ParsePacket(line)
		if err != nil {
			continue
		}
		n.handle(l, p)
	}
	l.close()
	n.mu.Lock()
	d := n.devices[l.devID]
	current := d != nil && d.link == l
	var expired Device
	if current {
		if d.state == PairRequestedByPeer {
			expired = n.snapshotLocked(d)
		}
		d.link = nil
		// A pairing in progress cannot finish without a link.
		if d.state == PairRequested || d.state == PairRequestedByPeer {
			n.clearPairLocked(d)
		}
		if !d.trusted {
			delete(n.devices, l.devID)
		}
	}
	n.mu.Unlock()
	if current {
		if expired.RequestID != "" {
			n.opts.Events.PairFailed(expired, "Device disconnected")
		}
		n.log.Info().Str("device", l.devID).Msg("KDE Connect: device disconnected")
		n.opts.Events.DevicesChanged()
	}
}

func (l *link) send(p *Packet) error {
	l.wmu.Lock()
	defer l.wmu.Unlock()
	_ = l.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	_, err := l.conn.Write(p.Encode())
	_ = l.conn.SetWriteDeadline(time.Time{})
	if err != nil {
		l.close()
	}
	return err
}

func (n *Node) snapshotLocked(d *device) Device {
	out := Device{ID: d.id, Name: d.name, Type: d.typ, Reachable: d.link != nil, Paired: d.trusted, State: d.state,
		incoming: d.incoming}
	if out.Name == "" {
		out.Name = d.id
	}
	if d.link != nil {
		out.Address = d.link.conn.RemoteAddr().String()
	}
	if len(d.cert) > 0 {
		out.Fingerprint = CertFingerprint(d.cert)
	}
	if (d.state == PairRequested || d.state == PairRequestedByPeer) && len(d.cert) > 0 {
		out.VerificationKey, _ = VerificationKey(n.cert.Certificate[0], d.cert, d.pairTS)
	}
	if d.state == PairRequestedByPeer && !d.pairAnswering && n.now().Before(d.pairDeadline) {
		out.RequestID, out.RequestExpires = d.pairID, d.pairDeadline.UnixMilli()
	}
	return out
}

// Devices lists the paired devices and the ones connected now, paired first, then by name.
func (n *Node) Devices() []Device {
	n.mu.Lock()
	out := make([]Device, 0, len(n.devices))
	for _, d := range n.devices {
		out = append(out, n.snapshotLocked(d))
	}
	n.mu.Unlock()
	sort.Slice(out, func(i, j int) bool {
		if out[i].Paired != out[j].Paired {
			return out[i].Paired
		}
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// Device is one device's snapshot.
func (n *Node) Device(id string) (Device, bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	d := n.devices[id]
	if d == nil {
		return Device{}, false
	}
	return n.snapshotLocked(d), true
}

func (n *Node) handle(l *link, p *Packet) {
	switch p.Type {
	case TypeIdentity:
		return
	case TypePair:
		var b PairBody
		if p.Decode(&b) == nil {
			n.handlePair(l, b)
		}
		return
	}
	n.mu.Lock()
	d := n.devices[l.devID]
	if d == nil || !d.trusted || d.link != l {
		n.mu.Unlock()
		n.log.Debug().Str("type", p.Type).Msg("KDE Connect: ignoring a packet from an unpaired device")
		return
	}
	dev := n.snapshotLocked(d)
	n.mu.Unlock()
	ev := n.opts.Events
	switch p.Type {
	case TypePing:
		var b PingBody
		_ = p.Decode(&b)
		ev.Ping(dev, b.Message)
	case TypeShare:
		var b ShareBody
		if p.Decode(&b) != nil {
			return
		}
		switch {
		case p.PayloadTransferInfo != nil || b.Filename != "":
			n.receiveFile(l, dev, p, b)
		case b.Text != "":
			ev.Text(dev, b.Text)
		case b.URL != "":
			ev.URL(dev, b.URL)
		}
	case TypeShareUpdate:
		// The totals of a multi-file share; each file comes as its own share.
	case TypeNotification:
		var b NotificationBody
		if p.Decode(&b) != nil || b.IsCancel || (b.Title == "" && b.Text == "" && b.Ticker == "") {
			return
		}
		// The icon, if any, is not fetched (kdeconnect.md "Files").
		ev.Notification(dev, b)
	}
}

// ---- pairing ----

func (n *Node) clearPairLocked(d *device) {
	if d.pairTimer != nil {
		d.pairTimer.Stop()
		d.pairTimer = nil
	}
	if d.state != PairPaired {
		d.state = PairNone
	}
	d.pairID = ""
	d.pairDeadline = time.Time{}
	d.pairAnswering = false
}

func (n *Node) startPairTimerLocked(d *device) {
	if d.pairTimer != nil {
		d.pairTimer.Stop()
	}
	d.pairID = uuid.NewString()
	d.pairDeadline = n.now().Add(n.timeout)
	id, request := d.id, d.pairID
	d.pairTimer = time.AfterFunc(n.timeout, func() { n.pairTimedOut(id, request) })
}

func (n *Node) pairTimedOut(id, request string) {
	n.mu.Lock()
	d := n.devices[id]
	if d == nil || d.pairID != request || d.pairAnswering {
		n.mu.Unlock()
		return
	}
	l := d.link
	snap := n.snapshotLocked(d)
	if d.state == PairRequestedByPeer {
		snap.RequestID = request
	}
	n.clearPairLocked(d)
	n.mu.Unlock()
	if l != nil {
		_ = l.send(NewPacket(TypePair, PairBody{Pair: false}))
	}
	n.opts.Events.PairFailed(snap, "Timed out")
	n.opts.Events.DevicesChanged()
}

func (n *Node) handlePair(l *link, b PairBody) {
	ev := n.opts.Events
	n.mu.Lock()
	d := n.devices[l.devID]
	if d == nil || d.link != l {
		n.mu.Unlock()
		return
	}
	if b.Pair {
		switch d.state {
		case PairRequested:
			n.pairedLocked(d)
			t := TrustedDevice{ID: d.id, Name: d.name, Type: d.typ, Cert: d.cert, ProtocolVersion: d.version}
			n.mu.Unlock()
			ev.Paired(t)
			ev.DevicesChanged()
			return
		case PairRequestedByPeer:
			n.mu.Unlock()
			return
		case PairPaired:
			if b.Timestamp == nil {
				n.mu.Unlock()
				return // an accept from a device already trusted
			}
			// A paired device asking again has forgotten most: unpair, then treat it as new.
			n.unpairedLocked(d)
			snap := n.snapshotLocked(d)
			n.mu.Unlock()
			ev.Unpaired(snap)
			n.mu.Lock()
			if d = n.devices[l.devID]; d == nil || d.link != l {
				n.mu.Unlock()
				return
			}
		}
		if b.Timestamp == nil {
			n.mu.Unlock()
			return
		}
		ts := *b.Timestamp
		if diff := n.now().Unix() - ts; diff > int64(allowedClockSkew/time.Second) || -diff > int64(allowedClockSkew/time.Second) {
			snap := n.snapshotLocked(d)
			n.mu.Unlock()
			ev.PairFailed(snap, "Device clocks are out of sync")
			return
		}
		d.state, d.pairTS = PairRequestedByPeer, ts
		n.startPairTimerLocked(d)
		snap := n.snapshotLocked(d)
		n.mu.Unlock()
		ev.PairRequested(snap)
		ev.DevicesChanged()
		return
	}
	switch d.state {
	case PairRequested, PairRequestedByPeer:
		snap := n.snapshotLocked(d)
		n.clearPairLocked(d)
		n.mu.Unlock()
		ev.PairFailed(snap, "Cancelled by the other device")
		ev.DevicesChanged()
	case PairPaired:
		n.unpairedLocked(d)
		snap := n.snapshotLocked(d)
		n.mu.Unlock()
		ev.Unpaired(snap)
		ev.DevicesChanged()
	default:
		n.mu.Unlock()
	}
}

func (n *Node) pairedLocked(d *device) {
	n.clearPairLocked(d)
	d.state, d.trusted = PairPaired, true
	n.log.Info().Str("device", d.id).Msg("KDE Connect: paired")
}

func (n *Node) unpairedLocked(d *device) {
	n.clearPairLocked(d)
	d.state, d.trusted = PairNone, false
	if d.link != nil {
		d.cert = d.link.cert
	}
	n.log.Info().Str("device", d.id).Msg("KDE Connect: unpaired")
}

// ErrNotConnected is returned for a device without a link.
var ErrNotConnected = errors.New("not connected")

// RequestPair asks a connected device to pair.
func (n *Node) RequestPair(id string) error {
	n.mu.Lock()
	d := n.devices[id]
	if d == nil || d.link == nil {
		n.mu.Unlock()
		return ErrNotConnected
	}
	switch d.state {
	case PairPaired:
		n.mu.Unlock()
		return nil
	case PairRequestedByPeer:
		n.mu.Unlock()
		return errors.New("answer the device’s pairing request in its conversation")
	}
	d.state, d.pairTS = PairRequested, n.now().Unix()
	n.startPairTimerLocked(d)
	l, ts := d.link, d.pairTS
	n.mu.Unlock()
	if err := l.send(NewPacket(TypePair, PairBody{Pair: true, Timestamp: &ts})); err != nil {
		n.mu.Lock()
		n.clearPairLocked(d)
		n.mu.Unlock()
		n.opts.Events.DevicesChanged()
		return err
	}
	n.opts.Events.DevicesChanged()
	return nil
}

// RespondPair answers exactly one still-live request on the link that received it.
func (n *Node) RespondPair(id, request string, accept bool) error {
	n.mu.Lock()
	d := n.devices[id]
	if d == nil || d.link == nil || !n.running || d.state != PairRequestedByPeer || request == "" ||
		d.pairID != request || d.pairAnswering || !n.now().Before(d.pairDeadline) {
		n.mu.Unlock()
		return errors.New("the pairing request has expired")
	}
	l := d.link
	snap := n.snapshotLocked(d)
	d.pairAnswering = true
	d.pairTimer.Stop()
	n.mu.Unlock()
	err := l.send(NewPacket(TypePair, PairBody{Pair: accept}))
	n.mu.Lock()
	if n.devices[id] != d || d.link != l || d.pairID != request || !n.running {
		n.mu.Unlock()
		return errors.New("the device connection changed")
	}
	if err == nil && accept {
		n.pairedLocked(d)
	} else {
		n.clearPairLocked(d)
	}
	t := TrustedDevice{ID: d.id, Name: d.name, Type: d.typ, Cert: d.cert, ProtocolVersion: d.version}
	n.mu.Unlock()
	if err != nil {
		n.opts.Events.PairFailed(snap, "Device disconnected")
	} else if accept {
		n.opts.Events.Paired(t)
	}
	n.opts.Events.DevicesChanged()
	return err
}

// RejectPair cancels our outgoing request.
func (n *Node) RejectPair(id string) error {
	n.mu.Lock()
	d := n.devices[id]
	if d == nil || d.state != PairRequested {
		n.mu.Unlock()
		return nil
	}
	n.clearPairLocked(d)
	l := d.link
	n.mu.Unlock()
	if l != nil {
		_ = l.send(NewPacket(TypePair, PairBody{Pair: false}))
	}
	n.opts.Events.DevicesChanged()
	return nil
}

// Unpair tells the device, if connected, and forgets its certificate.
func (n *Node) Unpair(id string) error {
	return n.UnpairFingerprint(id, "")
}

// UnpairFingerprint optionally binds the unpair action to the certificate the user reviewed.
func (n *Node) UnpairFingerprint(id, fingerprint string) error {
	n.mu.Lock()
	d := n.devices[id]
	if fingerprint != "" && (d == nil || !d.trusted || CertFingerprint(d.cert) != fingerprint) {
		n.mu.Unlock()
		return errors.New("the original device is not paired")
	}
	if d == nil {
		n.mu.Unlock()
		return nil
	}
	l := d.link
	wasPaired := d.trusted
	n.unpairedLocked(d)
	if l == nil {
		delete(n.devices, id)
	}
	snap := n.snapshotLocked(d)
	n.mu.Unlock()
	if l != nil {
		_ = l.send(NewPacket(TypePair, PairBody{Pair: false}))
	}
	if wasPaired {
		n.opts.Events.Unpaired(snap)
	}
	n.opts.Events.DevicesChanged()
	return nil
}

// ---- sending ----

func (n *Node) pairedLinkFor(id, typ, fingerprint string) (*link, Device, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	d := n.devices[id]
	if d == nil || !d.trusted || (fingerprint != "" && CertFingerprint(d.cert) != fingerprint) {
		return nil, Device{}, errors.New("the original device is not paired")
	}
	if d.link == nil {
		return nil, n.snapshotLocked(d), ErrNotConnected
	}
	if !d.incoming[typ] {
		return nil, n.snapshotLocked(d), fmt.Errorf("%s does not take %s", d.name, typ)
	}
	return d.link, n.snapshotLocked(d), nil
}

// Ping sends a ping, with an optional message.
func (n *Node) Ping(id, message string) error {
	return n.PingTo(id, "", message)
}

// PingTo sends only to the original paired certificate when fingerprint is set.
func (n *Node) PingTo(id, fingerprint, message string) error {
	l, _, err := n.pairedLinkFor(id, TypePing, fingerprint)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrShareNotSent, err)
	}
	return l.send(NewPacket(TypePing, PingBody{Message: message}))
}

// SendText shares text; the computer copies it to its clipboard and shows it.
func (n *Node) SendText(id, text string) error {
	return n.SendTextTo(id, "", text)
}

// ErrShareNotSent identifies a share rejected before any payload or notification was written.
var ErrShareNotSent = errors.New("share not sent")

// SendTextTo shares only with the original paired certificate when fingerprint is set.
func (n *Node) SendTextTo(id, fingerprint, text string) error {
	l, _, err := n.pairedLinkFor(id, TypeShare, fingerprint)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrShareNotSent, err)
	}
	return l.send(NewPacket(TypeShare, ShareBody{Text: text}))
}

// SendFile shares one file of size bytes read from r. It returns once the device has read it all.
func (n *Node) SendFile(id, name string, size int64, modified time.Time, r io.Reader) error {
	return n.SendFileTo(id, "", name, size, modified, r)
}

// SendFileTo shares only with the original paired certificate when fingerprint is set.
func (n *Node) SendFileTo(id, fingerprint, name string, size int64, modified time.Time, r io.Reader) error {
	_, err := n.SendFileConfirmed(id, fingerprint, name, size, modified, r)
	return err
}

// payloadCloseWait is how long the sender waits for the device to close the payload connection
// after the last byte (kdeconnect.md "What the user sees").
var payloadCloseWait = 30 * time.Second

// SendFileConfirmed is SendFileTo that also reports delivery: true once the device closed the
// payload connection after taking every byte. A device closes it only when it has read the whole
// payload; one that stops early leaves bytes unread and resets the connection instead.
func (n *Node) SendFileConfirmed(id, fingerprint, name string, size int64, modified time.Time, r io.Reader) (bool, error) {
	l, _, err := n.pairedLinkFor(id, TypeShare, fingerprint)
	if err != nil {
		return false, fmt.Errorf("%w: %w", ErrShareNotSent, err)
	}
	ln, err := n.listenPayload()
	if err != nil {
		return false, fmt.Errorf("%w: %w", ErrShareNotSent, err)
	}
	defer ln.Close()
	ms := modified.UnixMilli()
	p := NewPacket(TypeShare, ShareBody{Filename: name, CreationTime: ms, LastModified: ms})
	p.PayloadSize = size
	p.PayloadTransferInfo = &TransferInfo{Port: ln.Addr().(*net.TCPAddr).Port}
	if err = l.send(p); err != nil {
		return false, err
	}
	if tl, ok := ln.(*net.TCPListener); ok {
		_ = tl.SetDeadline(time.Now().Add(payloadAcceptTimeout))
	}
	conn, err := ln.Accept()
	if err != nil {
		return false, fmt.Errorf("the device did not fetch the file: %w", err)
	}
	defer conn.Close()
	keepAlive(conn)
	tc := tls.Server(conn, n.tlsConfigFor(id, fingerprint, true))
	_ = tc.SetDeadline(time.Now().Add(handshakeTimeout))
	if err = tc.Handshake(); err != nil {
		return false, err
	}
	_ = tc.SetDeadline(time.Time{})
	if _, err = io.CopyN(tc, r, size); err != nil {
		return false, err
	}
	delivered := peerClosedCleanly(tc, payloadCloseWait)
	_ = conn.Close()
	return delivered, nil
}

// peerClosedCleanly waits up to wait for the device to close a payload connection whose bytes
// were all written. Nothing more is written, so a device that read everything has nothing unread
// when it closes: a clean close (with or without TLS close_notify) means it read every byte. One
// that stopped early leaves bytes unread, and its close resets the connection instead.
func peerClosedCleanly(c net.Conn, wait time.Duration) bool {
	_ = c.SetReadDeadline(time.Now().Add(wait))
	_, err := c.Read(make([]byte, 1))
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
}

func (n *Node) listenPayload() (net.Listener, error) {
	if n.opts.Loopback {
		return net.Listen("tcp4", "127.0.0.1:0")
	}
	var last error
	for port := minPayloadPort; port <= maxPayloadPort; port++ {
		l, err := net.Listen("tcp", ":"+strconv.Itoa(port))
		if err == nil {
			return l, nil
		}
		last = err
	}
	return nil, fmt.Errorf("no free port for the file: %w", last)
}

// receiveFile fetches a shared file from the port the device named; most is the TLS client.
func (n *Node) receiveFile(l *link, dev Device, p *Packet, b ShareBody) {
	ev := n.opts.Events
	name := b.Filename
	if name == "" {
		name = strconv.FormatInt(n.now().UnixMilli(), 10)
	}
	f := IncomingFile{Name: name, Size: p.PayloadSize, CreationTime: b.CreationTime, LastModified: b.LastModified}
	if p.PayloadSize > MaxFileSize {
		ev.Notice(dev, fmt.Sprintf("A file was not received: %s is %.0f MB, larger than %d MB", name,
			float64(p.PayloadSize)/1e6, MaxFileSize>>20))
		return
	}
	if p.PayloadSize <= 0 || p.PayloadTransferInfo == nil {
		_ = ev.File(dev, f, bytes.NewReader(nil))
		return
	}
	host, _, err := net.SplitHostPort(l.conn.RemoteAddr().String())
	if err != nil {
		return
	}
	go func() {
		conn, err := net.DialTimeout("tcp", net.JoinHostPort(host, strconv.Itoa(p.PayloadTransferInfo.Port)), 10*time.Second)
		if err != nil {
			ev.Notice(dev, "A file was not received: "+name)
			return
		}
		defer conn.Close()
		keepAlive(conn)
		tc := tls.Client(conn, n.tlsConfig(dev.ID, false))
		_ = tc.SetDeadline(time.Now().Add(handshakeTimeout))
		if err = tc.Handshake(); err != nil {
			ev.Notice(dev, "A file was not received: "+name)
			return
		}
		_ = tc.SetDeadline(time.Time{})
		cr := &countingReader{r: io.LimitReader(tc, p.PayloadSize)}
		if err = ev.File(dev, f, cr); err != nil || cr.n != p.PayloadSize {
			n.log.Warn().Err(err).Int64("got", cr.n).Int64("size", p.PayloadSize).Msg("KDE Connect: a file was cut short")
		}
	}()
}

type countingReader struct {
	r io.Reader
	n int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	k, err := c.r.Read(p)
	c.n += int64(k)
	return k, err
}

// lineReader reads packet lines from a link.
type lineReader struct {
	r   io.Reader
	buf []byte
}

func newLineReader(r io.Reader) *lineReader { return &lineReader{r: r} }

func (lr *lineReader) next(max int) ([]byte, error) {
	for {
		if i := bytes.IndexByte(lr.buf, '\n'); i >= 0 {
			line := bytes.TrimSpace(lr.buf[:i])
			lr.buf = lr.buf[i+1:]
			if len(line) == 0 {
				continue
			}
			return append([]byte(nil), line...), nil
		}
		if len(lr.buf) > max {
			return nil, errors.New("kdeconnect: packet too large")
		}
		chunk := make([]byte, 32<<10)
		k, err := lr.r.Read(chunk)
		lr.buf = append(lr.buf, chunk[:k]...)
		if err != nil && k == 0 {
			return nil, err
		}
	}
}
