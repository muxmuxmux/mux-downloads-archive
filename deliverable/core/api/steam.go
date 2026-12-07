package api

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode"

	"most/core/directory"
	"most/core/localmx"
	"most/core/networks"
	"most/core/people"
	"most/core/secrets"
	"most/core/store"
)

const steamNetwork = "steam"

type steamCredentials struct {
	AccountName string `json:"account_name"`
	Token       string `json:"refresh_token"`
}

type steamRosterFriend struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	AvatarHash   string `json:"avatar_hash"`
	Status       string `json:"status"`
	Game         string `json:"game"`
	InGame       bool   `json:"in_game"`
	RichPresence string `json:"rich_presence"`
	LastOnline   int64  `json:"last_online"`
}

type steamMessage struct {
	PeerName  string `json:"peer_name"`
	Peer      string `json:"peer"`
	Timestamp int64  `json:"timestamp"`
	Ordinal   uint32 `json:"ordinal"`
	Text      string `json:"text"`
	Outgoing  bool   `json:"outgoing"`
	Backfill  bool   `json:"backfill"`
	// Kind is "text" (the default) or "game_invite". Game names the invited game, if known.
	Kind string `json:"kind"`
	Game string `json:"game"`
}

// steamReaction is one FriendMessages reaction notification. Reactor is the reacting account ID.
type steamReaction struct {
	Peer      string `json:"peer"`
	Timestamp int64  `json:"timestamp"`
	Ordinal   uint32 `json:"ordinal"`
	Reactor   string `json:"reactor"`
	Type      string `json:"type"`
	Key       string `json:"key"`
	Add       bool   `json:"add"`
}

// steamTypingTimeout is how long a Steam typing notice shows without a repeat.
const steamTypingTimeout = 10 * time.Second

func steamSecretKey(id string) string { return id + "/refresh_token" }

func steamID(value string) bool {
	id, err := strconv.ParseUint(value, 10, 64)
	return err == nil && strconv.FormatUint(id, 10) == value && id>>32 == 0x01100001 && uint32(id) != 0
}

func (c *Core) steamEnabled() bool { return c.cfg.SteamAndroid && c.cfg.SecretsKey != "" }

func (c *Core) steamNetworkInfo() *NetworkInfo {
	return &NetworkInfo{ID: steamNetwork, DisplayName: "Steam", Running: true,
		Capabilities: &networks.SteamCapabilities,
		Flows:        []LoginFlow{{ID: "qr", Name: "Steam Guard QR", Description: "Approve the QR code in Steam Mobile", Recommended: true}},
	}
}

func (c *Core) handleSteam(method string, raw json.RawMessage) (any, error) {
	if !c.steamEnabled() {
		return nil, errors.New("Steam requires Android encrypted storage")
	}
	c.steamMu.Lock()
	defer c.steamMu.Unlock()
	if method == "steam.target" {
		p, err := parse[struct {
			ConversationID int64 `json:"conversation_id"`
		}](raw)
		if err != nil {
			return nil, err
		}
		conv, err := c.Store.GetConversation(c.ctx, p.ConversationID)
		if err != nil || conv == nil || conv.Network != steamNetwork {
			return nil, err
		}
		peer := strings.TrimPrefix(conv.NativeID, conv.AccountID+"/")
		if !steamID(peer) {
			return nil, errors.New("Invalid Steam conversation")
		}
		return map[string]string{"id": conv.AccountID, "peer": peer}, nil
	}
	if method == "steam.connect_target" || method == "steam.connect_done" {
		p, err := parse[struct {
			PersonID   int64  `json:"person_id"`
			ProfileID  string `json:"profile_id"`
			AccountID  string `json:"account_id"`
			IdentityID int64  `json:"identity_id"`
			Error      string `json:"error"`
		}](raw)
		if err != nil {
			return nil, err
		}
		if method == "steam.connect_target" {
			return c.steamConnectTarget(p.PersonID, p.ProfileID, p.AccountID, p.IdentityID)
		}
		var result error
		if p.Error != "" {
			result = errors.New(p.Error)
		}
		c.logConnect(p.PersonID, steamNetwork, p.AccountID, result)
		return nil, nil
	}
	if method == "steam.person_action" {
		return nil, c.steamPersonAction(raw)
	}
	if method == "steam.accounts" {
		return c.Store.ListAccountsByNetwork(c.ctx, steamNetwork)
	}

	p, err := parse[struct {
		ID         string               `json:"id"`
		Account    steamCredentials     `json:"account"`
		State      string               `json:"state"`
		Friends    *[]steamRosterFriend `json:"friends"`
		Incoming   *[]steamRosterFriend `json:"incoming"`
		AvatarHash string               `json:"avatar_hash"`
		Peer       string               `json:"peer"`
		PersonID   int64                `json:"person_id"`
		IdentityID int64                `json:"identity_id"`
		ProfileID  string               `json:"profile_id"`
		Messages   []steamMessage       `json:"messages"`
		Nicknames  *map[string]string   `json:"nicknames"`
		Reaction   *steamReaction       `json:"reaction"`
		Timestamp  int64                `json:"timestamp"`
	}](raw)
	if err != nil {
		return nil, err
	}
	if method == "steam.playing" {
		return c.steamPlaying(p.ProfileID)
	}
	if !strings.HasPrefix(p.ID, steamNetwork+"/") || !steamID(strings.TrimPrefix(p.ID, steamNetwork+"/")) {
		return nil, errors.New("Invalid Steam account")
	}
	if method == "steam.register" {
		return c.registerSteam(p.ID, p.Account)
	}
	account, err := c.Store.GetAccount(c.ctx, p.ID)
	if err != nil {
		return nil, err
	}
	if account == nil || account.Network != steamNetwork {
		return nil, errors.New("Steam account is unavailable")
	}

	switch method {
	case "steam.roster":
		if p.Friends == nil {
			return nil, errors.New("Steam roster must be complete")
		}
		for _, friend := range *p.Friends {
			if !steamID(friend.ID) {
				return nil, errors.New("Invalid Steam friend ID")
			}
		}
		if p.Incoming != nil {
			if err := c.replaceSteamRequests(account, *p.Incoming); err != nil {
				return nil, err
			}
		}
		if p.Nicknames != nil {
			for peer := range *p.Nicknames {
				if !steamID(peer) {
					return nil, errors.New("Invalid Steam nickname ID")
				}
			}
		}
		return nil, c.replaceSteamRoster(account, *p.Friends, p.Nicknames)
	case "steam.friend_target":
		return c.steamFriendTarget(p.ID, p.PersonID, p.IdentityID, p.ProfileID)
	case "steam.avatar":
		return nil, c.refreshSteamAvatar(account.ID, p.Peer, p.AvatarHash, fetchSteamAvatar)
	case "steam.credentials":
		raw, err := c.secrets.Get(steamSecretKey(p.ID))
		if err != nil {
			return nil, err
		}
		var creds steamCredentials
		if err = json.Unmarshal([]byte(raw), &creds); err != nil {
			return nil, errors.New("Steam sign-in is unavailable")
		}
		return creds, nil
	case "steam.state":
		switch p.State {
		case "CONNECTING", "CONNECTED", "TRANSIENT_DISCONNECT", "BAD_CREDENTIALS":
		default:
			return nil, errors.New("Invalid Steam connection state")
		}
		if p.State != "CONNECTED" {
			c.steamPresence.Delete(p.ID)
		}
		changed, err := c.Store.SetAccountState(c.ctx, p.ID, p.State, "", "", "")
		if changed {
			c.publishAccount(p.ID)
		}
		return nil, err
	case "steam.typing":
		return nil, c.steamTyping(account.ID, p.Peer)
	case "steam.reaction":
		if p.Reaction == nil {
			return nil, errors.New("Invalid Steam reaction")
		}
		return nil, c.steamReact(account.ID, *p.Reaction)
	case "steam.read":
		return nil, c.steamRead(account.ID, p.Peer, p.Timestamp)
	case "steam.ingest", "steam.sent":
		if method == "steam.sent" && (len(p.Messages) != 1 || !p.Messages[0].Outgoing || p.Messages[0].Backfill) {
			return nil, errors.New("Invalid Steam send confirmation")
		}
		if len(p.Messages) > 100 {
			return nil, errors.New("Steam message page is too large")
		}
		items := make([]*store.Item, 0, len(p.Messages))
		for _, message := range p.Messages {
			item, err := c.ingestSteamMessage(p.ID, message)
			if err != nil {
				return nil, err
			}
			items = append(items, item)
			if method == "steam.sent" && item != nil {
				c.clearConversationDraft(item.ConversationID)
			}
		}
		return items, nil
	default:
		return nil, errors.New("Unknown Steam operation")
	}
}

func (c *Core) replaceSteamRequests(account *store.Account, incoming []steamRosterFriend) error {
	requests := make([]*store.StoredRequest, 0, len(incoming))
	for _, person := range incoming {
		if !steamID(person.ID) {
			return errors.New("Invalid Steam requester ID")
		}
		if account.ID == steamNetwork+"/"+person.ID {
			continue
		}
		requests = append(requests, &store.StoredRequest{
			Network: steamNetwork, Kind: store.RequestFriend, NativeID: person.ID,
			Name: strings.TrimSpace(person.Name), Context: "Friend request",
			Avatar: c.cachedRequestAvatar(c.ctx, account.ID, steamRequestAvatarURL(person.AvatarHash)),
			URL:    "https://steamcommunity.com/profiles/" + strings.TrimPrefix(account.ID, steamNetwork+"/") + "/friends/pending",
		})
	}
	seeded, err := c.Store.SourceState(c.ctx, account.ID, requestsSeededKey)
	if err != nil {
		return err
	}
	fresh, changed, err := c.Store.ReplaceRequests(c.ctx, account.ID, []string{store.RequestFriend}, requests, seeded == "")
	if err != nil {
		return err
	}
	if seeded == "" {
		_ = c.Store.SetSourceState(c.ctx, account.ID, requestsSeededKey, "1")
	}
	for _, request := range fresh {
		_ = c.Store.MarkRequestNotified(c.ctx, request.ID)
	}
	if len(fresh) > 0 {
		// The requester's picture may need a download; the roster push does not wait for it.
		c.sourcesWG.Add(1)
		go func() {
			defer c.sourcesWG.Done()
			for _, request := range fresh {
				c.announceStoredRequest(request)
			}
		}()
	}
	if changed {
		c.publishRequestsChanged()
	}
	return nil
}

func (c *Core) replaceSteamRoster(account *store.Account, friends []steamRosterFriend, nicknames *map[string]string) error {
	state, err := directory.LoadState(c.ctx, c.Store, account.ID, steamNetwork)
	if err != nil || state.Mode == directory.ModeOff {
		return err
	}
	entries := make([]store.DirectoryEntry, 0, len(friends))
	seen := make(map[string]bool, len(friends))
	for _, friend := range friends {
		if account.ID == steamNetwork+"/"+friend.ID || seen[friend.ID] {
			continue
		}
		seen[friend.ID] = true
		entry := store.DirectoryEntry{
			Network: steamNetwork, NativeID: friend.ID, Name: strings.TrimSpace(friend.Name), Relation: "friend",
		}
		if validSteamAvatarHash(friend.AvatarHash) {
			entry.Extra = map[string]string{"steam_avatar_expected": friend.AvatarHash}
		}
		entries = append(entries, entry)
	}
	changed, err := c.Store.ReplaceDirectorySnapshot(c.ctx, account.ID, entries)
	if changed {
		c.steamRosterDirty.Store(true)
		c.markPeopleDirty()
	}
	if err != nil {
		return err
	}
	c.updateSteamPresence(account.ID, friends)
	var labels map[string]string
	if nicknames != nil {
		labels = make(map[string]string, len(*nicknames))
		for peer, nickname := range *nicknames {
			if nickname = steamPresenceText(nickname); nickname != "" && account.ID != steamNetwork+"/"+peer {
				labels[peer] = nickname
			}
		}
	}
	if changed, err := c.Store.ReplaceSteamNicknames(c.ctx, account.ID, labels); err != nil {
		return err
	} else if changed {
		c.markPeopleDirty()
	}
	state.Count = len(entries)
	state.LastFull = c.now().UnixMilli()
	return state.Save(c.ctx, c.Store, account.ID)
}

func (c *Core) registerSteam(id string, creds steamCredentials) (*store.Account, error) {
	if creds.AccountName == "" || creds.Token == "" {
		return nil, errors.New("Steam sign-in returned incomplete credentials")
	}
	raw, err := json.Marshal(creds)
	if err != nil {
		return nil, err
	}
	key := steamSecretKey(id)
	old, err := c.secrets.Get(key)
	if err != nil && !errors.Is(err, secrets.ErrNotFound) {
		return nil, err
	}
	if err = c.secrets.Put(key, string(raw)); err != nil {
		return nil, err
	}
	account := &store.Account{ID: id, Kind: "chat", Network: steamNetwork,
		LoginID: strings.TrimPrefix(id, steamNetwork+"/"), RemoteName: creds.AccountName, State: "CONNECTED"}
	if err = c.Store.UpsertAccount(c.ctx, account); err != nil {
		if old != "" {
			return nil, errors.Join(err, c.secrets.Put(key, old))
		}
		return nil, errors.Join(err, c.secrets.Delete(key))
	}
	c.publishAccount(id)
	return account, nil
}

func (c *Core) ingestSteamMessage(account string, msg steamMessage) (*store.Item, error) {
	if !steamID(msg.Peer) || msg.Timestamp <= 0 || msg.Timestamp > int64(^uint32(0)) {
		return nil, errors.New("Invalid Steam message")
	}
	msgtype, body := "m.text", msg.Text
	switch msg.Kind {
	case "", "text":
		if body == "" {
			return nil, errors.New("Invalid Steam message")
		}
	case "game_invite":
		msgtype, body = "m.notice", steamInviteText(msg.Game, msg.Outgoing)
	default:
		return nil, errors.New("Invalid Steam message kind")
	}
	ctx := c.ctx
	chat := account + "/" + msg.Peer
	native := chat + "/" + strconv.FormatInt(msg.Timestamp, 10) + "/" + strconv.FormatUint(uint64(msg.Ordinal), 10)
	if it, err := c.Store.ItemByNativeID(ctx, native); err != nil || it != nil {
		return it, err
	}
	identity, _, err := c.Store.EnsureIdentity(ctx, steamNetwork, msg.Peer, "")
	if err != nil {
		return nil, err
	}
	name := strings.TrimSpace(msg.PeerName)
	if name != "" {
		if err = c.Store.SetIdentityName(ctx, identity, name); err != nil {
			return nil, err
		}
	}
	if err = c.Store.AddIdentitySource(ctx, identity, account, store.OriginChat, "", 0); err != nil {
		return nil, err
	}
	if _, err = people.Resolve(ctx, c.Store, identity); err != nil {
		return nil, err
	}
	conv, created, err := c.Store.EnsureConversation(ctx, chat, account, "dm")
	if err != nil {
		return nil, err
	}
	if err = c.Store.AddConversationIdentity(ctx, conv, identity); err != nil {
		return nil, err
	}
	if created || name != "" {
		if name == "" {
			name = "Steam friend " + msg.Peer
		}
		if err = c.Store.SetConversationTitle(ctx, conv, name); err != nil {
			return nil, err
		}
	}
	payload, err := json.Marshal(map[string]string{"msgtype": msgtype, "body": body})
	if err != nil {
		return nil, err
	}
	item := &store.Item{AccountID: account, ConversationID: conv, Kind: "message", EventType: "m.room.message",
		NativeID: native, TS: time.Unix(msg.Timestamp, 0).UnixMilli(), FromMe: msg.Outgoing, Summary: body, Payload: payload}
	if !msg.Outgoing {
		item.SenderIdentityID = &identity
	}
	// A live message from the friend is new: it counts as unread and notifies. History fetched at
	// connect may already have been read elsewhere, so it does neither (steam.md).
	live := !msg.Outgoing && !msg.Backfill
	inserted, err := c.Store.InsertItem(ctx, item, live)
	if err != nil {
		return nil, err
	}
	if !inserted {
		return c.Store.ItemByNativeID(ctx, native)
	}
	// ItemAdded ends the friend's typing notice for a live message.
	(*sink)(c).ItemAdded(ctx, item, live)
	c.markPeopleDirty()
	c.publish(map[string]any{"type": "hub.changed"})
	return item, nil
}

func steamInviteText(game string, outgoing bool) string {
	game = steamPresenceText(game)
	if game == "" || len(game) > 120 {
		game = "a game"
	}
	if outgoing {
		return "You sent an invite to play " + game
	}
	return "Invited you to play " + game
}

// steamConversation finds an existing Steam conversation and its friend. Passive events never
// create a conversation.
func (c *Core) steamConversation(account, peer string) (conv, identity int64, err error) {
	if !steamID(peer) {
		return 0, 0, errors.New("Invalid Steam friend ID")
	}
	conv, _, err = c.Store.ConversationIDByNativeID(c.ctx, account+"/"+peer)
	if err != nil || conv == 0 {
		return 0, 0, err
	}
	err = c.Store.DB.QueryRowContext(c.ctx, `SELECT i.id FROM most_identity i
		JOIN most_conversation_identity ci ON ci.identity_id = i.id
		WHERE ci.conversation_id = ? AND i.network = ? AND i.native_id = ?`, conv, steamNetwork, peer).Scan(&identity)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, 0, nil
	}
	return conv, identity, err
}

// steamTyping shows a friend's typing notice. Nothing is stored or sent to Steam.
func (c *Core) steamTyping(account, peer string) error {
	conv, identity, err := c.steamConversation(account, peer)
	if err != nil || identity == 0 {
		return err
	}
	(*sink)(c).Typing(c.ctx, localmx.Typing{ConversationID: conv, IdentityID: identity, Typing: true, Timeout: steamTypingTimeout})
	return nil
}

// steamRead applies an acknowledgement from the user's other Steam client to local read state.
func (c *Core) steamRead(account, peer string, timestamp int64) error {
	if timestamp <= 0 || timestamp > int64(^uint32(0)) {
		return errors.New("Invalid Steam read time")
	}
	conv, _, err := c.steamConversation(account, peer)
	if err != nil || conv == 0 {
		return err
	}
	changed, err := c.Store.ReadConversationThrough(c.ctx, conv, time.Unix(timestamp, 0).UnixMilli())
	if err != nil || !changed {
		return err
	}
	(*sink)(c).ConversationChanged(c.ctx, conv)
	c.publish(map[string]any{"type": "hub.changed"})
	return nil
}

// steamReact adds or removes a reaction on the message named by its timestamp and ordinal.
func (c *Core) steamReact(account string, r steamReaction) error {
	key := strings.TrimSpace(r.Key)
	if r.Timestamp <= 0 || r.Timestamp > int64(^uint32(0)) || !steamID(r.Reactor) ||
		(r.Type != "emoticon" && r.Type != "sticker") || key == "" || len(key) > 128 ||
		strings.ContainsFunc(key, unicode.IsControl) {
		return errors.New("Invalid Steam reaction")
	}
	conv, identity, err := c.steamConversation(account, r.Peer)
	if err != nil || identity == 0 {
		return err
	}
	fromMe := account == steamNetwork+"/"+r.Reactor
	if !fromMe && r.Reactor != r.Peer {
		return errors.New("Invalid Steam reactor")
	}
	ctx := c.ctx
	target := account + "/" + r.Peer + "/" + strconv.FormatInt(r.Timestamp, 10) + "/" + strconv.FormatUint(uint64(r.Ordinal), 10)
	if it, err := c.Store.ItemByNativeID(ctx, target); err != nil || it == nil || it.ConversationID != conv {
		return err
	}
	native := target + "/reaction/" + r.Reactor + "/" + r.Type + "/" + key
	existing, err := c.Store.ItemByNativeID(ctx, native)
	if err != nil {
		return err
	}
	if !r.Add {
		if existing == nil {
			return nil
		}
		if err = c.Store.DeleteItem(ctx, existing.ID); err != nil {
			return err
		}
		(*sink)(c).ItemChanged(ctx, conv, target)
		c.publish(map[string]any{"type": "hub.changed"})
		return nil
	}
	if existing != nil {
		return nil
	}
	payload, err := json.Marshal(map[string]any{"m.relates_to": map[string]string{
		"rel_type": "m.annotation", "event_id": target, "key": key}})
	if err != nil {
		return err
	}
	it := &store.Item{AccountID: account, ConversationID: conv, Kind: "message", EventType: "m.reaction",
		NativeID: native, TS: c.now().UnixMilli(), FromMe: fromMe, Summary: key, Payload: payload,
		RelatesTo: target, RelationType: "reaction"}
	if !fromMe {
		it.SenderIdentityID = &identity
	}
	inserted, line, err := c.Store.InsertLiveReaction(ctx, it)
	if err != nil || !inserted {
		return err
	}
	(*sink)(c).ItemChanged(ctx, conv, target)
	if line != "" {
		if full, err := c.Store.GetItem(ctx, it.ID); err == nil && full != nil {
			it = full
		}
		// The alert carries the actor and item kind only, never the target's content.
		notice := *it
		notice.Summary, notice.Payload, notice.BlobRef = line, json.RawMessage("{}"), ""
		(*sink)(c).ItemAdded(ctx, &notice, true)
	}
	return nil
}
