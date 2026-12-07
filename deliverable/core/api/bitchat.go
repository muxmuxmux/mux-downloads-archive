package api

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"most/core/secrets"
	"most/core/sources"
	"most/core/sources/bitchat"
	"most/core/store"
)

// Bitchat, the opt-in Bluetooth mesh (bitchat.md). The core runs the protocol; the platform's radio
// helper only reports links and frames (bitchat.rx) and writes the frames the core emits
// (bitchat.tx events). Nothing runs until the user turns Bitchat on.

const (
	bitchatConfigKey   = "bitchat.config"
	bitchatIdentityKey = "bitchat/identity"
	bitchatMaxPublic   = 4000 // bytes of one public message
)

// Bitchat modes: the radio runs only while the app is open, or always (in the foreground service).
const (
	bitchatModeOpen   = "open"
	bitchatModeAlways = "always"
)

type bitchatConfig struct {
	Enabled  bool   `json:"enabled"`
	Mode     string `json:"mode"`
	Nickname string `json:"nickname"`
}

type bitchatRuntime struct {
	mu     sync.Mutex
	cfg    bitchatConfig
	loaded bool
	id     *bitchat.Identity
	node   *bitchat.Node
	inbox  *bitchat.Inbox
	nearby int
	links  map[string]bool
	// receipted holds the messages a read receipt went out for, so each goes once.
	receipted map[string]bool
}

// BitchatStatus is the Bitchat card's state.
type BitchatStatus struct {
	Enabled     bool   `json:"enabled"`
	Mode        string `json:"mode"`
	Nickname    string `json:"nickname"`
	PeerID      string `json:"peer_id,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
	AccountID   string `json:"account_id,omitempty"`
	Nearby      int    `json:"nearby"`
	Links       int    `json:"links"`
	Running     bool   `json:"running"`
}

func (c *Core) bitchatLoadConfig() {
	b := &c.bitchat
	if b.loaded {
		return
	}
	b.loaded = true
	b.cfg.Mode = bitchatModeOpen
	if raw, err := c.Store.Meta(c.ctx, bitchatConfigKey); err == nil && raw != "" {
		_ = json.Unmarshal([]byte(raw), &b.cfg)
	}
	if b.cfg.Mode != bitchatModeAlways {
		b.cfg.Mode = bitchatModeOpen
	}
}

func (c *Core) bitchatSaveConfig() error {
	raw, _ := json.Marshal(c.bitchat.cfg)
	return c.Store.SetMeta(c.ctx, bitchatConfigKey, string(raw))
}

// startBitchat runs Bitchat at start when the user left it on.
func (c *Core) startBitchat() {
	b := &c.bitchat
	b.mu.Lock()
	defer b.mu.Unlock()
	c.bitchatLoadConfig()
	if b.cfg.Enabled {
		if err := c.bitchatRunLocked(); err != nil {
			c.log.Err(err).Msg("Bitchat did not start")
		}
	}
}

// bitchatIdentityLocked loads the identity, creating one the first time.
func (c *Core) bitchatIdentityLocked(create bool) (*bitchat.Identity, error) {
	b := &c.bitchat
	if b.id != nil {
		return b.id, nil
	}
	raw, err := c.secrets.Get(bitchatIdentityKey)
	if err == nil {
		id := &bitchat.Identity{}
		if err = json.Unmarshal([]byte(raw), id); err != nil {
			return nil, err
		}
		b.id = id
		return id, nil
	}
	if !errors.Is(err, secrets.ErrNotFound) || !create {
		return nil, err
	}
	id, err := bitchat.NewIdentity(nil)
	if err != nil {
		return nil, err
	}
	data, _ := json.Marshal(id)
	if err = c.secrets.Put(bitchatIdentityKey, string(data)); err != nil {
		return nil, err
	}
	b.id = id
	return id, nil
}

func (c *Core) bitchatRunLocked() error {
	b := &c.bitchat
	if b.node != nil {
		return nil
	}
	id, err := c.bitchatIdentityLocked(true)
	if err != nil {
		return err
	}
	if b.cfg.Nickname == "" {
		b.cfg.Nickname = "mux-" + id.PeerID().String()[:4]
		_ = c.bitchatSaveConfig()
	}
	accountID := bitchat.AccountID(id.PeerID())
	acc := &store.Account{ID: accountID, Kind: "chat", Network: bitchat.Network, LoginID: id.PeerID().String(),
		RemoteName: b.cfg.Nickname, State: sources.StateConnected}
	if err = c.Store.UpsertAccount(c.ctx, acc); err != nil {
		return err
	}
	b.inbox = &bitchat.Inbox{AccountID: accountID, Store: c.Store, Sink: (*sink)(c), PostConfirmed: c.postConfirmed}
	if _, err = b.inbox.MeshConversation(c.ctx); err != nil {
		return err
	}
	b.links, b.nearby, b.receipted = map[string]bool{}, 0, map[string]bool{}
	b.node = bitchat.NewNode(bitchat.Options{Identity: id, Nickname: b.cfg.Nickname, Events: (*bitchatEvents)(c),
		Log: c.log.With().Str("network", bitchat.Network).Logger(), Send: c.bitchatSend})
	b.node.Start()
	c.bitchatRestoreOutbox(b.inbox, b.node)
	(*sink)(c).AccountState(c.ctx, accountID, sources.StateConnected, "")
	c.log.Info().Str("peer", id.PeerID().String()).Msg("Bitchat on")
	go c.publishBitchatState()
	return nil
}

func (c *Core) bitchatStopLocked() {
	b := &c.bitchat
	node, inbox := b.node, b.inbox
	b.node, b.links, b.nearby = nil, nil, 0
	if node == nil {
		return
	}
	// The leave goes out through bitchat.tx before the radio helper stops.
	node.Stop()
	if inbox != nil {
		(*sink)(c).AccountState(c.ctx, inbox.AccountID, "OFF", "Bitchat is off")
	}
	c.log.Info().Msg("Bitchat off")
}

// bitchatRestoreOutbox puts the user's undelivered private messages of the last day back in the
// outbox (bitchat.md "Outbox").
func (c *Core) bitchatRestoreOutbox(in *bitchat.Inbox, node *bitchat.Node) {
	rows, err := c.Store.DB.QueryContext(c.ctx, `
		SELECT i.native_id, i.summary, COALESCE(cs.attempt_ts, i.ts), c.native_id FROM most_item i
		JOIN most_conversation c ON c.id = i.conversation_id
		LEFT JOIN most_chat_send cs ON cs.item_id = i.id
		WHERE i.account_id = ? AND i.from_me = 1 AND i.send_status IN ('pending', 'retrying', 'sent')
			AND COALESCE(cs.attempt_ts, i.ts) > ?
		ORDER BY COALESCE(cs.attempt_ts, i.ts), i.id`, in.AccountID, time.Now().Add(-24*time.Hour).UnixMilli())
	if err != nil {
		c.log.Err(err).Msg("Bitchat: could not read the outbox")
		return
	}
	defer rows.Close()
	for rows.Next() {
		var itemID, text, convNative string
		var ts int64
		if rows.Scan(&itemID, &text, &ts, &convNative) != nil {
			continue
		}
		peer, ok := in.PeerOfConversation(convNative)
		msgID, ok2 := in.MessageIDOf(itemID)
		if ok && ok2 {
			node.RestoreOutbox(peer, msgID, text, time.UnixMilli(ts), 1)
		}
	}
}

// bitchatSend hands one frame to the radio helper.
func (c *Core) bitchatSend(link string, frame []byte) {
	c.publish(map[string]any{"type": "bitchat.tx", "link": link, "data": base64.StdEncoding.EncodeToString(frame)})
}

func (c *Core) bitchatStatus() *BitchatStatus {
	b := &c.bitchat
	b.mu.Lock()
	defer b.mu.Unlock()
	c.bitchatLoadConfig()
	st := &BitchatStatus{Enabled: b.cfg.Enabled, Mode: b.cfg.Mode, Nickname: b.cfg.Nickname, Nearby: b.nearby,
		Links: len(b.links), Running: b.node != nil}
	if id, err := c.bitchatIdentityLocked(false); err == nil && id != nil {
		st.PeerID, st.Fingerprint, st.AccountID = id.PeerID().String(), id.Fingerprint(), bitchat.AccountID(id.PeerID())
	}
	return st
}

func (c *Core) publishBitchatState() {
	st := c.bitchatStatus()
	c.publish(map[string]any{"type": "bitchat.state", "state": st})
}

// bitchatConfigure turns Bitchat on or off and sets its mode and nickname. Turning it on happens only
// on the user's tap, after the platform got the Bluetooth permissions.
func (c *Core) bitchatConfigure(enabled *bool, mode, nickname *string) (*BitchatStatus, error) {
	b := &c.bitchat
	b.mu.Lock()
	c.bitchatLoadConfig()
	cfg := b.cfg
	if mode != nil {
		if *mode != bitchatModeOpen && *mode != bitchatModeAlways {
			b.mu.Unlock()
			return nil, errors.New("mode must be open or always")
		}
		cfg.Mode = *mode
	}
	if nickname != nil {
		nick := strings.TrimSpace(*nickname)
		if nick == "" || utf8.RuneCountInString(nick) > 32 || strings.ContainsFunc(nick, func(r rune) bool { return r < 0x20 }) {
			b.mu.Unlock()
			return nil, errors.New("the nickname needs 1 to 32 characters")
		}
		cfg.Nickname = nick
	}
	if enabled != nil {
		cfg.Enabled = *enabled
	}
	b.cfg = cfg
	err := c.bitchatSaveConfig()
	if err == nil {
		if cfg.Enabled {
			err = c.bitchatRunLocked()
			if err == nil && nickname != nil {
				b.node.SetNickname(cfg.Nickname)
				_ = c.Store.UpsertAccount(c.ctx, &store.Account{ID: b.inbox.AccountID, Kind: "chat", Network: bitchat.Network,
					LoginID: b.node.ID().String(), RemoteName: cfg.Nickname})
				c.publishAccount(b.inbox.AccountID)
			}
		} else {
			c.bitchatStopLocked()
		}
	}
	b.mu.Unlock()
	go c.publishBitchatState()
	if err != nil {
		return nil, err
	}
	return c.bitchatStatus(), nil
}

// bitchatForget stops Bitchat and deletes its identity; the next start creates a new one.
func (c *Core) bitchatForget() (*BitchatStatus, error) {
	b := &c.bitchat
	b.mu.Lock()
	c.bitchatLoadConfig()
	c.bitchatStopLocked()
	b.cfg.Enabled = false
	b.id = nil
	err := c.bitchatSaveConfig()
	if derr := c.secrets.Delete(bitchatIdentityKey); derr != nil && !errors.Is(derr, secrets.ErrNotFound) {
		err = derr
	}
	b.mu.Unlock()
	go c.publishBitchatState()
	if err != nil {
		return nil, err
	}
	return c.bitchatStatus(), nil
}

// bitchatRemoveAccount turns Bitchat off when its account is removed; the identity stays.
func (c *Core) bitchatRemoveAccount() {
	b := &c.bitchat
	b.mu.Lock()
	c.bitchatLoadConfig()
	c.bitchatStopLocked()
	b.cfg.Enabled = false
	_ = c.bitchatSaveConfig()
	b.mu.Unlock()
	go c.publishBitchatState()
}

func (c *Core) bitchatNode() (*bitchat.Node, *bitchat.Inbox) {
	b := &c.bitchat
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.node, b.inbox
}

// bitchatConversation reports whether a conversation is a Bitchat one.
func bitchatConversation(conv *store.Conversation) bool {
	return conv != nil && conv.Network == bitchat.Network
}

// bitchatMarkRead sends a DM's recent receipts no later than the covered incoming item.
func (c *Core) bitchatMarkRead(conv *store.Conversation, through store.ReceiptPosition) error {
	node, in := c.bitchatNode()
	if node == nil || in == nil || conv.AccountID != in.AccountID {
		return errors.New("Bitchat is off")
	}
	peer, ok := in.PeerOfConversation(conv.NativeID)
	if !ok {
		return errors.New("Bitchat receipts are only available in direct chats")
	}
	rows, err := c.Store.DB.QueryContext(c.ctx, `SELECT native_id FROM most_item WHERE conversation_id = ? AND account_id = ?
		AND kind = 'message' AND from_me = 0 AND relation_type = '' AND ts > ? AND ts <= ? AND id <= ?
		ORDER BY ts DESC, id DESC LIMIT 20`, conv.ID, conv.AccountID, time.Now().Add(-24*time.Hour).UnixMilli(), through.TS, through.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var native string
		if err := rows.Scan(&native); err != nil {
			return err
		}
		if id, ok := in.MessageIDOf(native); ok {
			ids = append(ids, id)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	b := &c.bitchat
	b.mu.Lock()
	unsent := ids[:0]
	for _, id := range ids {
		if !b.receipted[id] {
			b.receipted[id] = true
			unsent = append(unsent, id)
		}
	}
	b.mu.Unlock()
	if len(unsent) > 0 {
		node.SendReadReceipts(peer, unsent)
	}
	return nil
}

func (c *Core) bitchatFeatures(conv *store.Conversation, f *Features) {
	node, in := c.bitchatNode()
	if node == nil || in == nil || conv.AccountID != in.AccountID {
		f.UnavailableReason = "Bitchat is off"
		return
	}
	f.ReadReceipts = conv.NativeID != in.MeshConversationID()
}

// handleBitchat answers the bitchat.* methods; ok is false for any other.
func (c *Core) handleBitchat(method string, params json.RawMessage) (result any, ok bool, err error) {
	ok = true
	switch method {
	case "bitchat.status":
		return c.bitchatStatus(), ok, nil
	case "bitchat.configure":
		p, err := parse[struct {
			Enabled  *bool   `json:"enabled"`
			Mode     *string `json:"mode"`
			Nickname *string `json:"nickname"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		st, err := c.bitchatConfigure(p.Enabled, p.Mode, p.Nickname)
		return st, ok, err
	case "bitchat.forget":
		st, err := c.bitchatForget()
		return st, ok, err
	case "bitchat.peers":
		node, _ := c.bitchatNode()
		out := []map[string]any{}
		if node != nil {
			for _, p := range node.Peers() {
				out = append(out, map[string]any{"peer_id": p.ID.String(), "nickname": p.Nickname, "fingerprint": p.Fingerprint,
					"direct": p.Direct, "last_seen": p.LastSeen.UnixMilli()})
			}
		}
		return map[string]any{"peers": out}, ok, nil
	case "bitchat.link_up", "bitchat.link_down", "bitchat.rx":
		p, err := parse[struct {
			Link     string `json:"link"`
			MaxFrame int    `json:"max_frame"`
			Data     string `json:"data"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		return nil, ok, c.bitchatRadio(method, p.Link, p.MaxFrame, p.Data)
	}
	return nil, false, nil
}

// bitchatRadio passes the radio helper's link events and frames to the node.
func (c *Core) bitchatRadio(method, link string, maxFrame int, data string) error {
	if link == "" {
		return errors.New("link is required")
	}
	b := &c.bitchat
	b.mu.Lock()
	node := b.node
	changed := false
	if node != nil {
		switch method {
		case "bitchat.link_up":
			changed = !b.links[link]
			b.links[link] = true
		case "bitchat.link_down":
			changed = b.links[link]
			delete(b.links, link)
		}
	}
	b.mu.Unlock()
	if node == nil {
		return errors.New("Bitchat is off")
	}
	switch method {
	case "bitchat.link_up":
		node.LinkUp(link, maxFrame)
	case "bitchat.link_down":
		node.LinkDown(link)
	default:
		frame, err := base64.StdEncoding.DecodeString(data)
		if err != nil {
			return errors.New("data must be base64")
		}
		node.Receive(link, frame)
	}
	if changed {
		go c.publishBitchatState()
	}
	return nil
}

// bitchatEvents writes what the mesh hears into the store. It runs on the node's goroutine, so it
// never calls the node's synchronous methods.
type bitchatEvents Core

func (e *bitchatEvents) core() *Core { return (*Core)(e) }

func (e *bitchatEvents) inbox() *bitchat.Inbox {
	c := e.core()
	c.bitchat.mu.Lock()
	defer c.bitchat.mu.Unlock()
	return c.bitchat.inbox
}

func (e *bitchatEvents) PeerSeen(p bitchat.PeerInfo) {
	c := e.core()
	if in := e.inbox(); in != nil {
		if _, err := in.Identity(c.ctx, p); err != nil {
			c.log.Warn().Err(err).Msg("Bitchat: could not save a peer")
		}
		c.markPeopleDirty()
		// An existing DM follows the peer's nickname.
		if id, _, err := c.Store.ConversationIDByNativeID(c.ctx, in.DMConversationID(p.ID)); err == nil && id != 0 {
			if _, err = in.DMConversation(c.ctx, p); err == nil {
				(*sink)(c).ConversationChanged(c.ctx, id)
			}
		}
	}
	go c.publishBitchatState()
}

func (e *bitchatEvents) PublicMessage(from bitchat.PeerInfo, id, text string, ts time.Time) {
	c := e.core()
	in := e.inbox()
	if in == nil {
		return
	}
	convID, err := in.MeshConversation(c.ctx)
	if err == nil {
		_, err = in.Incoming(c.ctx, convID, from, id, text, ts, true)
	}
	if err != nil {
		c.log.Warn().Err(err).Msg("Bitchat: could not save a public message")
	}
}

func (e *bitchatEvents) PrivateMessage(from bitchat.PeerInfo, id, text string, ts time.Time) {
	c := e.core()
	in := e.inbox()
	if in == nil {
		return
	}
	convID, err := in.DMConversation(c.ctx, from)
	if err == nil {
		_, err = in.Incoming(c.ctx, convID, from, id, text, ts, true)
	}
	if err != nil {
		c.log.Warn().Err(err).Msg("Bitchat: could not save a private message")
	}
	c.markPeopleDirty()
}

func (e *bitchatEvents) MessageStatus(id, status, errMsg string) {
	c := e.core()
	if in := e.inbox(); in != nil {
		if status == "failed" {
			// The radio outbox can be exhausted after a copy has already reached the peer.
			status, errMsg = "uncertain", "Delivery could not be confirmed"
		}
		if err := in.SetStatus(c.ctx, id, status, errMsg); err != nil {
			c.log.Warn().Err(err).Msg("Bitchat: could not save a send status")
		}
	}
}

func (e *bitchatEvents) NearbyChanged(n int) {
	c := e.core()
	c.bitchat.mu.Lock()
	c.bitchat.nearby = n
	c.bitchat.mu.Unlock()
	go c.publishBitchatState()
}
