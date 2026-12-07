package bonjour

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/keplersj/mautrix-xmpp/pkg/xmppx"
	"github.com/rs/zerolog"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/bridgev2/simplevent"
	"maunium.net/go/mautrix/bridgev2/status"
	"maunium.net/go/mautrix/event"
)

// ErrNotNearby is returned when the peer is not on the local network now.
var ErrNotNearby = errors.New("not nearby: this person's Bonjour client isn't on this Wi-Fi now")

// BonjourClient is the local account: it advertises this device and holds the streams to peers.
type BonjourClient struct {
	bc    *BonjourConnector
	login *bridgev2.UserLogin
	log   zerolog.Logger

	connected atomic.Bool
	removed   atomic.Bool

	runMu sync.Mutex
	run   *runtime
}

// runtime is what runs while the account has the link: mDNS, the listener and the streams.
type runtime struct {
	cancel  context.CancelFunc
	node    *mdnsNode
	ln      net.Listener
	self    string
	mu      sync.Mutex
	streams map[string]*stream // by lowercased peer instance
	stopped bool               // under mu: stop took the streams; later ones are closed
	done    chan struct{}
}

var (
	_ bridgev2.NetworkAPI                    = (*BonjourClient)(nil)
	_ bridgev2.EditHandlingNetworkAPI        = (*BonjourClient)(nil)
	_ bridgev2.ReactionHandlingNetworkAPI    = (*BonjourClient)(nil)
	_ bridgev2.ReadReceiptHandlingNetworkAPI = (*BonjourClient)(nil)
	_ bridgev2.TypingHandlingNetworkAPI      = (*BonjourClient)(nil)
	_ bridgev2.IdentifierResolvingNetworkAPI = (*BonjourClient)(nil)
	_ bridgev2.ContactListingNetworkAPI      = (*BonjourClient)(nil)
)

func newClient(bc *BonjourConnector, login *bridgev2.UserLogin) *BonjourClient {
	return &BonjourClient{bc: bc, login: login, log: login.Log.With().Str("component", "bonjour").Logger()}
}

func (c *BonjourClient) meta() *UserLoginMetadata {
	m, _ := c.login.Metadata.(*UserLoginMetadata)
	if m == nil {
		m = &UserLoginMetadata{}
		c.login.Metadata = m
	}
	if m.Mode == "" {
		m.Mode = ModeOpen
	}
	return m
}

// Instance is this device's instance name, "user@host".
func (c *BonjourClient) Instance() string {
	m := c.meta()
	host := m.Host
	if host == "" {
		host = "most"
	}
	return userLabel(m.Nickname) + "@" + host
}

func (c *BonjourClient) Connect(ctx context.Context) {
	c.connected.Store(true)
	c.linkChanged(c.bc.currentLink())
}

func (c *BonjourClient) Disconnect() {
	c.connected.Store(false)
	c.stop()
}

func (c *BonjourClient) IsLoggedIn() bool { return true }

// LogoutRemote stops advertising; there is no remote account to sign out of.
func (c *BonjourClient) LogoutRemote(ctx context.Context) {
	c.removed.Store(true)
	c.Disconnect()
	c.bc.mu.Lock()
	if c.bc.client == c {
		c.bc.client = nil
	}
	c.bc.mu.Unlock()
}

func (c *BonjourClient) IsThisUser(ctx context.Context, userID networkid.UserID) bool {
	return strings.EqualFold(string(userID), c.Instance())
}

// linkChanged starts or stops the runtime for a new link.
func (c *BonjourClient) linkChanged(link *Link) {
	c.stop()
	if link == nil || !c.connected.Load() || c.removed.Load() {
		c.login.BridgeState.Send(status.BridgeState{StateEvent: status.StateConnected, Message: "Paused until mux is open on Wi-Fi",
			Info: map[string]any{"active": false}})
		return
	}
	if err := c.start(link); err != nil {
		c.log.Warn().Err(err).Msg("Bonjour couldn't start")
		c.login.BridgeState.Send(status.BridgeState{StateEvent: status.StateTransientDisconnect, Error: "bonjour-start-failed", Message: err.Error()})
		return
	}
	c.login.BridgeState.Send(status.BridgeState{StateEvent: status.StateConnected, Info: map[string]any{"active": true}})
}

func (c *BonjourClient) start(link *Link) error {
	c.runMu.Lock()
	defer c.runMu.Unlock()
	if c.run != nil {
		return nil
	}
	ln, err := c.bc.Listen(link)
	if err != nil {
		return fmt.Errorf("couldn't listen for peers: %w", err)
	}
	conn, err := c.bc.OpenPacketConn(link)
	if err != nil {
		_ = ln.Close()
		return fmt.Errorf("couldn't open mDNS: %w", err)
	}
	if !conn.Advertises() {
		c.log.Warn().Msg("Bonjour: port 5353 is taken; browsing only, peers can't find this device")
	}
	port := ln.Addr().(*net.TCPAddr).Port
	m := c.meta()
	self := Service{
		Instance: c.Instance(),
		Host:     m.Host,
		Port:     port,
		IPv4:     link.IPv4,
		TXT: map[string]string{
			"1st": m.Nickname, "last": "", "nick": m.Nickname, "status": c.status(), "msg": "",
			"port.p2pj": fmt.Sprint(port), "node": "most", "ver": "1",
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	r := &runtime{cancel: cancel, ln: ln, self: self.Instance, streams: map[string]*stream{}, done: make(chan struct{})}
	names := map[string]string{}
	var namesMu sync.Mutex
	r.node = newMDNSNode(conn, self, c.log, func() {
		namesMu.Lock()
		defer namesMu.Unlock()
		names = c.refreshPeerNames(ctx, r.node.Peers(), names)
	})
	c.run = r
	go func() {
		defer close(r.done)
		r.node.run(ctx)
	}()
	go c.acceptLoop(r)
	c.log.Info().Int("port", port).Int("addresses", len(link.IPv4)).Msg("Bonjour on")
	return nil
}

func (c *BonjourClient) stop() {
	c.runMu.Lock()
	r := c.run
	c.run = nil
	c.runMu.Unlock()
	if r == nil {
		return
	}
	r.cancel()
	_ = r.ln.Close()
	r.mu.Lock()
	streams := r.streams
	r.streams = map[string]*stream{}
	r.stopped = true
	r.mu.Unlock()
	for _, s := range streams {
		s.close()
	}
	select {
	case <-r.done:
	case <-time.After(3 * time.Second):
	}
	c.log.Info().Msg("Bonjour off")
}

func (c *BonjourClient) runtime() *runtime {
	c.runMu.Lock()
	defer c.runMu.Unlock()
	return c.run
}

func (c *BonjourClient) acceptLoop(r *runtime) {
	for {
		conn, err := r.ln.Accept()
		if err != nil {
			return
		}
		go func() {
			s, err := acceptStream(conn, r.self, func(from string, ip net.IP) string {
				// Trust the stream's from only when it names a peer seen on mDNS at that address,
				// or when nothing else is known; else take the peer the address belongs to.
				if from != "" {
					if p := r.node.Peer(from); p != nil || r.node.PeerByAddr(ip) == nil {
						return from
					}
				}
				if p := r.node.PeerByAddr(ip); p != nil {
					return p.Instance
				}
				return from
			})
			if err != nil {
				c.log.Debug().Err(err).Msg("Bonjour: refused an incoming stream")
				_ = conn.Close()
				return
			}
			if !r.adopt(s) {
				return
			}
			s.readLoop(c.handler(r))
		}()
	}
}

// adopt keeps an accepted stream as its peer's, or closes it when Bonjour stopped while the
// stream was being accepted.
func (r *runtime) adopt(s *stream) bool {
	r.mu.Lock()
	if r.stopped {
		r.mu.Unlock()
		s.close()
		return false
	}
	r.streams[strings.ToLower(s.peer)] = s
	r.mu.Unlock()
	return true
}

// streamTo returns the open stream to a peer, or opens one.
func (c *BonjourClient) streamTo(ctx context.Context, peer string) (*runtime, *stream, error) {
	r := c.runtime()
	if r == nil {
		return nil, nil, errors.New("Bonjour is paused; open mux on Wi-Fi")
	}
	key := strings.ToLower(peer)
	r.mu.Lock()
	s := r.streams[key]
	r.mu.Unlock()
	if s != nil && !s.closed.Load() {
		return r, s, nil
	}
	p := r.node.Peer(peer)
	if p == nil || !p.Ready() {
		return r, nil, ErrNotNearby
	}
	s, err := dialStream(ctx, r.self, p)
	if err != nil {
		return r, nil, fmt.Errorf("couldn't reach %s: %w", p.Name(), err)
	}
	r.mu.Lock()
	if old := r.streams[key]; old != nil && !old.closed.Load() {
		r.mu.Unlock()
		s.close()
		return r, old, nil
	}
	r.streams[key] = s
	r.mu.Unlock()
	go s.readLoop(c.handler(r))
	return r, s, nil
}

type streamEvents struct {
	c *BonjourClient
	r *runtime
}

func (c *BonjourClient) handler(r *runtime) streamHandler { return &streamEvents{c: c, r: r} }

func (h *streamEvents) streamClosed(s *stream) {
	h.r.mu.Lock()
	if h.r.streams[strings.ToLower(s.peer)] == s {
		delete(h.r.streams, strings.ToLower(s.peer))
	}
	h.r.mu.Unlock()
}

func (h *streamEvents) handleStanza(s *stream, msg *xmppx.Message) {
	h.c.handleMessage(s, msg)
}

// ---- IDs ----

// GhostID is a peer's user ID: its instance name, lowercased.
func GhostID(instance string) networkid.UserID { return networkid.UserID(strings.ToLower(instance)) }

func (c *BonjourClient) portalKey(peer string) networkid.PortalKey {
	return networkid.PortalKey{ID: networkid.PortalID(strings.ToLower(peer)), Receiver: c.login.ID}
}

// messageID names a message in a chat by its stanza ID; both sides' IDs share the chat's space, so
// a receipt, marker, correction or reaction finds the message whoever sent it.
func messageID(peer, stanzaID string) networkid.MessageID {
	return networkid.MessageID(strings.ToLower(peer) + "|" + stanzaID)
}

// stanzaIDOf is the stanza ID inside a message ID.
func stanzaIDOf(id networkid.MessageID) string {
	if _, after, ok := strings.Cut(string(id), "|"); ok {
		return after
	}
	return string(id)
}

func newStanzaID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return "most-" + hex.EncodeToString(b)
}

func (c *BonjourClient) sender(peer string) bridgev2.EventSender {
	return bridgev2.EventSender{Sender: GhostID(peer)}
}

func (c *BonjourClient) queue(evt bridgev2.RemoteEvent) {
	if res := c.bc.br.QueueRemoteEvent(c.login, evt); res.Error != nil {
		c.log.Warn().Err(res.Error).Msg("Failed to queue a Bonjour event")
	}
}

// refreshPeerNames updates exact discovered ghosts. The bridge propagates the name to their DMs.
func (c *BonjourClient) refreshPeerNames(ctx context.Context, peers []*Peer, previous map[string]string) map[string]string {
	names := make(map[string]string, len(peers))
	changed := len(peers) != len(previous)
	for _, peer := range peers {
		name, key := peer.Name(), strings.ToLower(peer.Instance)
		names[key] = name
		if previous[key] == name {
			continue
		}
		changed = true
		ghost, err := c.bc.br.GetExistingGhostByID(ctx, GhostID(peer.Instance))
		if err == nil && ghost != nil {
			ghost.UpdateInfo(ctx, &bridgev2.UserInfo{Name: &name})
		}
	}
	if changed && c.bc.PeersChanged != nil {
		c.bc.PeersChanged()
	}
	return names
}

// ---- incoming ----

// status is the XEP-0174 status to advertise: "avail", or "away" in Incognito, which keeps the
// user reachable on the Wi-Fi without announcing them as available (safety.md "Incognito and
// presence"). Without an Away hook the status is "away".
func (c *BonjourClient) status() string {
	if c.bc != nil && c.bc.Away != nil && !c.bc.Away() {
		return "avail"
	}
	return "away"
}

// RefreshBroadcast re-advertises the status after Incognito changes.
func (c *BonjourClient) RefreshBroadcast() {
	if r := c.runtime(); r != nil && r.node != nil {
		r.node.setStatus(c.status())
	}
}

// mayReceipt asks the connector's MayReceipt, refusing without one.
func (c *BonjourClient) mayReceipt(chat networkid.PortalKey) bool {
	return c.bc != nil && c.bc.MayReceipt != nil && c.bc.MayReceipt(chat)
}

func (c *BonjourClient) handleMessage(s *stream, msg *xmppx.Message) {
	if msg.Type == xmppx.MessageError || msg.Type == xmppx.MessageGroupchat {
		return
	}
	peer := s.peer
	meta := simplevent.EventMeta{PortalKey: c.portalKey(peer), Sender: c.sender(peer), Timestamp: time.Now()}
	if msg.Delay != nil && !msg.Delay.Stamp.IsZero() {
		meta.Timestamp = msg.Delay.Stamp
	}
	hasBody := strings.TrimSpace(msg.Body) != ""
	// A delivery receipt for a message with a body, when asked (XEP-0184). It tells the peer the
	// message arrived, not that it was read; Incognito still withholds it, as it withholds every
	// receipt (safety.md "Incognito and presence").
	if msg.ReceiptRequest != nil && msg.ID != "" && hasBody && msg.Replace == nil && c.mayReceipt(meta.PortalKey) {
		_ = s.send(&xmppx.Message{Type: xmppx.MessageChat, To: peer, From: s.self, ID: newStanzaID(), ReceiptReceived: &xmppx.Receipt{ID: msg.ID}})
	}
	if r := msg.ReceiptReceived; r != nil && r.ID != "" {
		m := meta
		m.Type = bridgev2.RemoteEventDeliveryReceipt
		c.queue(&simplevent.Receipt{EventMeta: m, Targets: []networkid.MessageID{messageID(peer, r.ID)}})
	}
	if d := msg.Displayed; d != nil && d.ID != "" {
		m := meta
		m.Type = bridgev2.RemoteEventReadReceipt
		c.queue(&simplevent.Receipt{EventMeta: m, LastTarget: messageID(peer, d.ID)})
	}
	if msg.Composing != nil || msg.Paused != nil || msg.Active != nil || msg.Inactive != nil || msg.Gone != nil {
		m := meta
		m.Type = bridgev2.RemoteEventTyping
		var timeout time.Duration
		if msg.Composing != nil {
			timeout = 30 * time.Second
		}
		c.queue(&simplevent.Typing{EventMeta: m, Timeout: timeout, Type: bridgev2.TypingTypeText})
	}
	if r := msg.Reactions; r != nil && r.ID != "" {
		m := meta
		m.Type = bridgev2.RemoteEventReactionSync
		var reactions []*bridgev2.BackfillReaction
		for _, emoji := range r.Reactions {
			if emoji = strings.TrimSpace(emoji); emoji != "" {
				reactions = append(reactions, &bridgev2.BackfillReaction{Sender: c.sender(peer), EmojiID: networkid.EmojiID(emoji), Emoji: emoji})
			}
		}
		c.queue(&simplevent.ReactionSync{EventMeta: m, TargetMessage: messageID(peer, r.ID), Reactions: &bridgev2.ReactionSyncData{
			Users: map[networkid.UserID]*bridgev2.ReactionSyncUser{GhostID(peer): {Reactions: reactions, HasAllReactions: true}},
		}})
	}
	if !hasBody && len(msg.OOB) == 0 && msg.OMEMO == nil {
		return
	}
	text := msg.Body
	for _, oob := range msg.OOB {
		if oob.URL != "" && !strings.Contains(text, oob.URL) {
			text = strings.TrimSpace(text + "\n" + oob.URL)
		}
	}
	notice := false
	if msg.OMEMO != nil || msg.OpenPGP != nil {
		text, notice = "Encrypted message; mux can't read it", true
	}
	if rep := msg.Replace; rep != nil && rep.ID != "" {
		m := meta
		m.Type = bridgev2.RemoteEventEdit
		c.queue(&simplevent.Message[string]{EventMeta: m, ID: messageID(peer, rep.ID), TargetMessage: messageID(peer, rep.ID), Data: text,
			ConvertEditFunc: convertEdit})
		return
	}
	id := msg.ID
	if msg.OriginID != nil && msg.OriginID.ID != "" {
		id = msg.OriginID.ID
	}
	if id == "" {
		sum := sha256.Sum256([]byte(peer + "\x00" + meta.Timestamp.UTC().Format(time.RFC3339Nano) + "\x00" + text))
		id = "h" + hex.EncodeToString(sum[:8])
	}
	m := meta
	m.Type = bridgev2.RemoteEventMessage
	m.CreatePortal = true
	c.queue(&simplevent.Message[string]{EventMeta: m, ID: messageID(peer, id), Data: text,
		ConvertMessageFunc: func(ctx context.Context, portal *bridgev2.Portal, intent bridgev2.MatrixAPI, data string) (*bridgev2.ConvertedMessage, error) {
			return convertText(data, notice), nil
		}})
}

func convertText(text string, notice bool) *bridgev2.ConvertedMessage {
	msgType := event.MsgText
	if notice {
		msgType = event.MsgNotice
	} else if rest, ok := strings.CutPrefix(text, "/me "); ok {
		msgType, text = event.MsgEmote, rest
	}
	return &bridgev2.ConvertedMessage{Parts: []*bridgev2.ConvertedMessagePart{{
		Type: event.EventMessage, Content: &event.MessageEventContent{MsgType: msgType, Body: text},
	}}}
}

func convertEdit(ctx context.Context, portal *bridgev2.Portal, intent bridgev2.MatrixAPI, existing []*database.Message, text string) (*bridgev2.ConvertedEdit, error) {
	if len(existing) == 0 {
		return nil, errors.New("edit of an unknown message")
	}
	return &bridgev2.ConvertedEdit{ModifiedParts: []*bridgev2.ConvertedEditPart{{
		Part: existing[0], Type: event.EventMessage, Content: &event.MessageEventContent{MsgType: event.MsgText, Body: text},
	}}}, nil
}

// ---- outgoing ----

func peerOf(portal *bridgev2.Portal) string { return string(portal.ID) }

// HandleMatrixMessage sends what the user typed. Bonjour chat carries text only.
func (c *BonjourClient) HandleMatrixMessage(ctx context.Context, msg *bridgev2.MatrixMessage) (*bridgev2.MatrixMessageResponse, error) {
	in := msg.Content
	body := in.Body
	switch in.MsgType {
	case event.MsgText, event.MsgNotice:
	case event.MsgEmote:
		body = "/me " + body
	default:
		return nil, fmt.Errorf("%w: Bonjour chat carries text only", bridgev2.ErrUnsupportedMessageType)
	}
	peer := peerOf(msg.Portal)
	r, s, err := c.streamTo(ctx, peer)
	if err != nil {
		return nil, bridgev2.WrapErrorInStatus(err).WithIsCertain(true)
	}
	id := newStanzaID()
	out := &xmppx.Message{
		Type: xmppx.MessageChat, ID: id, To: s.peer, From: r.self, Body: body,
		OriginID: &xmppx.OriginID{ID: id}, Active: &xmppx.Empty{}, ReceiptRequest: &xmppx.Empty{}, Markable: &xmppx.Empty{},
	}
	if err = s.send(out); err != nil {
		return nil, err
	}
	return &bridgev2.MatrixMessageResponse{DB: &database.Message{
		ID: messageID(peer, id), SenderID: GhostID(r.self), Timestamp: time.Now(),
	}}, nil
}

// HandleMatrixEdit sends a correction of the user's last message (XEP-0308).
func (c *BonjourClient) HandleMatrixEdit(ctx context.Context, msg *bridgev2.MatrixEdit) error {
	peer := peerOf(msg.Portal)
	r, s, err := c.streamTo(ctx, peer)
	if err != nil {
		return err
	}
	return s.send(&xmppx.Message{Type: xmppx.MessageChat, ID: newStanzaID(), To: s.peer, From: r.self, Body: msg.Content.Body,
		Replace: &xmppx.Replace{ID: stanzaIDOf(msg.EditTarget.ID)}})
}

func (c *BonjourClient) PreHandleMatrixReaction(ctx context.Context, msg *bridgev2.MatrixReaction) (bridgev2.MatrixReactionPreResponse, error) {
	key := msg.Content.RelatesTo.Key
	return bridgev2.MatrixReactionPreResponse{SenderID: GhostID(c.Instance()), EmojiID: networkid.EmojiID(key), Emoji: key, MaxReactions: 0}, nil
}

// sendReactions sends the user's whole set of reactions to a message (XEP-0444).
func (c *BonjourClient) sendReactions(ctx context.Context, portal *bridgev2.Portal, target networkid.MessageID, add string, remove networkid.EmojiID) error {
	peer := peerOf(portal)
	r, s, err := c.streamTo(ctx, peer)
	if err != nil {
		return err
	}
	existing, err := c.bc.br.DB.Reaction.GetAllToMessageBySender(ctx, c.login.ID, target, GhostID(r.self))
	if err != nil {
		return err
	}
	set := []string{}
	seen := map[string]bool{}
	for _, e := range existing {
		if e.EmojiID == remove || seen[string(e.EmojiID)] {
			continue
		}
		seen[string(e.EmojiID)] = true
		set = append(set, string(e.EmojiID))
	}
	if add != "" && !seen[add] {
		set = append(set, add)
	}
	return s.send(&xmppx.Message{Type: xmppx.MessageChat, ID: newStanzaID(), To: s.peer, From: r.self,
		Reactions: &xmppx.Reactions{ID: stanzaIDOf(target), Reactions: set}})
}

func (c *BonjourClient) HandleMatrixReaction(ctx context.Context, msg *bridgev2.MatrixReaction) (*database.Reaction, error) {
	if err := c.sendReactions(ctx, msg.Portal, msg.TargetMessage.ID, msg.Content.RelatesTo.Key, ""); err != nil {
		return nil, err
	}
	return &database.Reaction{}, nil
}

func (c *BonjourClient) HandleMatrixReactionRemove(ctx context.Context, msg *bridgev2.MatrixReactionRemove) error {
	return c.sendReactions(ctx, msg.Portal, msg.TargetReaction.MessageID, "", msg.TargetReaction.EmojiID)
}

// HandleMatrixReadReceipt sends a chat marker for the newest message the peer sent (XEP-0333).
// localmx hands receipts over only as the receipt policy allows (chat-networks.md "Incognito").
func (c *BonjourClient) HandleMatrixReadReceipt(ctx context.Context, msg *bridgev2.MatrixReadReceipt) error {
	target := msg.ExactMessage
	if target == nil {
		var err error
		if target, err = c.bc.br.DB.Message.GetLastPartAtOrBeforeTime(ctx, msg.Portal.PortalKey, msg.ReadUpTo); err != nil || target == nil {
			return err
		}
	}
	if c.IsThisUser(ctx, target.SenderID) {
		return nil
	}
	r := c.runtime()
	if r == nil {
		return nil // nobody to tell while paused
	}
	_, s, err := c.streamTo(ctx, peerOf(msg.Portal))
	if err != nil {
		return nil // the peer left; a marker isn't worth an error
	}
	return s.send(&xmppx.Message{Type: xmppx.MessageChat, ID: newStanzaID(), To: s.peer, From: r.self,
		Displayed: &xmppx.Marker{ID: stanzaIDOf(target.ID)}})
}

// HandleMatrixTyping sends a chat state (XEP-0085) on a stream that is already open.
func (c *BonjourClient) HandleMatrixTyping(ctx context.Context, msg *bridgev2.MatrixTyping) error {
	if msg.Type != bridgev2.TypingTypeText {
		return nil
	}
	r := c.runtime()
	if r == nil {
		return nil
	}
	r.mu.Lock()
	s := r.streams[strings.ToLower(peerOf(msg.Portal))]
	r.mu.Unlock()
	if s == nil {
		return nil
	}
	out := &xmppx.Message{Type: xmppx.MessageChat, To: s.peer, From: r.self}
	if msg.IsTyping {
		out.Composing = &xmppx.Empty{}
	} else {
		out.Paused = &xmppx.Empty{}
	}
	return s.send(out)
}

// ---- chats and people ----

func (c *BonjourClient) GetCapabilities(ctx context.Context, portal *bridgev2.Portal) *event.RoomFeatures {
	return &event.RoomFeatures{
		ID:                  "io.most.bonjour.v1",
		Edit:                event.CapLevelFullySupported,
		Reaction:            event.CapLevelFullySupported,
		ReadReceipts:        true,
		TypingNotifications: true,
	}
}

func (c *BonjourClient) peer(instance string) *Peer {
	if r := c.runtime(); r != nil {
		return r.node.Peer(instance)
	}
	return nil
}

func (c *BonjourClient) userInfo(instance string, p *Peer) *bridgev2.UserInfo {
	name := instance
	if at := strings.IndexByte(name, '@'); at > 0 {
		name = name[:at]
	}
	if p != nil {
		name = p.Name()
	}
	return &bridgev2.UserInfo{Name: &name}
}

func (c *BonjourClient) GetUserInfo(ctx context.Context, ghost *bridgev2.Ghost) (*bridgev2.UserInfo, error) {
	return c.userInfo(string(ghost.ID), c.peer(string(ghost.ID))), nil
}

func (c *BonjourClient) chatInfo(peer string) *bridgev2.ChatInfo {
	dm := database.RoomTypeDM
	own := c.Instance()
	members := bridgev2.ChatMemberMap{}
	members.Set(bridgev2.ChatMember{EventSender: bridgev2.EventSender{IsFromMe: true, SenderLogin: c.login.ID, Sender: GhostID(own)}, Membership: event.MembershipJoin})
	members.Set(bridgev2.ChatMember{EventSender: c.sender(peer), Membership: event.MembershipJoin, UserInfo: c.userInfo(peer, c.peer(peer))})
	return &bridgev2.ChatInfo{
		Type:    &dm,
		Members: &bridgev2.ChatMemberList{IsFull: true, MemberMap: members, OtherUserID: GhostID(peer), TotalMemberCount: 2},
	}
}

func (c *BonjourClient) GetChatInfo(ctx context.Context, portal *bridgev2.Portal) (*bridgev2.ChatInfo, error) {
	return c.chatInfo(peerOf(portal)), nil
}

func (c *BonjourClient) resolved(ctx context.Context, p *Peer, createChat bool) (*bridgev2.ResolveIdentifierResponse, error) {
	resp := &bridgev2.ResolveIdentifierResponse{UserID: GhostID(p.Instance), UserInfo: c.userInfo(p.Instance, p)}
	if ghost, err := c.bc.br.GetGhostByID(ctx, resp.UserID); err == nil {
		resp.Ghost = ghost
	}
	if createChat {
		resp.Chat = &bridgev2.CreateChatResponse{PortalKey: c.portalKey(p.Instance), PortalInfo: c.chatInfo(p.Instance)}
	}
	return resp, nil
}

// ResolveIdentifier finds a nearby peer by instance name or nickname.
func (c *BonjourClient) ResolveIdentifier(ctx context.Context, identifier string, createChat bool) (*bridgev2.ResolveIdentifierResponse, error) {
	r := c.runtime()
	if r == nil {
		return nil, errors.New("Bonjour is paused; open mux on Wi-Fi")
	}
	identifier = strings.TrimSpace(identifier)
	if p := r.node.Peer(identifier); p != nil {
		return c.resolved(ctx, p, createChat)
	}
	var match *Peer
	for _, p := range r.node.Peers() {
		if strings.EqualFold(p.Name(), identifier) {
			if match != nil {
				return nil, fmt.Errorf("several people nearby are called %s", identifier)
			}
			match = p
		}
	}
	if match == nil {
		return nil, ErrNotNearby
	}
	return c.resolved(ctx, match, createChat)
}

// GetContactList lists the peers nearby now.
func (c *BonjourClient) GetContactList(ctx context.Context) ([]*bridgev2.ResolveIdentifierResponse, error) {
	r := c.runtime()
	if r == nil {
		return nil, nil
	}
	var out []*bridgev2.ResolveIdentifierResponse
	for _, p := range r.node.Peers() {
		resp, _ := c.resolved(ctx, p, false)
		out = append(out, resp)
	}
	return out, nil
}

// NearbyEndpoints reads the live, addressable instances without creating directory ghosts.
func (c *BonjourClient) NearbyEndpoints() map[string]string {
	r := c.runtime()
	if r == nil {
		return nil
	}
	out := map[string]string{}
	for _, peer := range r.node.Peers() {
		out[string(GhostID(peer.Instance))] = peer.Name()
	}
	return out
}

// OpenNearbyChat uses the exact instance, even if another peer claims it as a nickname.
func (c *BonjourClient) OpenNearbyChat(ctx context.Context, instance string) (string, error) {
	r := c.runtime()
	if r == nil {
		return "", ErrNotNearby
	}
	peer := r.node.Peer(instance)
	if peer == nil || !peer.Ready() {
		return "", ErrNotNearby
	}
	portal, err := c.login.Bridge.GetPortalByKey(ctx, c.portalKey(peer.Instance))
	if err != nil {
		return "", err
	}
	portal.CleanupOrphanedDM(ctx, c.login.UserMXID)
	if portal.MXID == "" {
		if err := portal.CreateMatrixRoom(ctx, c.login, c.chatInfo(peer.Instance)); err != nil {
			return "", err
		}
	}
	return string(portal.MXID), nil
}

// Nearby is how many peers are in range now.
func (c *BonjourClient) Nearby() int {
	if r := c.runtime(); r != nil {
		return len(r.node.Peers())
	}
	return 0
}
