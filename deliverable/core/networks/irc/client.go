package irc

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/bridgev2/status"
	"maunium.net/go/mautrix/event"
)

// StatePaused is the account state while a While most is open connection is closed (irc.md
// "Battery and connection").
const StatePaused status.BridgeStateEvent = "PAUSED"

// IRCClient is one IRC login: one connection, or one per network of a soju bouncer.
type IRCClient struct {
	ic    *IRCConnector
	login *bridgev2.UserLogin
	log   zerolog.Logger

	metaMu sync.Mutex

	runMu  sync.Mutex
	active bool // Connect was called and Disconnect was not
	paused atomic.Bool
	timer  *time.Timer

	links []*link // fixed after newClient

	stateMu   sync.Mutex
	lastState string

	lastSeen atomic.Int64

	qMu      sync.Mutex
	q        []bridgev2.RemoteEvent
	qRunning bool
}

var (
	_ bridgev2.NetworkAPI                    = (*IRCClient)(nil)
	_ bridgev2.ReactionHandlingNetworkAPI    = (*IRCClient)(nil)
	_ bridgev2.ReadReceiptHandlingNetworkAPI = (*IRCClient)(nil)
	_ bridgev2.TypingHandlingNetworkAPI      = (*IRCClient)(nil)
	_ bridgev2.BackfillingNetworkAPI         = (*IRCClient)(nil)
	_ bridgev2.IdentifierResolvingNetworkAPI = (*IRCClient)(nil)
	_ bridgev2.GhostDMCreatingNetworkAPI     = (*IRCClient)(nil)
)

func newClient(ic *IRCConnector, login *bridgev2.UserLogin) *IRCClient {
	c := &IRCClient{ic: ic, login: login, log: login.Log.With().Str("component", "irc").Logger()}
	m := c.metaCopy()
	c.lastSeen.Store(m.LastSeen)
	host := strings.ToLower(m.Host)
	user := m.Account
	if !m.Bouncer {
		user = m.Nick
	}
	if m.Bouncer && len(m.Networks) > 0 {
		for _, n := range m.Networks {
			prefix := strings.ToLower(n.Host)
			if prefix == "" {
				prefix = host + "/" + strings.ToLower(n.Name)
			}
			c.links = append(c.links, newLink(c, n.ID, prefix, user+"/"+n.Name))
		}
	} else {
		prefix := host
		if m.Bouncer {
			// A ZNC user/network login: the network part keeps its nicks apart from other networks.
			if _, netName, ok := strings.Cut(user, "/"); ok && netName != "" {
				prefix = host + "/" + strings.ToLower(netName)
			}
		}
		c.links = append(c.links, newLink(c, "", prefix, user))
	}
	return c
}

func (c *IRCClient) meta() *UserLoginMetadata {
	m, _ := c.login.Metadata.(*UserLoginMetadata)
	if m == nil {
		m = &UserLoginMetadata{}
		c.login.Metadata = m
	}
	return m
}

// metaCopy is a copy of the login's settings, safe to read without the lock.
func (c *IRCClient) metaCopy() UserLoginMetadata {
	c.metaMu.Lock()
	defer c.metaMu.Unlock()
	m := *c.meta()
	m.Channels = slices.Clone(m.Channels)
	m.Networks = slices.Clone(m.Networks)
	return m
}

// updateMeta changes the login's settings and saves them.
func (c *IRCClient) updateMeta(fn func(m *UserLoginMetadata)) {
	c.metaMu.Lock()
	fn(c.meta())
	c.metaMu.Unlock()
	if err := c.login.Save(context.Background()); err != nil {
		c.log.Warn().Err(err).Msg("Failed to save the IRC login")
	}
}

func (c *IRCClient) touch(t time.Time) {
	ms := t.UnixMilli()
	for {
		old := c.lastSeen.Load()
		if ms <= old || c.lastSeen.CompareAndSwap(old, ms) {
			return
		}
	}
}

// saveLastSeen keeps when the login last heard from the server, for the next catch-up.
func (c *IRCClient) saveLastSeen() {
	seen := c.lastSeen.Load()
	if seen > c.metaCopy().LastSeen {
		c.updateMeta(func(m *UserLoginMetadata) { m.LastSeen = max(m.LastSeen, seen) })
	}
}

// queue hands a remote event to bridgev2 in order, from a goroutine of its own: bridgev2 may
// handle it synchronously and backfill on the way, which waits for the connection's reader, so the
// reader must never be the one handing it over.
func (c *IRCClient) queue(evt bridgev2.RemoteEvent) {
	c.qMu.Lock()
	c.q = append(c.q, evt)
	start := !c.qRunning
	c.qRunning = true
	c.qMu.Unlock()
	if start {
		go c.drain()
	}
}

func (c *IRCClient) drain() {
	for {
		c.qMu.Lock()
		if len(c.q) == 0 {
			c.qRunning = false
			c.qMu.Unlock()
			return
		}
		evt := c.q[0]
		c.q[0] = nil
		c.q = c.q[1:]
		c.qMu.Unlock()
		if res := c.ic.br.QueueRemoteEvent(c.login, evt); res.Error != nil {
			c.log.Warn().Err(res.Error).Msg("Failed to queue an IRC event")
		}
	}
}

// wanted reports whether the connections should be open now (irc.md "Battery and connection").
func (c *IRCClient) wanted() bool {
	return c.metaCopy().Stay == StayAlways || c.ic.Visible()
}

func (c *IRCClient) Connect(ctx context.Context) {
	c.ic.mu.Lock()
	if c.ic.clients == nil {
		c.ic.clients = map[networkid.UserLoginID]*IRCClient{}
	}
	if old := c.ic.clients[c.login.ID]; old == nil {
		c.ic.clients[c.login.ID] = c
	}
	c.ic.mu.Unlock()
	if c.metaCopy().Host == "" {
		c.login.BridgeState.Send(status.BridgeState{StateEvent: status.StateBadCredentials, Error: "irc-no-server", Message: "Log in to IRC again"})
		return
	}
	c.runMu.Lock()
	defer c.runMu.Unlock()
	c.active = true
	if c.wanted() {
		c.startLocked()
	} else {
		c.paused.Store(true)
		c.reportState()
	}
}

func (c *IRCClient) startLocked() {
	if c.timer != nil {
		c.timer.Stop()
		c.timer = nil
	}
	c.paused.Store(false)
	for _, l := range c.links {
		l.start()
	}
}

func (c *IRCClient) stopLinks() {
	var wg sync.WaitGroup
	for _, l := range c.links {
		wg.Add(1)
		go func() {
			defer wg.Done()
			l.stop()
		}()
	}
	wg.Wait()
	c.saveLastSeen()
}

func (c *IRCClient) Disconnect() {
	c.runMu.Lock()
	c.active = false
	if c.timer != nil {
		c.timer.Stop()
		c.timer = nil
	}
	c.runMu.Unlock()
	c.stopLinks()
	c.ic.forget(c)
}

// visibilityChanged opens the connections when most comes on screen, and closes them a while after
// it leaves, for While most is open.
func (c *IRCClient) visibilityChanged() {
	c.runMu.Lock()
	defer c.runMu.Unlock()
	if !c.active || c.metaCopy().Stay == StayAlways {
		return
	}
	if c.ic.Visible() {
		c.startLocked()
		return
	}
	if c.timer == nil && !c.paused.Load() {
		c.timer = time.AfterFunc(c.ic.PauseAfter, c.pauseNow)
	}
}

func (c *IRCClient) pauseNow() {
	c.runMu.Lock()
	c.timer = nil
	if !c.active || c.wanted() || c.paused.Load() {
		c.runMu.Unlock()
		return
	}
	c.paused.Store(true)
	c.runMu.Unlock()
	c.log.Info().Msg("Closing IRC while mux is not open")
	c.stopLinks()
	c.reportState()
}

// reportState sends the login's state from its connections' states.
func (c *IRCClient) reportState() {
	var st status.BridgeState
	var connected, connecting, down, stopped int
	errText := ""
	for _, l := range c.links {
		s, e := l.snapshot()
		switch s {
		case linkAuthFailed:
			st = status.BridgeState{StateEvent: status.StateBadCredentials, Error: "irc-auth-failed",
				Message: "The server refused the password or certificate. Log in to IRC again" + suffix(e)}
		case linkBanned:
			st = status.BridgeState{StateEvent: status.StateBadCredentials, Error: "irc-banned",
				Message: "The network banned this connection" + suffix(e)}
		case linkConnected:
			connected++
		case linkConnecting:
			connecting++
		case linkDown:
			down++
			errText = e
		default:
			stopped++
		}
		if st.StateEvent != "" {
			break
		}
	}
	if st.StateEvent == "" {
		switch {
		case c.paused.Load() && connected == 0 && connecting == 0:
			st = status.BridgeState{StateEvent: StatePaused, Error: "irc-paused", Message: "Paused while mux is closed"}
		case stopped == len(c.links):
			return
		case connected == len(c.links):
			st = status.BridgeState{StateEvent: status.StateConnected}
		case down > 0:
			st = status.BridgeState{StateEvent: status.StateTransientDisconnect, Error: "irc-disconnected", Message: errText}
		default:
			st = status.BridgeState{StateEvent: status.StateConnecting}
		}
	}
	key := string(st.StateEvent) + "\x00" + st.Message
	c.stateMu.Lock()
	same := key == c.lastState
	c.lastState = key
	c.stateMu.Unlock()
	if !same {
		c.login.BridgeState.Send(st)
	}
}

func suffix(e string) string {
	if e == "" {
		return ""
	}
	return ": " + e
}

func (c *IRCClient) IsLoggedIn() bool { return c.metaCopy().Host != "" }

// LogoutRemote never signs anything out on the network (safety.md): it only closes the connections.
func (c *IRCClient) LogoutRemote(ctx context.Context) { c.Disconnect() }

func (c *IRCClient) linkByKey(key string) *link {
	for _, l := range c.links {
		if l.key == key {
			return l
		}
	}
	return nil
}

func (c *IRCClient) linkByPrefix(prefix string) *link {
	for _, l := range c.links {
		if l.prefix == prefix {
			return l
		}
	}
	return nil
}

func (c *IRCClient) IsThisUser(ctx context.Context, userID networkid.UserID) bool {
	prefix, nick := splitGhostID(userID)
	l := c.linkByPrefix(prefix)
	if l == nil {
		return false
	}
	conn := l.current()
	if conn != nil && conn.CurrentNick() != "" && l.fold(conn, conn.CurrentNick()) == nick {
		return true
	}
	return l.fold(conn, c.metaCopy().Nick) == nick
}

// ownSender is the user on a link.
func (l *link) ownSender() bridgev2.EventSender {
	conn := l.current()
	nick := l.c.metaCopy().Nick
	if conn != nil && conn.CurrentNick() != "" {
		nick = conn.CurrentNick()
	}
	return bridgev2.EventSender{IsFromMe: true, SenderLogin: l.c.login.ID, Sender: ghostID(l.prefix, l.fold(conn, nick))}
}

func (c *IRCClient) GetCapabilities(ctx context.Context, portal *bridgev2.Portal) *event.RoomFeatures {
	m := c.metaCopy()
	f := &event.RoomFeatures{
		ID:                  "io.most.irc.v1",
		TypingNotifications: true,
		MaxTextLength:       4000,
	}
	f.ID += capsSuffix(m)
	if m.Tags {
		f.Reply = event.CapLevelFullySupported
		f.Reaction = event.CapLevelFullySupported
	}
	f.ReadReceipts = m.ReadMarker
	return f
}

func capsSuffix(m UserLoginMetadata) string {
	s := ""
	if m.Tags {
		s += "+tags"
	}
	if m.ReadMarker {
		s += "+read"
	}
	return s
}

// GetChatInfo describes a channel or query (irc.md "Conversations").
func (c *IRCClient) GetChatInfo(ctx context.Context, portal *bridgev2.Portal) (*bridgev2.ChatInfo, error) {
	key, folded := splitPortalID(portal.ID)
	l := c.linkByKey(key)
	if l == nil {
		return nil, fmt.Errorf("no IRC network %q on this account", key)
	}
	conn := l.current()
	own := l.ownSender()
	members := bridgev2.ChatMemberMap{}
	members.Set(bridgev2.ChatMember{EventSender: own, Membership: event.MembershipJoin})
	info := &bridgev2.ChatInfo{CanBackfill: conn != nil && l.hasHistory(conn) || c.metaCopy().History}
	if l.isChannel(conn, folded) {
		l.mu.Lock()
		name := l.chans[folded]
		topic := l.topics[folded]
		count := l.counts[folded]
		l.mu.Unlock()
		if name == "" {
			name = folded
		}
		group := database.RoomTypeDefault
		info.Name, info.Type = &name, &group
		if topic != "" {
			info.Topic = &topic
		}
		info.Members = &bridgev2.ChatMemberList{MemberMap: members, TotalMemberCount: count}
		if portal.MXID == "" {
			// Channels start muted on this device, like Slack's.
			info.UserLocal = &bridgev2.UserLocalPortalInfo{MutedUntil: &event.MutedForever}
		}
		return info, nil
	}
	other := ghostID(l.prefix, folded)
	dm := database.RoomTypeDM
	info.Type = &dm
	members.Set(bridgev2.ChatMember{EventSender: bridgev2.EventSender{Sender: other}, Membership: event.MembershipJoin, UserInfo: l.userInfo(folded)})
	info.Members = &bridgev2.ChatMemberList{IsFull: true, MemberMap: members, OtherUserID: other, TotalMemberCount: 2}
	return info, nil
}

// userInfo is a nick's profile: the nick as written, and its services account as the handle.
func (l *link) userInfo(folded string) *bridgev2.UserInfo {
	nick, account := l.displayName(folded)
	idents := []string{}
	if account != "" {
		idents = append(idents, Network+":"+account)
	}
	idents = append(idents, Network+":"+nick)
	return &bridgev2.UserInfo{Name: &nick, Identifiers: idents}
}

func (c *IRCClient) GetUserInfo(ctx context.Context, ghost *bridgev2.Ghost) (*bridgev2.UserInfo, error) {
	prefix, folded := splitGhostID(ghost.ID)
	l := c.linkByPrefix(prefix)
	if l == nil {
		name := folded
		return &bridgev2.UserInfo{Name: &name}, nil
	}
	return l.userInfo(folded), nil
}

// ResolveIdentifier starts a query with a nick or joins a channel, at the user's tap (irc.md
// "Conversations"). It sends nothing for a nick.
func (c *IRCClient) ResolveIdentifier(ctx context.Context, identifier string, createChat bool) (*bridgev2.ResolveIdentifierResponse, error) {
	ident := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(identifier), Network+":"))
	var l *link
	if prefix, name := splitGhostID(networkid.UserID(ident)); prefix != "" {
		l, ident = c.linkByPrefix(prefix), name
		if l == nil {
			return nil, fmt.Errorf("%s is not a network of this account", prefix)
		}
	} else if len(c.links) == 1 {
		l = c.links[0]
	} else {
		return nil, errors.New("this account has several networks; write network/nick")
	}
	if ident == "" || strings.ContainsAny(ident, " ,\x00\r\n") {
		return nil, fmt.Errorf("%q is not a nick or channel", identifier)
	}
	conn := l.current()
	if l.isChannel(conn, ident) {
		if !createChat {
			return &bridgev2.ResolveIdentifierResponse{}, nil
		}
		live := l.connected()
		if live == nil {
			return nil, errors.New("IRC is not connected; try again when it is")
		}
		if err := live.Join(ident); err != nil {
			return nil, err
		}
		f := l.fold(live, ident)
		l.mu.Lock()
		if l.chans[f] == "" {
			l.chans[f] = ident
		}
		l.mu.Unlock()
		return &bridgev2.ResolveIdentifierResponse{Chat: &bridgev2.CreateChatResponse{PortalKey: l.portalKey(f)}}, nil
	}
	if strings.ContainsAny(ident[:1], "0123456789-") {
		return nil, fmt.Errorf("%q is not a nick", ident)
	}
	l.remember(conn, ident, "")
	f := l.fold(conn, ident)
	gid := ghostID(l.prefix, f)
	ghost, err := c.ic.br.GetGhostByID(ctx, gid)
	if err != nil {
		return nil, err
	}
	resp := &bridgev2.ResolveIdentifierResponse{Ghost: ghost, UserID: gid, UserInfo: l.userInfo(f)}
	if createChat {
		resp.Chat = &bridgev2.CreateChatResponse{PortalKey: l.portalKey(f)}
	}
	return resp, nil
}

func (c *IRCClient) CreateChatWithGhost(ctx context.Context, ghost *bridgev2.Ghost) (*bridgev2.CreateChatResponse, error) {
	resp, err := c.ResolveIdentifier(ctx, string(ghost.ID), true)
	if err != nil {
		return nil, err
	}
	return resp.Chat, nil
}

// Wake sends one keepalive PING on each open connection (chat-networks.md "Telegram keepalive").
func (c *IRCClient) Wake(ctx context.Context) (checked, unanswered bool) {
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, l := range c.links {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ch, ok := l.ping(ctx)
			mu.Lock()
			checked = checked || ch
			unanswered = unanswered || (ch && !ok)
			mu.Unlock()
		}()
	}
	wg.Wait()
	c.saveLastSeen()
	return checked, unanswered
}

// Reset reconnects every open connection whose keepalive went unanswered.
func (c *IRCClient) Reset() bool {
	any := false
	for _, l := range c.links {
		if conn := l.current(); conn != nil && !c.paused.Load() {
			conn.Reconnect()
			any = true
		}
	}
	return any
}

// HasOpenConnection reports whether any connection is open, so the core keeps its keepalive
// alarm only while one is.
func (c *IRCClient) HasOpenConnection() bool {
	for _, l := range c.links {
		if l.connected() != nil {
			return true
		}
	}
	return false
}
