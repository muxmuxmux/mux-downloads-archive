package irc

import (
	"bufio"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"math/big"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ergochat/irc-go/ircmsg"
)

// fakeServer is a small IRC server for tests: registration, CAP, SASL PLAIN and EXTERNAL, JOIN,
// messages with echo-message, chathistory, MARKREAD, soju's bouncer networks and PING.
type fakeServer struct {
	t   *testing.T
	ln  net.Listener
	tls *tls.Config

	network  string
	caps     map[string]string // advertised capabilities and their values
	accounts map[string]string // SASL and PASS users and passwords
	external bool              // SASL EXTERNAL accepts any client certificate
	networks []BouncerNetwork  // soju networks

	mu        sync.Mutex
	clients   []*fakeClient
	received  []ircmsg.Message
	history   map[string][]fakeLine // by folded target
	seq       int
	dropPings bool
	conns     int
}

type fakeLine struct {
	ts     time.Time
	msgid  string
	source string
	cmd    string
	params []string
	tags   map[string]string
}

type fakeClient struct {
	s       *fakeServer
	conn    net.Conn
	w       *bufio.Writer
	wmu     sync.Mutex
	nick    string
	user    string
	pass    string
	network string // soju network ID bound by the username
	caps    map[string]bool
	inCap   bool
	authed  string
	reg     bool
	saslMec string
}

func newFakeServer(t *testing.T, useTLS bool) *fakeServer {
	t.Helper()
	s := &fakeServer{
		t: t, network: "ExampleNet",
		caps: map[string]string{
			"sasl": "PLAIN,EXTERNAL", "server-time": "", "message-tags": "", "batch": "", "echo-message": "",
			"draft/chathistory": "", "draft/read-marker": "", "away-notify": "", "account-tag": "",
		},
		accounts: map[string]string{},
		history:  map[string][]fakeLine{},
	}
	var err error
	s.ln, err = net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	if useTLS {
		cert := selfSigned(t, "127.0.0.1")
		s.tls = &tls.Config{Certificates: []tls.Certificate{cert}, ClientAuth: tls.RequestClientCert}
	}
	t.Cleanup(func() {
		_ = s.ln.Close()
		s.mu.Lock()
		for _, c := range s.clients {
			_ = c.conn.Close()
		}
		s.mu.Unlock()
	})
	go s.accept()
	return s
}

func (s *fakeServer) port() int { return s.ln.Addr().(*net.TCPAddr).Port }

// rootCAs trusts the server's certificate.
func (s *fakeServer) rootCAs() *x509.CertPool {
	pool := x509.NewCertPool()
	leaf, _ := x509.ParseCertificate(s.tls.Certificates[0].Certificate[0])
	pool.AddCert(leaf)
	return pool
}

func selfSigned(t *testing.T, host string) tls.Certificate {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: host},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IPAddresses: []net.IP{net.ParseIP(host)}, DNSNames: []string{host},
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

// clientCertPEM is a client certificate and key in one PEM text, as the login step takes it.
func clientCertPEM(t *testing.T) string {
	t.Helper()
	cert := selfSigned(t, "127.0.0.1")
	keyDER, _ := x509.MarshalECPrivateKey(cert.PrivateKey.(*ecdsa.PrivateKey))
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Certificate[0]})) +
		string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}))
}

func (s *fakeServer) accept() {
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		if s.tls != nil {
			conn = tls.Server(conn, s.tls)
		}
		c := &fakeClient{s: s, conn: conn, w: bufio.NewWriter(conn), caps: map[string]bool{}}
		s.mu.Lock()
		s.clients = append(s.clients, c)
		s.conns++
		s.mu.Unlock()
		go c.serve()
	}
}

func (s *fakeServer) locked(fn func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn()
}

// got returns the commands clients sent, in order.
func (s *fakeServer) got(cmd string) []ircmsg.Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []ircmsg.Message
	for _, m := range s.received {
		if m.Command == cmd {
			out = append(out, m)
		}
	}
	return out
}

func (s *fakeServer) nextID() string {
	s.seq++
	return "msg" + strconv.Itoa(s.seq)
}

// addHistory stores a message the server's chathistory returns.
func (s *fakeServer) addHistory(target string, l fakeLine) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if l.msgid == "" {
		l.msgid = s.nextID()
	}
	k := casefold("rfc1459", target)
	s.history[k] = append(s.history[k], l)
}

// deliver sends a message from someone to every registered client (of one soju network, when set),
// with the tags each client asked for; it is stored in the history too.
func (s *fakeServer) deliver(network string, l fakeLine, historyTarget string) {
	s.mu.Lock()
	if l.msgid == "" {
		l.msgid = s.nextID()
	}
	if l.ts.IsZero() {
		l.ts = time.Now()
	}
	if historyTarget != "" {
		k := casefold("rfc1459", historyTarget)
		s.history[k] = append(s.history[k], l)
	}
	clients := append([]*fakeClient(nil), s.clients...)
	s.mu.Unlock()
	for _, c := range clients {
		if c.reg && (network == "" || c.network == network) {
			c.sendLine("", l)
		}
	}
}

// dropAll closes every client connection, as a network drop would.
func (s *fakeServer) dropAll() {
	s.mu.Lock()
	clients := s.clients
	s.clients = nil
	s.mu.Unlock()
	for _, c := range clients {
		_ = c.conn.Close()
	}
}

func (c *fakeClient) write(msg ircmsg.Message) {
	line, err := msg.Line()
	if err != nil {
		c.s.t.Errorf("fake server: %v", err)
		return
	}
	c.wmu.Lock()
	defer c.wmu.Unlock()
	_, _ = c.w.WriteString(line)
	_ = c.w.Flush()
}

func (c *fakeClient) reply(cmd string, params ...string) {
	c.write(ircmsg.MakeMessage(nil, "irc.example.net", cmd, params...))
}

// sendLine writes a stored message with the tags the client negotiated.
func (c *fakeClient) sendLine(batch string, l fakeLine) {
	tags := map[string]string{}
	if c.caps["server-time"] {
		tags["time"] = serverTime(l.ts)
	}
	if c.caps["message-tags"] {
		tags["msgid"] = l.msgid
		for k, v := range l.tags {
			tags[k] = v
		}
	}
	if batch != "" {
		tags["batch"] = batch
	}
	if l.cmd == "TAGMSG" && !c.caps["message-tags"] {
		return
	}
	c.write(ircmsg.MakeMessage(tags, l.source, l.cmd, l.params...))
}

func (c *fakeClient) serve() {
	defer c.conn.Close()
	r := bufio.NewReader(c.conn)
	for {
		raw, err := r.ReadString('\n')
		if err != nil {
			return
		}
		msg, err := ircmsg.ParseLine(strings.TrimRight(raw, "\r\n"))
		if err != nil {
			continue
		}
		if msg.Command != "PING" && msg.Command != "PONG" {
			c.s.mu.Lock()
			c.s.received = append(c.s.received, msg)
			c.s.mu.Unlock()
		}
		if !c.handle(msg) {
			return
		}
	}
}

func (c *fakeClient) prefix() string { return c.nick + "!" + c.nick + "@client.example.net" }

func (c *fakeClient) handle(msg ircmsg.Message) bool {
	s := c.s
	p := msg.Params
	switch msg.Command {
	case "CAP":
		if len(p) == 0 {
			return true
		}
		switch p[0] {
		case "LS":
			c.inCap = true
			var list []string
			s.mu.Lock()
			for k, v := range s.caps {
				if v != "" {
					k += "=" + v
				}
				list = append(list, k)
			}
			s.mu.Unlock()
			c.reply("CAP", "*", "LS", strings.Join(list, " "))
		case "REQ":
			for _, name := range strings.Fields(p[1]) {
				s.mu.Lock()
				_, ok := s.caps[name]
				s.mu.Unlock()
				if ok {
					c.caps[name] = true
					c.reply("CAP", "*", "ACK", name)
				} else {
					c.reply("CAP", "*", "NAK", name)
				}
			}
		case "END":
			c.inCap = false
			return c.tryRegister()
		}
	case "PASS":
		c.pass = p[0]
	case "NICK":
		c.nick = p[0]
		if c.reg {
			return true
		}
		return c.tryRegister()
	case "USER":
		c.user = p[0]
		return c.tryRegister()
	case "AUTHENTICATE":
		switch {
		case p[0] == "PLAIN" || p[0] == "EXTERNAL":
			c.saslMec = p[0]
			c.write(ircmsg.MakeMessage(nil, "", "AUTHENTICATE", "+"))
		case c.saslMec == "EXTERNAL":
			tc, ok := c.conn.(*tls.Conn)
			if ok && s.external && len(tc.ConnectionState().PeerCertificates) > 0 {
				c.authed = "certuser"
				c.reply("900", "*", "*", "certuser", "You are now logged in")
				c.reply("903", "*", "SASL authentication successful")
			} else {
				c.reply("904", "*", "SASL authentication failed")
			}
		default:
			raw, _ := base64.StdEncoding.DecodeString(p[0])
			parts := strings.Split(string(raw), "\x00")
			s.mu.Lock()
			ok := len(parts) == 3 && s.accounts[parts[1]] != "" && s.accounts[parts[1]] == parts[2]
			s.mu.Unlock()
			if ok {
				c.authed = parts[1]
				c.bind(parts[1])
				c.reply("900", "*", "*", parts[1], "You are now logged in")
				c.reply("903", "*", "SASL authentication successful")
			} else {
				c.reply("904", "*", "SASL authentication failed")
			}
		}
	case "JOIN":
		for _, ch := range strings.Split(p[0], ",") {
			c.join(ch)
		}
	case "PRIVMSG", "NOTICE", "TAGMSG":
		if c.caps["echo-message"] {
			l := fakeLine{ts: time.Now(), source: c.prefix(), cmd: msg.Command, params: p, tags: msg.ClientOnlyTags()}
			s.mu.Lock()
			l.msgid = s.nextID()
			s.mu.Unlock()
			c.sendLine("", l)
		}
	case "PING":
		s.mu.Lock()
		drop := s.dropPings
		s.mu.Unlock()
		if !drop {
			c.reply("PONG", "irc.example.net", p[0])
		}
	case "MARKREAD":
		if len(p) > 1 {
			c.write(ircmsg.MakeMessage(nil, "irc.example.net", "MARKREAD", p[0], p[1]))
		}
	case "CHATHISTORY":
		c.chathistory(p)
	case "BOUNCER":
		if len(p) > 0 && p[0] == "LISTNETWORKS" {
			c.write(ircmsg.MakeMessage(nil, "irc.example.net", "BATCH", "+nets", "soju.im/bouncer-networks"))
			for _, n := range s.networks {
				c.write(ircmsg.MakeMessage(map[string]string{"batch": "nets"}, "irc.example.net", "BOUNCER", "NETWORK", n.ID, "name="+n.Name+";host="+n.Host+";state=connected"))
			}
			c.write(ircmsg.MakeMessage(nil, "irc.example.net", "BATCH", "-nets"))
		}
	case "QUIT":
		c.write(ircmsg.MakeMessage(nil, "", "ERROR", "Closing link"))
		return false
	}
	return true
}

// bind takes a soju "user/network" username.
func (c *fakeClient) bind(user string) {
	if _, netName, ok := strings.Cut(user, "/"); ok {
		for _, n := range c.s.networks {
			if n.Name == netName {
				c.network = n.ID
			}
		}
	}
}

func (c *fakeClient) tryRegister() bool {
	s := c.s
	if c.reg || c.inCap || c.nick == "" || c.user == "" {
		return true
	}
	if c.pass != "" && c.authed == "" {
		s.mu.Lock()
		ok := s.accounts[c.user] == c.pass
		s.mu.Unlock()
		if !ok {
			c.reply("464", c.nick, "Password incorrect")
			c.write(ircmsg.MakeMessage(nil, "", "ERROR", "Bad password"))
			return false
		}
		c.authed = c.user
		c.bind(c.user)
	}
	c.reg = true
	c.reply("001", c.nick, "Welcome to ExampleNet")
	c.reply("005", c.nick, "NETWORK="+s.network, "CHANTYPES=#", "CASEMAPPING=rfc1459", "CHATHISTORY=100", "are supported by this server")
	c.reply("422", c.nick, "MOTD File is missing")
	return true
}

func (c *fakeClient) join(ch string) {
	c.write(ircmsg.MakeMessage(nil, c.prefix(), "JOIN", ch))
	c.reply("332", c.nick, ch, "Welcome to "+ch)
	c.reply("353", c.nick, "=", ch, c.nick+" alice @bob")
	c.reply("366", c.nick, ch, "End of /NAMES list")
}

func (c *fakeClient) chathistory(p []string) {
	s := c.s
	if len(p) < 2 {
		return
	}
	if p[0] == "TARGETS" {
		c.write(ircmsg.MakeMessage(nil, "irc.example.net", "BATCH", "+tg", "draft/chathistory-targets"))
		s.mu.Lock()
		for k, lines := range s.history {
			if strings.HasPrefix(k, "#") || len(lines) == 0 {
				continue
			}
			last := lines[len(lines)-1]
			c.write(ircmsg.MakeMessage(map[string]string{"batch": "tg"}, "irc.example.net", "CHATHISTORY", "TARGETS", k, "timestamp="+serverTime(last.ts)))
		}
		s.mu.Unlock()
		c.write(ircmsg.MakeMessage(nil, "irc.example.net", "BATCH", "-tg"))
		return
	}
	target := p[1]
	s.mu.Lock()
	all := append([]fakeLine(nil), s.history[casefold("rfc1459", target)]...)
	s.mu.Unlock()
	limit, _ := strconv.Atoi(p[len(p)-1])
	ref := time.Time{}
	if len(p) > 2 && strings.HasPrefix(p[2], "timestamp=") {
		ref = parseServerTime(strings.TrimPrefix(p[2], "timestamp="))
	}
	var sel []fakeLine
	switch p[0] {
	case "LATEST":
		sel = all
		if len(sel) > limit {
			sel = sel[len(sel)-limit:]
		}
	case "AFTER":
		for _, l := range all {
			if l.ts.After(ref) && len(sel) < limit {
				sel = append(sel, l)
			}
		}
	case "BEFORE":
		for _, l := range all {
			if l.ts.Before(ref) {
				sel = append(sel, l)
			}
		}
		if len(sel) > limit {
			sel = sel[len(sel)-limit:]
		}
	}
	c.write(ircmsg.MakeMessage(nil, "irc.example.net", "BATCH", "+hist", "chathistory", target))
	for _, l := range sel {
		c.sendLine("hist", l)
	}
	c.write(ircmsg.MakeMessage(nil, "irc.example.net", "BATCH", "-hist"))
}
