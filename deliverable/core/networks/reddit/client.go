package reddit

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/bridgev2/status"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"
)

// RedditClient is one logged-in Reddit account: a Matrix client of Reddit's chat homeserver.
type RedditClient struct {
	rc    *RedditConnector
	login *bridgev2.UserLogin
	log   zerolog.Logger

	cli atomic.Pointer[mautrix.Client]
	// mu guards the login metadata and serialises session renewal.
	mu sync.Mutex

	runMu  sync.Mutex
	cancel context.CancelFunc
	done   chan struct{}

	// typing is who was typing in each room at the last sync (sync goroutine only).
	typing map[id.RoomID]map[id.UserID]bool
}

var (
	_ bridgev2.NetworkAPI                    = (*RedditClient)(nil)
	_ bridgev2.ReactionHandlingNetworkAPI    = (*RedditClient)(nil)
	_ bridgev2.RedactionHandlingNetworkAPI   = (*RedditClient)(nil)
	_ bridgev2.ReadReceiptHandlingNetworkAPI = (*RedditClient)(nil)
	_ bridgev2.TypingHandlingNetworkAPI      = (*RedditClient)(nil)
	_ bridgev2.BackfillingNetworkAPI         = (*RedditClient)(nil)
)

func newClient(rc *RedditConnector, login *bridgev2.UserLogin) *RedditClient {
	c := &RedditClient{rc: rc, login: login, log: login.Log.With().Str("component", "reddit").Logger(), typing: map[id.RoomID]map[id.UserID]bool{}}
	meta := c.meta()
	if meta.AccessToken != "" {
		if cli, err := rc.newMatrixClient(meta.UserID, meta.AccessToken); err == nil {
			cli.DeviceID = meta.DeviceID
			cli.Log = c.log
			cli.StateStore = nil
			c.cli.Store(cli)
		}
	}
	return c
}

func (c *RedditClient) meta() *UserLoginMetadata {
	m, _ := c.login.Metadata.(*UserLoginMetadata)
	if m == nil {
		m = &UserLoginMetadata{}
		c.login.Metadata = m
	}
	return m
}

func (c *RedditClient) client() *mautrix.Client { return c.cli.Load() }

// ownID is the account's Matrix user ID.
func (c *RedditClient) ownID() id.UserID {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.meta().UserID
}

func (c *RedditClient) Connect(ctx context.Context) {
	if c.client() == nil {
		c.login.BridgeState.Send(status.BridgeState{StateEvent: status.StateBadCredentials, Error: "reddit-no-session", Message: "Log in to Reddit again"})
		return
	}
	c.runMu.Lock()
	defer c.runMu.Unlock()
	if c.cancel != nil {
		return
	}
	runCtx, cancel := context.WithCancel(c.log.WithContext(context.Background()))
	c.cancel = cancel
	c.done = make(chan struct{})
	c.login.BridgeState.Send(status.BridgeState{StateEvent: status.StateConnecting})
	go c.run(runCtx, c.done)
}

func (c *RedditClient) Disconnect() {
	c.runMu.Lock()
	cancel, done := c.cancel, c.done
	c.cancel, c.done = nil, nil
	c.runMu.Unlock()
	if cancel == nil {
		return
	}
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
	}
}

func (c *RedditClient) IsLoggedIn() bool { return c.client() != nil }

// LogoutRemote never signs out on Reddit (safety.md): removing the account only stops the client.
func (c *RedditClient) LogoutRemote(ctx context.Context) { c.Disconnect() }

func (c *RedditClient) IsThisUser(ctx context.Context, userID networkid.UserID) bool {
	return userID == GhostID(c.ownID())
}

func (c *RedditClient) GetCapabilities(ctx context.Context, portal *bridgev2.Portal) *event.RoomFeatures {
	images := map[string]event.CapabilitySupportLevel{
		"image/jpeg": event.CapLevelFullySupported, "image/png": event.CapLevelFullySupported,
		"image/gif": event.CapLevelFullySupported, "image/webp": event.CapLevelFullySupported,
	}
	return &event.RoomFeatures{
		ID: "io.most.reddit.v1",
		File: event.FileFeatureMap{
			event.MsgImage: {MimeTypes: images, MaxSize: maxMedia},
			event.MsgVideo: {MimeTypes: map[string]event.CapabilitySupportLevel{"video/mp4": event.CapLevelPartialSupport}, MaxSize: maxMedia},
			event.MsgFile:  {MimeTypes: map[string]event.CapabilitySupportLevel{"*/*": event.CapLevelPartialSupport}, MaxSize: maxMedia},
		},
		Reply:               event.CapLevelFullySupported,
		Reaction:            event.CapLevelFullySupported,
		Delete:              event.CapLevelFullySupported,
		ReadReceipts:        true,
		TypingNotifications: true,
	}
}

// maxMedia caps media downloaded from or sent to Reddit.
const maxMedia = 100 << 20

// run keeps the long-poll sync going until the client is disconnected or Reddit rejects the session.
func (c *RedditClient) run(ctx context.Context, done chan struct{}) {
	defer close(done)
	backoff := 2 * time.Second
	connected := false
	for ctx.Err() == nil {
		err := c.ensureSession(ctx, false)
		if err == nil {
			err = c.syncOnce(ctx)
			if errors.Is(err, mautrix.MUnknownToken) {
				c.log.Info().Msg("Chat token no longer accepted, renewing")
				err = c.ensureSession(ctx, true)
			}
		}
		switch {
		case ctx.Err() != nil:
			return
		case errors.Is(err, ErrSessionRejected):
			c.log.Warn().Err(err).Msg("Reddit rejected the session")
			c.login.BridgeState.Send(status.BridgeState{StateEvent: status.StateBadCredentials, Error: "reddit-session-rejected", Message: "Log in to Reddit again"})
			c.runMu.Lock()
			c.cancel = nil
			c.runMu.Unlock()
			return
		case err != nil:
			c.log.Warn().Err(err).Dur("retry_in", backoff).Msg("Reddit sync failed")
			connected = false
			c.login.BridgeState.Send(status.BridgeState{StateEvent: status.StateTransientDisconnect, Error: "reddit-sync-failed", Message: err.Error()})
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
			backoff = min(backoff*2, 5*time.Minute)
		default:
			backoff = 2 * time.Second
			if !connected {
				connected = true
				c.login.BridgeState.Send(status.BridgeState{StateEvent: status.StateConnected})
			}
		}
	}
}

// ensureSession renews the chat session when its token is about to expire, or when force is set.
func (c *RedditClient) ensureSession(ctx context.Context, force bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	meta := c.meta()
	if !force && time.UnixMilli(meta.TokenExpires).After(time.Now().Add(renewBefore)) {
		return nil
	}
	cookies := maps.Clone(meta.Cookies)
	if cookies == nil {
		cookies = map[string]string{}
	}
	tok, err := c.rc.mintToken(ctx, cookies)
	if err != nil {
		return err
	}
	resp, err := c.rc.matrixLogin(ctx, tok, meta.DeviceID)
	if err != nil {
		return err
	}
	if meta.UserID != "" && resp.UserID != meta.UserID {
		return fmt.Errorf("%w (the cookies belong to another account)", ErrSessionRejected)
	}
	cli, err := c.rc.newMatrixClient(resp.UserID, resp.AccessToken)
	if err != nil {
		return err
	}
	cli.DeviceID = resp.DeviceID
	cli.Log = c.log
	cli.StateStore = nil
	meta.Cookies = cookies
	meta.AccessToken = resp.AccessToken
	meta.TokenExpires = tok.Expires.UnixMilli()
	meta.UserID = resp.UserID
	meta.DeviceID = resp.DeviceID
	c.cli.Store(cli)
	c.log.Info().Time("expires", tok.Expires).Msg("Renewed the Reddit chat session")
	return c.login.Save(ctx)
}

// syncFilter asks for the last 20 messages of each room on the first sync, and no presence.
const syncFilter = `{"room":{"timeline":{"limit":20},"state":{"lazy_load_members":true}},"presence":{"not_types":["*"]},"account_data":{"not_types":["*"]}}`

func (c *RedditClient) syncOnce(ctx context.Context) error {
	c.mu.Lock()
	since := c.meta().NextBatch
	c.mu.Unlock()
	timeout := c.rc.SyncTimeout
	if since == "" {
		timeout = 0
	}
	resp, err := c.client().FullSyncRequest(ctx, mautrix.ReqSync{
		Since:    since,
		Timeout:  int(timeout / time.Millisecond),
		FilterID: syncFilter,
		// Syncing without set_presence marks the user online (Matrix client-server API); mux never
		// announces presence here (safety.md "Incognito and presence").
		SetPresence: event.PresenceOffline,
	})
	if err != nil {
		return err
	}
	c.handleSync(ctx, resp, since == "")
	if resp.NextBatch != "" && resp.NextBatch != since {
		c.mu.Lock()
		c.meta().NextBatch = resp.NextBatch
		c.mu.Unlock()
		if err = c.login.Save(ctx); err != nil {
			c.log.Warn().Err(err).Msg("Failed to save the sync position")
		}
	}
	return nil
}

// portalKey is the portal of a Reddit room for this login.
func (c *RedditClient) portalKey(roomID id.RoomID) networkid.PortalKey {
	return networkid.PortalKey{ID: networkid.PortalID(roomID), Receiver: c.login.ID}
}

// sender names who sent an event.
func (c *RedditClient) sender(userID id.UserID) bridgev2.EventSender {
	s := bridgev2.EventSender{Sender: GhostID(userID)}
	if userID == c.ownID() {
		s.IsFromMe = true
		s.SenderLogin = c.login.ID
	}
	return s
}

// userMXID is the Matrix ID of a Reddit ghost, on the account's own server.
func (c *RedditClient) userMXID(ghost networkid.UserID) id.UserID {
	server := c.ownID().Homeserver()
	if server == "" {
		server = "reddit.com"
	}
	return id.NewUserID(string(ghost), server)
}

// usernameOf reads a user's Reddit username: their profile display name, else their t2_ ID.
func usernameOf(ctx context.Context, cli *mautrix.Client, userID id.UserID) string {
	if p, err := cli.GetProfile(ctx, userID); err == nil && strings.TrimSpace(p.DisplayName) != "" {
		return strings.TrimPrefix(strings.TrimSpace(p.DisplayName), "u/")
	}
	return userID.Localpart()
}

// parse fills an event's parsed content, keeping custom types raw.
func parse(evt *event.Event) {
	if evt == nil || evt.Content.Parsed != nil {
		return
	}
	_ = evt.Content.ParseRaw(evt.Type)
}

// GetUserInfo reads a Reddit user's username and chat avatar.
func (c *RedditClient) GetUserInfo(ctx context.Context, ghost *bridgev2.Ghost) (*bridgev2.UserInfo, error) {
	if ghost.ID == SystemUser {
		return systemUserInfo(), nil
	}
	p, err := c.client().GetProfile(ctx, c.userMXID(ghost.ID))
	if err != nil {
		return nil, err
	}
	return c.userInfo(ghost.ID, p.DisplayName, p.AvatarURL.CUString()), nil
}

func systemUserInfo() *bridgev2.UserInfo {
	name, bot := "Reddit", true
	return &bridgev2.UserInfo{Name: &name, IsBot: &bot}
}

// userInfo builds a ghost's profile from a display name and an avatar URI.
func (c *RedditClient) userInfo(ghost networkid.UserID, displayName string, avatar id.ContentURIString) *bridgev2.UserInfo {
	if ghost == SystemUser {
		return systemUserInfo()
	}
	name := strings.TrimPrefix(strings.TrimSpace(displayName), "u/")
	if name == "" {
		name = string(ghost)
	}
	info := &bridgev2.UserInfo{Name: &name}
	if uri, err := avatar.Parse(); err == nil && uri.IsValid() {
		info.Avatar = &bridgev2.Avatar{
			ID:  networkid.AvatarID(avatar),
			Get: func(ctx context.Context) ([]byte, error) { return c.download(ctx, uri) },
		}
	}
	return info
}

// GetChatInfo reads a room's state: its members, name and kind (chat-networks.md "Conversations").
func (c *RedditClient) GetChatInfo(ctx context.Context, portal *bridgev2.Portal) (*bridgev2.ChatInfo, error) {
	state, err := c.client().State(ctx, id.RoomID(portal.ID))
	if err != nil {
		return nil, err
	}
	return c.chatInfo(state, portal.MXID == ""), nil
}

// chatInfo builds a portal's info from the room's full state; isNew marks a portal being created,
// whose channels start muted.
func (c *RedditClient) chatInfo(state mautrix.RoomStateMap, isNew bool) *bridgev2.ChatInfo {
	own := c.ownID()
	members := bridgev2.ChatMemberMap{}
	var others []string
	var other networkid.UserID
	for key, evt := range state[event.StateMember] {
		parse(evt)
		m := evt.Content.AsMember()
		if m.Membership != event.MembershipJoin && m.Membership != event.MembershipInvite {
			continue
		}
		userID := id.UserID(key)
		ghost := GhostID(userID)
		info := c.userInfo(ghost, m.Displayname, m.AvatarURL)
		members.Set(bridgev2.ChatMember{EventSender: c.sender(userID), Membership: m.Membership, UserInfo: info})
		if userID != own {
			others = append(others, *info.Name)
			other = ghost
		}
	}
	info := &bridgev2.ChatInfo{
		Members:     &bridgev2.ChatMemberList{IsFull: true, MemberMap: members, TotalMemberCount: len(members)},
		CanBackfill: true,
	}
	name := ""
	if evt := state[event.StateRoomName][""]; evt != nil {
		parse(evt)
		name = strings.TrimSpace(evt.Content.AsRoomName().Name)
	}
	if evt := state[event.StateRoomAvatar][""]; evt != nil {
		parse(evt)
		if url := evt.Content.AsRoomAvatar().URL; url != "" {
			if uri, err := url.Parse(); err == nil && uri.IsValid() {
				info.Avatar = &bridgev2.Avatar{ID: networkid.AvatarID(url), Get: func(ctx context.Context) ([]byte, error) { return c.download(ctx, uri) }}
			}
		}
	}
	channel := isChannel(state)
	if len(members) == 2 && other != "" && name == "" && !channel {
		dm := database.RoomTypeDM
		info.Type = &dm
		info.Members.OtherUserID = other
		return info
	}
	group := database.RoomTypeDefault
	info.Type = &group
	if name == "" {
		sortNames(others)
		name = strings.Join(others, ", ")
	}
	if name != "" {
		info.Name = &name
	}
	if channel && isNew && c.rc.MuteChannels {
		info.UserLocal = &bridgev2.UserLocalPortalInfo{MutedUntil: &event.MutedForever}
	}
	return info
}

func sortNames(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && strings.ToLower(s[j]) < strings.ToLower(s[j-1]); j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

// isChannel reports whether Reddit marks the room as a subreddit chat channel: a com.reddit.* state
// event naming a subreddit or channel, or a com.reddit.chat.type whose type is one
// (chat-networks.md "Conversations", [unverified]).
func isChannel(state mautrix.RoomStateMap) bool {
	for typ, byKey := range state {
		t := strings.ToLower(typ.Type)
		if !strings.HasPrefix(t, "com.reddit.") {
			continue
		}
		if strings.Contains(t, "subreddit") || strings.Contains(t, "channel") {
			return true
		}
		if t != "com.reddit.chat.type" {
			continue
		}
		for _, evt := range byKey {
			if evt == nil {
				continue
			}
			raw := evt.Content.Raw
			if raw == nil {
				_ = evt.Content.ParseRaw(evt.Type)
				raw = evt.Content.Raw
			}
			for _, key := range []string{"type", "chat_type"} {
				v, _ := raw[key].(string)
				v = strings.ToLower(v)
				if strings.Contains(v, "channel") || strings.Contains(v, "subreddit") || strings.Contains(v, "community") {
					return true
				}
			}
		}
	}
	return false
}
