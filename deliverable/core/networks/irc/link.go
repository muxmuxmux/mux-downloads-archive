package irc

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ergochat/irc-go/ircevent"
	"github.com/ergochat/irc-go/ircfmt"
	"github.com/ergochat/irc-go/ircmsg"
	"github.com/rs/zerolog"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/bridgev2/simplevent"
	"maunium.net/go/mautrix/event"
)

// requestedCaps are the IRCv3 capabilities the connector asks for (irc.md "IRCv3"); each is used
// only when the server acknowledges it. sasl is added by ircevent when a SASL method is used.
var requestedCaps = []string{
	"server-time", "message-tags", "batch", "echo-message", "away-notify", "account-tag",
	"extended-join", "chghost", "multi-prefix", "userhost-in-names",
	"draft/chathistory", "chathistory", "draft/read-marker",
	"soju.im/bouncer-networks", "znc.in/playback",
}

type linkState int

const (
	linkStopped linkState = iota
	linkConnecting
	linkConnected
	linkDown
	linkAuthFailed
	linkBanned
)

// link is one IRC connection of a login: the login's server, or one network of a soju bouncer.
type link struct {
	c *IRCClient
	// key is the soju network's ID, "" for a login's only connection.
	key string
	// prefix is the ghost ID prefix: the network's host (irc.md "Identities").
	prefix string
	// user is the username sent at registration and to a bouncer's SASL.
	user string
	log  zerolog.Logger

	mu      sync.Mutex
	conn    *ircevent.Connection
	socket  net.Conn
	state   linkState
	lastErr string
	stopped bool
	stopCh  chan struct{}
	done    chan struct{}
	failure linkState // set by a callback when the server refused the login

	names    map[string]string // folded nick -> nick as written
	accounts map[string]string // folded nick -> services account
	away     map[string]bool
	topics   map[string]string // folded channel -> topic
	counts   map[string]int    // folded channel -> NAMES count
	chans    map[string]string // folded channel -> channel as written
	joined   map[string]bool
	pending  []*pendingSend
	pongs    map[string]chan struct{}
	waiters  map[string]chan *ircevent.Batch
	pingSeq  int
}

// pendingSend is a line the user sent, waiting for its echo.
type pendingSend struct {
	chat string // folded target
	text string
	at   time.Time
	echo chan *parsed // the first line's echo, when someone waits for it
}

func newLink(c *IRCClient, key, prefix, user string) *link {
	return &link{
		c: c, key: key, prefix: prefix, user: user,
		log:      c.log.With().Str("irc_network", prefix).Logger(),
		names:    map[string]string{},
		accounts: map[string]string{},
		away:     map[string]bool{},
		topics:   map[string]string{},
		counts:   map[string]int{},
		chans:    map[string]string{},
		joined:   map[string]bool{},
		pongs:    map[string]chan struct{}{},
		waiters:  map[string]chan *ircevent.Batch{},
	}
}

// logWriter sends ircevent's own log lines to the diagnostic log. ircevent runs without Debug, so
// it never logs the lines it sends or receives.
type logWriter struct{ log *zerolog.Logger }

func (w logWriter) Write(p []byte) (int, error) {
	w.log.Debug().Str("component", "ircevent").Msg(strings.TrimSpace(string(p)))
	return len(p), nil
}

// newConn builds a connection for the login's current settings.
func (l *link) newConn() (*ircevent.Connection, error) {
	m := l.c.metaCopy()
	conn, err := l.c.ic.baseConn(&m, l.user, &l.log, func(s net.Conn) {
		l.mu.Lock()
		l.socket = s
		l.mu.Unlock()
	})
	if err != nil {
		return nil, err
	}
	l.addCallbacks(conn)
	return conn, nil
}

// baseConn builds an ircevent connection for a login's settings, registering as user; onSocket
// gets each TCP connection it opens.
func (ic *IRCConnector) baseConn(m *UserLoginMetadata, user string, logger *zerolog.Logger, onSocket func(net.Conn)) (*ircevent.Connection, error) {
	conn := &ircevent.Connection{
		Server:        net.JoinHostPort(m.Host, strconv.Itoa(m.Port)),
		Nick:          m.Nick,
		User:          user,
		RealName:      m.Nick,
		UseTLS:        m.TLS,
		RequestCaps:   slices.Clone(requestedCaps),
		QuitMessage:   "Leaving",
		Version:       "mux",
		Timeout:       ic.Timeout,
		KeepAlive:     max(4*time.Minute, ic.Timeout),
		ReconnectFreq: ic.ReconnectEvery,
		Log:           log.New(logWriter{logger}, "", 0),
	}
	if conn.User == "" {
		conn.User = m.Nick
	}
	tlsConf := &tls.Config{RootCAs: ic.RootCAs, MinVersion: tls.VersionTLS12}
	if m.CertPEM != "" && (m.Auth == AuthSASLExternal || m.Auth == AuthCertFP) {
		cert, err := tls.X509KeyPair([]byte(m.CertPEM), []byte(m.CertPEM))
		if err != nil {
			return nil, fmt.Errorf("the client certificate can't be read: %w", err)
		}
		tlsConf.Certificates = []tls.Certificate{cert}
	}
	conn.TLSConfig = tlsConf
	account := m.Account
	if account == "" {
		account = m.Nick
	}
	switch {
	case m.Bouncer && m.BouncerAuth == "pass":
		conn.Password = m.Password
	case m.Bouncer:
		conn.UseSASL, conn.SASLMech, conn.SASLLogin, conn.SASLPassword = true, "PLAIN", user, m.Password
	case m.Auth == AuthSASLPlain:
		conn.UseSASL, conn.SASLMech, conn.SASLLogin, conn.SASLPassword = true, "PLAIN", account, m.Password
	case m.Auth == AuthSASLExternal:
		conn.UseSASL, conn.SASLMech = true, "EXTERNAL"
	case m.Auth == AuthServerPass:
		conn.Password = m.Password
	}
	dial := ic.DialContext
	if dial == nil {
		dial = (&net.Dialer{KeepAlive: 30 * time.Second}).DialContext
	}
	conn.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		s, err := dial(ctx, network, addr)
		if err == nil && onSocket != nil {
			onSocket(s)
		}
		return s, err
	}
	return conn, nil
}

func (l *link) addCallbacks(conn *ircevent.Connection) {
	conn.AddConnectCallback(func(ircmsg.Message) { l.onConnected(conn) })
	conn.AddDisconnectCallback(func(ircmsg.Message) { l.onDisconnected() })
	for _, cmd := range []string{"PRIVMSG", "NOTICE", "TAGMSG"} {
		conn.AddCallback(cmd, func(msg ircmsg.Message) { l.handleMessage(conn, msg) })
	}
	conn.AddCallback("JOIN", func(msg ircmsg.Message) { l.onJoin(conn, msg) })
	conn.AddCallback("PART", func(msg ircmsg.Message) {
		if len(msg.Params) > 0 && l.isMe(conn, msg.Nick()) {
			l.left(conn, msg.Params[0])
		}
	})
	conn.AddCallback("KICK", func(msg ircmsg.Message) {
		if len(msg.Params) > 1 && l.isMe(conn, msg.Params[1]) {
			l.left(conn, msg.Params[0])
		}
	})
	conn.AddCallback("NICK", func(msg ircmsg.Message) {
		if len(msg.Params) > 0 {
			l.remember(conn, msg.Params[0], "")
		}
	})
	conn.AddCallback("AWAY", func(msg ircmsg.Message) {
		l.mu.Lock()
		l.away[casefold(l.casemap(conn), msg.Nick())] = len(msg.Params) > 0
		l.mu.Unlock()
	})
	conn.AddCallback(ircevent.RPL_TOPIC, func(msg ircmsg.Message) {
		if len(msg.Params) > 2 {
			l.setTopic(conn, msg.Params[1], msg.Params[2], false)
		}
	})
	conn.AddCallback("TOPIC", func(msg ircmsg.Message) {
		if len(msg.Params) > 1 {
			l.setTopic(conn, msg.Params[0], msg.Params[1], true)
		}
	})
	conn.AddCallback(ircevent.RPL_NAMREPLY, func(msg ircmsg.Message) {
		if len(msg.Params) > 3 {
			f := casefold(l.casemap(conn), msg.Params[2])
			l.mu.Lock()
			l.counts[f] += len(strings.Fields(msg.Params[3]))
			l.mu.Unlock()
		}
	})
	conn.AddCallback(ircevent.RPL_ENDOFNAMES, func(msg ircmsg.Message) {
		if len(msg.Params) > 1 {
			l.onNamesDone(conn, msg.Params[1])
		}
	})
	conn.AddCallback("MARKREAD", func(msg ircmsg.Message) { l.onMarkRead(conn, msg) })
	conn.AddCallback("PONG", func(msg ircmsg.Message) {
		if len(msg.Params) == 0 {
			return
		}
		token := msg.Params[len(msg.Params)-1]
		l.mu.Lock()
		ch := l.pongs[token]
		delete(l.pongs, token)
		l.mu.Unlock()
		if ch != nil {
			close(ch)
		}
	})
	conn.AddCallback("FAIL", func(msg ircmsg.Message) {
		if len(msg.Params) > 0 && msg.Params[0] == "CHATHISTORY" {
			l.failWaiters()
		}
	})
	// The server refused the login (irc.md "Accounts and login"): stop instead of retrying.
	refuse := func(state linkState) func(ircmsg.Message) {
		return func(msg ircmsg.Message) {
			l.mu.Lock()
			if l.failure == 0 {
				l.failure = state
				l.lastErr = strings.TrimSpace(msg.Command + " " + strings.Join(msg.Params[min(1, len(msg.Params)):], " "))
			}
			l.mu.Unlock()
			go conn.Quit()
		}
	}
	for _, code := range []string{ircevent.ERR_SASLFAIL, ircevent.ERR_SASLTOOLONG, ircevent.ERR_NICKLOCKED, ircevent.ERR_PASSWDMISMATCH} {
		conn.AddCallback(code, refuse(linkAuthFailed))
	}
	conn.AddCallback(ircevent.ERR_YOUREBANNEDCREEP, refuse(linkBanned))
	conn.AddBatchCallback(l.onBatch)
}

// start opens the connection in the background and keeps it open until stop.
func (l *link) start() {
	l.mu.Lock()
	if l.done != nil && !l.stopped {
		l.mu.Unlock()
		return
	}
	l.stopped, l.failure, l.lastErr = false, 0, ""
	l.stopCh, l.done = make(chan struct{}), make(chan struct{})
	stopCh, done := l.stopCh, l.done
	l.mu.Unlock()
	go l.run(stopCh, done)
}

func (l *link) run(stopCh, done chan struct{}) {
	defer close(done)
	for {
		select {
		case <-stopCh:
			return
		default:
		}
		conn, err := l.newConn()
		if err != nil {
			l.setState(linkAuthFailed, err.Error())
			return
		}
		l.mu.Lock()
		l.conn = conn
		l.mu.Unlock()
		l.setState(linkConnecting, "")
		err = conn.Connect()
		if err == nil {
			// Loop reconnects by itself after a drop and returns only once the connection quits:
			// on stop, or when the server refused the login.
			conn.Loop()
		}
		l.mu.Lock()
		failure, stopped := l.failure, l.stopped
		if failure == 0 && errors.Is(err, ircevent.SASLFailed) {
			failure, l.lastErr = linkAuthFailed, "The server doesn't offer SASL"
		}
		l.mu.Unlock()
		if stopped {
			l.closeSocket()
			return
		}
		if failure != 0 {
			l.closeSocket()
			l.setState(failure, "")
			return
		}
		msg := "disconnected"
		if err != nil {
			msg = err.Error()
		}
		l.log.Warn().Str("error", msg).Dur("retry_in", l.c.ic.ReconnectEvery).Msg("IRC connection failed")
		l.closeSocket()
		l.setState(linkDown, msg)
		select {
		case <-stopCh:
			return
		case <-time.After(l.c.ic.ReconnectEvery):
		}
	}
}

// stop sends QUIT and closes the connection; it returns once the link has stopped.
func (l *link) stop() {
	l.mu.Lock()
	if l.done == nil || l.stopped {
		done := l.done
		l.mu.Unlock()
		if done != nil {
			<-done
		}
		return
	}
	l.stopped = true
	close(l.stopCh)
	conn, done := l.conn, l.done
	l.mu.Unlock()
	if conn != nil {
		conn.Quit()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			// The server ignored QUIT: drop the socket.
			conn.Reconnect()
			l.closeSocket()
		}
	}
	select {
	case <-done:
	case <-time.After(10 * time.Second):
	}
	l.setState(linkStopped, "")
}

func (l *link) closeSocket() {
	l.mu.Lock()
	s := l.socket
	l.socket = nil
	l.mu.Unlock()
	if s != nil {
		_ = s.Close()
	}
}

func (l *link) setState(st linkState, errText string) {
	l.mu.Lock()
	l.state = st
	if errText != "" {
		l.lastErr = errText
	}
	l.mu.Unlock()
	l.c.reportState()
}

func (l *link) snapshot() (linkState, string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.state, l.lastErr
}

func (l *link) current() *ircevent.Connection {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.conn
}

// connected returns the connection when it is registered.
func (l *link) connected() *ircevent.Connection {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.state != linkConnected || l.conn == nil || !l.conn.Connected() {
		return nil
	}
	return l.conn
}

func (l *link) casemap(conn *ircevent.Connection) string {
	if conn == nil {
		return "rfc1459"
	}
	if m := conn.ISupport()["CASEMAPPING"]; m != "" {
		return m
	}
	return "rfc1459"
}

func (l *link) fold(conn *ircevent.Connection, s string) string { return casefold(l.casemap(conn), s) }

func (l *link) isMe(conn *ircevent.Connection, nick string) bool {
	return nick != "" && l.fold(conn, nick) == l.fold(conn, conn.CurrentNick())
}

func (l *link) isChannel(conn *ircevent.Connection, name string) bool {
	types := "#&"
	if conn != nil {
		if t, ok := conn.ISupport()["CHANTYPES"]; ok {
			types = t
		}
	}
	return name != "" && strings.ContainsRune(types, rune(name[0]))
}

// hasCap reports whether the server acknowledged a capability.
func (l *link) hasCap(conn *ircevent.Connection, names ...string) bool {
	if conn == nil {
		return false
	}
	acked := conn.AcknowledgedCaps()
	for _, n := range names {
		if _, ok := acked[n]; ok {
			return true
		}
	}
	return false
}

func (l *link) hasHistory(conn *ircevent.Connection) bool {
	return l.hasCap(conn, "draft/chathistory", "chathistory") && l.hasCap(conn, "batch")
}

// clientTags reports whether the server lets the user send a client tag (+draft/react, +typing).
func (l *link) clientTags(conn *ircevent.Connection, tag string) bool {
	if !l.hasCap(conn, "message-tags") {
		return false
	}
	deny := strings.Split(conn.ISupport()["CLIENTTAGDENY"], ",")
	name := strings.TrimPrefix(tag, "+")
	if slices.Contains(deny, name) {
		return false
	}
	// "*" denies every tag except those excepted with "-<tag>".
	return !slices.Contains(deny, "*") || slices.Contains(deny, "-"+name)
}

func (l *link) touch() {
	l.c.touch(time.Now())
}

// remember keeps how a nick is written and its services account, for the ghost's profile.
func (l *link) remember(conn *ircevent.Connection, nick, account string) {
	if nick == "" {
		return
	}
	f := l.fold(conn, nick)
	l.mu.Lock()
	l.names[f] = nick
	if account != "" && account != "*" {
		l.accounts[f] = account
	}
	l.mu.Unlock()
}

func (l *link) displayName(folded string) (nick, account string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	nick = l.names[folded]
	if nick == "" {
		nick = folded
	}
	return nick, l.accounts[folded]
}

func (l *link) portalKey(folded string) networkid.PortalKey {
	return networkid.PortalKey{ID: portalID(l.key, folded), Receiver: l.c.login.ID}
}

func (l *link) sender(conn *ircevent.Connection, nick string) bridgev2.EventSender {
	f := l.fold(conn, nick)
	s := bridgev2.EventSender{Sender: ghostID(l.prefix, f)}
	if l.isMe(conn, nick) {
		s.IsFromMe = true
		s.SenderLogin = l.c.login.ID
	}
	return s
}

// onConnected runs once registration and the MOTD are done: it joins the user's channels, signs in
// to NickServ for that method, and catches up (irc.md "History", "Bouncers").
func (l *link) onConnected(conn *ircevent.Connection) {
	l.mu.Lock()
	l.joined = map[string]bool{}
	l.counts = map[string]int{}
	l.mu.Unlock()
	l.touch()
	l.setState(linkConnected, "")
	m := l.c.metaCopy()
	name := conn.ISupport()["NETWORK"]
	if l.key != "" || name == "" {
		name = m.NetworkName
	}
	tags, marker, history := l.clientTags(conn, "+draft/react"), l.hasCap(conn, "draft/read-marker"), l.hasHistory(conn)
	if name != m.NetworkName || tags != m.Tags || marker != m.ReadMarker || history != m.History {
		l.c.updateMeta(func(m *UserLoginMetadata) {
			m.NetworkName, m.Tags, m.ReadMarker, m.History = name, tags, marker, history
		})
	}
	go func() {
		if m.Auth == AuthNickServ && m.Password != "" && !m.Bouncer {
			account := m.Account
			if account == "" {
				account = m.Nick
			}
			_ = conn.Privmsg("NickServ", "IDENTIFY "+account+" "+m.Password)
		}
		if !m.Bouncer && len(m.Channels) > 0 {
			for _, batch := range joinBatches(m.Channels) {
				_ = conn.Join(batch)
			}
		}
		since := time.UnixMilli(m.LastSeen)
		if m.LastSeen == 0 {
			since = time.Now().Add(-7 * 24 * time.Hour)
		}
		if l.hasCap(conn, "znc.in/playback") && m.LastSeen > 0 {
			_ = conn.Privmsg("*playback", "PLAY * "+strconv.FormatInt(since.Unix(), 10))
		}
		if l.hasHistory(conn) {
			l.catchUpTargets(conn, since)
		}
	}()
}

// joinBatches packs channels into JOIN commands that fit an IRC line.
func joinBatches(channels []string) []string {
	var out []string
	cur := ""
	for _, ch := range channels {
		if cur != "" && len(cur)+1+len(ch) > 400 {
			out = append(out, cur)
			cur = ""
		}
		if cur != "" {
			cur += ","
		}
		cur += ch
	}
	if cur != "" {
		out = append(out, cur)
	}
	return out
}

func (l *link) onDisconnected() {
	l.mu.Lock()
	stopped := l.stopped
	for token, ch := range l.pongs {
		delete(l.pongs, token)
		close(ch)
	}
	l.mu.Unlock()
	l.failWaiters()
	l.c.saveLastSeen()
	if !stopped {
		l.setState(linkDown, "disconnected")
	}
}

func (l *link) onJoin(conn *ircevent.Connection, msg ircmsg.Message) {
	if len(msg.Params) == 0 {
		return
	}
	ch := msg.Params[0]
	account := ""
	if len(msg.Params) > 1 {
		account = msg.Params[1] // extended-join
	}
	if _, tag := msg.GetTag("account"); tag != "" {
		account = tag
	}
	l.remember(conn, msg.Nick(), account)
	if !l.isMe(conn, msg.Nick()) {
		return
	}
	f := l.fold(conn, ch)
	l.mu.Lock()
	l.joined[f] = true
	l.chans[f] = ch
	l.counts[f] = 0
	l.mu.Unlock()
	if l.key == "" && !l.c.metaCopy().Bouncer {
		l.c.updateMeta(func(m *UserLoginMetadata) {
			for _, c := range m.Channels {
				if casefold("rfc1459", c) == casefold("rfc1459", ch) {
					return
				}
			}
			m.Channels = append(m.Channels, ch)
		})
	}
}

func (l *link) left(conn *ircevent.Connection, ch string) {
	f := l.fold(conn, ch)
	l.mu.Lock()
	delete(l.joined, f)
	l.mu.Unlock()
	if l.key == "" && !l.c.metaCopy().Bouncer {
		l.c.updateMeta(func(m *UserLoginMetadata) {
			m.Channels = slices.DeleteFunc(m.Channels, func(c string) bool { return casefold("rfc1459", c) == casefold("rfc1459", ch) })
		})
	}
}

func (l *link) setTopic(conn *ircevent.Connection, ch, topic string, changed bool) {
	f := l.fold(conn, ch)
	topic = ircfmt.Strip(topic)
	l.mu.Lock()
	l.topics[f] = topic
	l.mu.Unlock()
	if changed {
		l.c.queue(&simplevent.ChatInfoChange{
			EventMeta:      simplevent.EventMeta{Type: bridgev2.RemoteEventChatInfoChange, PortalKey: l.portalKey(f), Timestamp: time.Now()},
			ChatInfoChange: &bridgev2.ChatInfoChange{ChatInfo: &bridgev2.ChatInfo{Topic: &topic}},
		})
	}
}

// onNamesDone is the end of a channel's member list after joining it: the channel's conversation is
// created or caught up.
func (l *link) onNamesDone(conn *ircevent.Connection, ch string) {
	f := l.fold(conn, ch)
	l.mu.Lock()
	joined := l.joined[f]
	l.mu.Unlock()
	if !joined {
		return
	}
	resync := &simplevent.ChatResync{
		EventMeta:       simplevent.EventMeta{Type: bridgev2.RemoteEventChatResync, PortalKey: l.portalKey(f), CreatePortal: true},
		GetChatInfoFunc: l.c.GetChatInfo,
	}
	if l.hasHistory(conn) {
		// Catch up from the last stored message (irc.md "History").
		resync.LatestMessageTS = time.Now()
	}
	l.c.queue(resync)
}

func (l *link) onMarkRead(conn *ircevent.Connection, msg ircmsg.Message) {
	if len(msg.Params) < 2 {
		return
	}
	ts := parseServerTime(strings.TrimPrefix(msg.Params[1], "timestamp="))
	if ts.IsZero() {
		return
	}
	l.c.queue(&simplevent.Receipt{
		EventMeta: simplevent.EventMeta{
			Type: bridgev2.RemoteEventReadReceipt, PortalKey: l.portalKey(l.fold(conn, msg.Params[0])),
			Sender:    bridgev2.EventSender{IsFromMe: true, SenderLogin: l.c.login.ID, Sender: ghostID(l.prefix, l.fold(conn, conn.CurrentNick()))},
			Timestamp: ts,
		},
		ReadUpTo: ts,
	})
}

// parsed is one PRIVMSG, NOTICE or TAGMSG, from the live connection or a history batch.
type parsed struct {
	id        networkid.MessageID
	ts        time.Time
	nick      string
	fromMe    bool
	chat      string // channel, or the other nick of a query, as written
	folded    string // chat folded
	isChannel bool
	kind      event.MessageType
	body      string
	raw       string // the text as sent, for matching echoes
	replyTo   string
	react     string
	unreact   string
	typing    string
}

// parse reads a message; nil when it is not one for a conversation (server notices, CTCP requests).
func (l *link) parse(conn *ircevent.Connection, msg ircmsg.Message) *parsed {
	if len(msg.Params) == 0 {
		return nil
	}
	nuh, err := msg.NUH()
	if err != nil || nuh.Name == "" || (nuh.User == "" && nuh.Host == "" && strings.Contains(nuh.Name, ".")) {
		// The server itself (irc.md "Conversations"): logged, not shown.
		if msg.Command == "NOTICE" && len(msg.Params) > 1 {
			l.log.Debug().Str("source", msg.Source).Msg("Server notice")
		}
		return nil
	}
	target := msg.Params[0]
	if target == "*" {
		return nil
	}
	if sm := conn.ISupport()["STATUSMSG"]; sm != "" {
		target = strings.TrimLeft(target, sm)
	}
	p := &parsed{nick: nuh.Name, fromMe: l.isMe(conn, nuh.Name)}
	switch {
	case l.isChannel(conn, target):
		p.chat, p.isChannel = target, true
	case p.fromMe:
		p.chat = target
	default:
		p.chat = nuh.Name
	}
	p.folded = l.fold(conn, p.chat)
	_, tv := msg.GetTag("time")
	if p.ts = parseServerTime(tv); p.ts.IsZero() {
		p.ts = time.Now()
	}
	_, account := msg.GetTag("account")
	l.remember(conn, nuh.Name, account)
	_, msgid := msg.GetTag("msgid")
	_, p.replyTo = msg.GetTag("+draft/reply")
	text := ""
	switch msg.Command {
	case "TAGMSG":
		_, p.react = msg.GetTag("+draft/react")
		_, p.unreact = msg.GetTag("+draft/unreact")
		_, p.typing = msg.GetTag("+typing")
		if p.react == "" && p.unreact == "" && p.typing == "" {
			return nil
		}
	case "PRIVMSG", "NOTICE":
		if len(msg.Params) < 2 {
			return nil
		}
		text = msg.Params[1]
		p.raw = text
		p.kind = event.MsgText
		if msg.Command == "NOTICE" {
			p.kind = event.MsgNotice
		}
		if strings.HasPrefix(text, "\x01") {
			inner := strings.TrimSuffix(strings.TrimPrefix(text, "\x01"), "\x01")
			verb, rest, _ := strings.Cut(inner, " ")
			if !strings.EqualFold(verb, "ACTION") {
				// CTCP requests are never answered (irc.md "Safety").
				return nil
			}
			p.kind, text = event.MsgEmote, rest
		}
		p.body = strings.TrimSpace(ircfmt.Strip(text))
		if p.body == "" || (p.fromMe && isProtocolSend(p.folded, text)) {
			return nil
		}
	default:
		return nil
	}
	p.id = messageID(msgid, p.ts, l.fold(conn, nuh.Name), p.folded, msg.Command+":"+text)
	return p
}

// isProtocolSend reports whether an echoed line is one most sent for the protocol, not the user:
// the NickServ IDENTIFY (which carries the password) and commands to ZNC's *modules. They are
// never stored.
func isProtocolSend(foldedTarget, text string) bool {
	if strings.HasPrefix(foldedTarget, "*") {
		return true
	}
	return foldedTarget == "nickserv" && strings.HasPrefix(strings.ToUpper(strings.TrimSpace(text)), "IDENTIFY")
}

// handleMessage turns a live message into a remote event.
func (l *link) handleMessage(conn *ircevent.Connection, msg ircmsg.Message) {
	p := l.parse(conn, msg)
	if p == nil {
		return
	}
	l.touch()
	meta := simplevent.EventMeta{PortalKey: l.portalKey(p.folded), Sender: l.sender(conn, p.nick), Timestamp: p.ts}
	switch {
	case p.typing != "":
		if p.fromMe {
			return
		}
		meta.Type = bridgev2.RemoteEventTyping
		timeout := time.Duration(0)
		if p.typing == "active" {
			timeout = 6 * time.Second
		} else if p.typing == "paused" {
			timeout = 30 * time.Second
		}
		l.c.queue(&simplevent.Typing{EventMeta: meta, Timeout: timeout})
	case p.react != "" && p.replyTo != "":
		meta.Type = bridgev2.RemoteEventReaction
		l.c.queue(&simplevent.Reaction{EventMeta: meta, TargetMessage: networkid.MessageID(p.replyTo), EmojiID: networkid.EmojiID(p.react), Emoji: p.react})
	case p.unreact != "" && p.replyTo != "":
		meta.Type = bridgev2.RemoteEventReactionRemove
		l.c.queue(&simplevent.Reaction{EventMeta: meta, TargetMessage: networkid.MessageID(p.replyTo), EmojiID: networkid.EmojiID(p.unreact)})
	case p.body != "":
		if p.fromMe && l.takePending(p) {
			return
		}
		meta.Type = bridgev2.RemoteEventMessage
		meta.CreatePortal = true
		l.c.queue(&simplevent.Message[*parsed]{EventMeta: meta, ID: p.id, Data: p, ConvertMessageFunc: convertParsed})
	}
}

// takePending matches an echo of a line the user sent from most; true when it was one.
func (l *link) takePending(p *parsed) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	l.pending = slices.DeleteFunc(l.pending, func(ps *pendingSend) bool { return now.Sub(ps.at) > 2*time.Minute })
	for i, ps := range l.pending {
		if ps.chat == p.folded && ps.text == p.raw {
			l.pending = slices.Delete(l.pending, i, i+1)
			if ps.echo != nil {
				ps.echo <- p
			}
			return true
		}
	}
	return false
}

func convertParsed(ctx context.Context, portal *bridgev2.Portal, intent bridgev2.MatrixAPI, p *parsed) (*bridgev2.ConvertedMessage, error) {
	return convert(p), nil
}

func convert(p *parsed) *bridgev2.ConvertedMessage {
	cm := &bridgev2.ConvertedMessage{Parts: []*bridgev2.ConvertedMessagePart{{
		Type: event.EventMessage, Content: &event.MessageEventContent{MsgType: p.kind, Body: p.body},
	}}}
	if p.replyTo != "" {
		cm.ReplyTo = &networkid.MessageOptionalPartID{MessageID: networkid.MessageID(p.replyTo)}
	}
	return cm
}

// onBatch takes the history and bouncer batches someone waits for; other batches are handled line
// by line.
func (l *link) onBatch(b *ircevent.Batch) bool {
	if b == nil || b.Command != "BATCH" || len(b.Params) < 2 {
		return false
	}
	key := ""
	switch b.Params[1] {
	case "chathistory", "draft/chathistory":
		if len(b.Params) < 3 {
			return false
		}
		key = "h:" + l.fold(l.current(), b.Params[2])
	case "draft/chathistory-targets", "chathistory-targets":
		key = "targets"
	case "soju.im/bouncer-networks":
		key = "networks"
	default:
		return false
	}
	l.mu.Lock()
	ch := l.waiters[key]
	delete(l.waiters, key)
	l.mu.Unlock()
	if ch == nil {
		return false
	}
	ch <- b
	return true
}

func (l *link) failWaiters() {
	l.mu.Lock()
	ws := l.waiters
	l.waiters = map[string]chan *ircevent.Batch{}
	l.mu.Unlock()
	for _, ch := range ws {
		ch <- nil
	}
}

// request sends a command and waits for the batch it answers with.
func (l *link) request(ctx context.Context, conn *ircevent.Connection, key string, command string, params ...string) (*ircevent.Batch, error) {
	ch := make(chan *ircevent.Batch, 1)
	l.mu.Lock()
	l.waiters[key] = ch
	l.mu.Unlock()
	defer func() {
		l.mu.Lock()
		if l.waiters[key] == ch {
			delete(l.waiters, key)
		}
		l.mu.Unlock()
	}()
	if err := conn.Send(command, params...); err != nil {
		return nil, err
	}
	select {
	case b := <-ch:
		if b == nil {
			return nil, fmt.Errorf("the server refused %s", command)
		}
		return b, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(l.c.ic.Timeout):
		return nil, fmt.Errorf("the server didn't answer %s", command)
	}
}

// flatten lists a batch's lines, nested batches included.
func flatten(b *ircevent.Batch, out []ircmsg.Message) []ircmsg.Message {
	if b == nil {
		return out
	}
	if b.Command != "BATCH" {
		out = append(out, b.Message)
	}
	for _, item := range b.Items {
		out = flatten(item, out)
	}
	return out
}

// catchUpTargets asks which conversations had messages since the login was last connected, and
// opens or catches up their queries (irc.md "History").
func (l *link) catchUpTargets(conn *ircevent.Connection, since time.Time) {
	ctx, cancel := context.WithTimeout(context.Background(), l.c.ic.Timeout)
	defer cancel()
	b, err := l.request(ctx, conn, "targets", "CHATHISTORY", "TARGETS", "timestamp="+serverTime(since), "timestamp="+serverTime(time.Now().Add(time.Minute)), "50")
	if err != nil {
		l.log.Debug().Err(err).Msg("No chathistory targets")
		return
	}
	for _, msg := range flatten(b, nil) {
		if msg.Command != "CHATHISTORY" || len(msg.Params) < 3 || msg.Params[0] != "TARGETS" {
			continue
		}
		target := msg.Params[1]
		if l.isChannel(conn, target) || l.isMe(conn, target) {
			// Channels are caught up when joined.
			continue
		}
		l.remember(conn, target, "")
		ts := parseServerTime(strings.TrimPrefix(msg.Params[2], "timestamp="))
		l.c.queue(&simplevent.ChatResync{
			EventMeta:       simplevent.EventMeta{Type: bridgev2.RemoteEventChatResync, PortalKey: l.portalKey(l.fold(conn, target)), CreatePortal: true},
			GetChatInfoFunc: l.c.GetChatInfo,
			LatestMessageTS: ts,
		})
	}
}

// ping sends one keepalive PING and reports whether its PONG came back in time.
func (l *link) ping(ctx context.Context) (checked, answered bool) {
	conn := l.connected()
	if conn == nil {
		return false, false
	}
	l.mu.Lock()
	l.pingSeq++
	token := "most-" + strconv.Itoa(l.pingSeq) + "-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	ch := make(chan struct{})
	l.pongs[token] = ch
	l.mu.Unlock()
	if conn.Send("PING", token) != nil {
		return true, false
	}
	wait, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	select {
	case <-ch:
		return true, conn.Connected()
	case <-wait.Done():
		l.mu.Lock()
		delete(l.pongs, token)
		l.mu.Unlock()
		return true, false
	}
}
