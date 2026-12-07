//go:build goolm

package matrix

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"most/core/localmx"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/bridgev2/status"
	"maunium.net/go/mautrix/crypto/cryptohelper"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"
)

// MatrixClient is one logged-in Matrix account.
type MatrixClient struct {
	mc    *MatrixConnector
	login *bridgev2.UserLogin
	log   zerolog.Logger
	cli   *mautrix.Client

	// mu guards the login metadata.
	mu sync.Mutex

	runMu  sync.Mutex
	cancel context.CancelFunc
	done   chan struct{}

	// pollMu guards pollCancel, the cancel of the waiting /sync; kicked asks the next sync not to wait.
	pollMu     sync.Mutex
	pollCancel context.CancelFunc
	kicked     atomic.Bool
	// syncs and syncErrs count finished syncs, for the wake check.
	syncs    atomic.Uint64
	syncErrs atomic.Uint64

	// cryptoMu guards the crypto helper, made once per client.
	cryptoMu sync.Mutex
	helper   *cryptohelper.CryptoHelper
	e2ee     e2eeState

	// typing is who was typing in each room at the last sync (sync goroutine only).
	typing map[id.RoomID]map[id.UserID]bool
	// members marks rooms whose full member list was fetched this run, for encryption.
	membersMu sync.Mutex
	members   map[id.RoomID]bool
	// beacons are the live locations (MSC3489) seen this run.
	beacons beaconState
	// calls follows the calls of the live sync (matrix.md "Calls").
	calls callTracker
}

var (
	_ bridgev2.NetworkAPI                    = (*MatrixClient)(nil)
	_ bridgev2.EditHandlingNetworkAPI        = (*MatrixClient)(nil)
	_ bridgev2.ReactionHandlingNetworkAPI    = (*MatrixClient)(nil)
	_ bridgev2.RedactionHandlingNetworkAPI   = (*MatrixClient)(nil)
	_ bridgev2.ReadReceiptHandlingNetworkAPI = (*MatrixClient)(nil)
	_ bridgev2.TypingHandlingNetworkAPI      = (*MatrixClient)(nil)
	_ bridgev2.BackfillingNetworkAPI         = (*MatrixClient)(nil)
)

func newClient(mc *MatrixConnector, login *bridgev2.UserLogin) *MatrixClient {
	c := &MatrixClient{
		mc: mc, login: login, log: login.Log.With().Str("component", "matrix").Logger(),
		typing: map[id.RoomID]map[id.UserID]bool{}, members: map[id.RoomID]bool{},
	}
	c.e2ee.init()
	meta := c.meta()
	if meta.AccessToken != "" && meta.HomeserverURL != "" {
		if cli, err := mc.newMatrixClient(meta.HomeserverURL, meta.UserID, meta.AccessToken); err == nil {
			cli.DeviceID = meta.DeviceID
			cli.Log = c.log
			c.cli = cli
		}
	}
	return c
}

func (c *MatrixClient) meta() *UserLoginMetadata {
	m, _ := c.login.Metadata.(*UserLoginMetadata)
	if m == nil {
		m = &UserLoginMetadata{}
		c.login.Metadata = m
	}
	return m
}

func (c *MatrixClient) client() *mautrix.Client { return c.cli }

// ownID is the account's Matrix user ID.
func (c *MatrixClient) ownID() id.UserID {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.meta().UserID
}

func (c *MatrixClient) Connect(ctx context.Context) {
	if c.cli == nil {
		c.login.BridgeState.Send(status.BridgeState{StateEvent: status.StateBadCredentials, Error: "matrix-no-session", Message: "Log in to Matrix again"})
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

func (c *MatrixClient) Disconnect() {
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

func (c *MatrixClient) running() bool {
	c.runMu.Lock()
	defer c.runMu.Unlock()
	return c.cancel != nil
}

func (c *MatrixClient) IsLoggedIn() bool { return c.cli != nil }

// LogoutRemote never logs the device out (matrix.md "Safety"): removing the account only stops the
// client, and the device stays in the account's session list.
func (c *MatrixClient) LogoutRemote(ctx context.Context) { c.Disconnect() }

func (c *MatrixClient) IsThisUser(ctx context.Context, userID networkid.UserID) bool {
	return userID == GhostID(c.ownID())
}

func (c *MatrixClient) GetCapabilities(ctx context.Context, portal *bridgev2.Portal) *event.RoomFeatures {
	all := map[string]event.CapabilitySupportLevel{"*/*": event.CapLevelFullySupported}
	return &event.RoomFeatures{
		ID: "io.most.matrix.v1",
		File: event.FileFeatureMap{
			event.MsgImage: {MimeTypes: all, MaxSize: maxMedia, Caption: event.CapLevelFullySupported},
			event.MsgVideo: {MimeTypes: all, MaxSize: maxMedia, Caption: event.CapLevelFullySupported},
			event.MsgAudio: {MimeTypes: all, MaxSize: maxMedia},
			event.MsgFile:  {MimeTypes: all, MaxSize: maxMedia, Caption: event.CapLevelFullySupported},
		},
		Formatting: event.FormattingFeatureMap{
			event.FmtBold: event.CapLevelFullySupported, event.FmtItalic: event.CapLevelFullySupported,
			event.FmtStrikethrough: event.CapLevelFullySupported, event.FmtInlineCode: event.CapLevelFullySupported,
			event.FmtCodeBlock: event.CapLevelFullySupported, event.FmtInlineLink: event.CapLevelFullySupported,
		},
		Reply:               event.CapLevelFullySupported,
		Edit:                event.CapLevelFullySupported,
		Reaction:            event.CapLevelFullySupported,
		Delete:              event.CapLevelFullySupported,
		ReadReceipts:        true,
		TypingNotifications: true,
		LocationMessage:     event.CapLevelFullySupported,
	}
}

// maxMedia caps media downloaded from or sent to the homeserver.
const maxMedia = 100 << 20

// errSessionEnded means the homeserver no longer accepts the access token: the user must log in
// again.
var errSessionEnded = errors.New("the homeserver signed this device out; log in again")

// run keeps the long-poll sync going until the client is disconnected or the session ends.
func (c *MatrixClient) run(ctx context.Context, done chan struct{}) {
	defer close(done)
	defer c.stopCrypto()
	backoff := 2 * time.Second
	connected := false
	for ctx.Err() == nil {
		err := c.ensureCrypto(ctx)
		if err == nil {
			err = c.syncOnce(ctx)
		}
		if errors.Is(err, mautrix.MUnknownToken) {
			err = errSessionEnded
		}
		switch {
		case ctx.Err() != nil:
			return
		case errors.Is(err, errSessionEnded):
			c.syncErrs.Add(1)
			c.log.Warn().Err(err).Msg("The homeserver rejected the access token")
			c.login.BridgeState.Send(status.BridgeState{StateEvent: status.StateBadCredentials, Error: "matrix-session-ended", Message: "Log in to Matrix again"})
			c.runMu.Lock()
			c.cancel = nil
			c.runMu.Unlock()
			return
		case err != nil:
			c.syncErrs.Add(1)
			c.log.Warn().Err(err).Dur("retry_in", backoff).Msg("Matrix sync failed")
			connected = false
			c.login.BridgeState.Send(status.BridgeState{StateEvent: status.StateTransientDisconnect, Error: "matrix-sync-failed", Message: err.Error()})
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

// syncFilter asks for lazy-loaded members, m.presence, and the m.direct and m.push_rules account
// data. Rooms' own account data (tags, unread marks) is not filtered.
const syncFilter = `{"room":{"timeline":{"limit":20},"state":{"lazy_load_members":true}},"presence":{"types":["m.presence"]},"account_data":{"types":["m.direct","m.push_rules"]}}`

// errSpace refuses a portal for a space, which is not a chat.
var errSpace = errors.New("the room is a space, not a chat")

// errKicked marks a long-poll the wake check interrupted.
var errKicked = errors.New("sync interrupted by a wake check")

func (c *MatrixClient) syncOnce(ctx context.Context) error {
	c.mu.Lock()
	since := c.meta().NextBatch
	c.mu.Unlock()
	timeout := c.mc.SyncTimeout
	if since == "" || c.kicked.Swap(false) {
		timeout = 0
	}
	// A wake check or a disconnect cancels the long-poll on purpose; mautrix would log each as a
	// warning, so the request logs only errors. A failed sync is still logged by run.
	quiet := zerolog.Ctx(ctx).Level(zerolog.ErrorLevel)
	pollCtx, cancel := context.WithCancelCause(quiet.WithContext(ctx))
	c.pollMu.Lock()
	c.pollCancel = func() { cancel(errKicked) }
	c.pollMu.Unlock()
	defer func() {
		c.pollMu.Lock()
		c.pollCancel = nil
		c.pollMu.Unlock()
		cancel(nil)
	}()
	resp, err := c.cli.FullSyncRequest(pollCtx, mautrix.ReqSync{
		Since:       since,
		Timeout:     int(timeout / time.Millisecond),
		FilterID:    syncFilter,
		SetPresence: event.PresenceOffline,
	})
	if err != nil {
		if errors.Is(context.Cause(pollCtx), errKicked) && ctx.Err() == nil {
			return nil
		}
		return err
	}
	c.handleSync(ctx, resp, since)
	if resp.NextBatch != "" && resp.NextBatch != since {
		c.mu.Lock()
		c.meta().NextBatch = resp.NextBatch
		c.mu.Unlock()
		if err = c.login.Save(ctx); err != nil {
			c.log.Warn().Err(err).Msg("Failed to save the sync position")
		}
	}
	c.syncs.Add(1)
	return nil
}

// kick interrupts the waiting long-poll, so the next sync starts at once and does not wait.
func (c *MatrixClient) kick() {
	c.kicked.Store(true)
	c.pollMu.Lock()
	defer c.pollMu.Unlock()
	if c.pollCancel != nil {
		c.pollCancel()
	}
}

// Wake is the wake check (matrix.md "Sync and battery"): it interrupts the waiting long-poll and
// reports whether the next sync was answered before ctx ends.
func (c *MatrixClient) Wake(ctx context.Context) (checked, unanswered bool) {
	if !c.running() {
		return false, false
	}
	syncs, errs := c.syncs.Load(), c.syncErrs.Load()
	c.kick()
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return true, true
		case <-tick.C:
			if c.syncs.Load() > syncs {
				return true, false
			}
			if c.syncErrs.Load() > errs {
				return true, true
			}
		}
	}
}

// Reset is the soft reset after an unanswered wake check: one more interrupted long-poll.
func (c *MatrixClient) Reset() bool {
	if !c.running() {
		return false
	}
	c.kick()
	return true
}

// portalKey is the portal of a room for this login.
func (c *MatrixClient) portalKey(roomID id.RoomID) networkid.PortalKey {
	return networkid.PortalKey{ID: networkid.PortalID(roomID), Receiver: c.login.ID}
}

// sender names who sent an event.
func (c *MatrixClient) sender(userID id.UserID) bridgev2.EventSender {
	s := bridgev2.EventSender{Sender: GhostID(userID)}
	if userID == c.ownID() {
		s.IsFromMe = true
		s.SenderLogin = c.login.ID
	}
	return s
}

// parse fills an event's parsed content, keeping unknown types raw.
func parse(evt *event.Event) {
	if evt == nil || evt.Content.Parsed != nil {
		return
	}
	_ = evt.Content.ParseRaw(evt.Type)
}

// GetUserInfo reads a user's display name and avatar.
func (c *MatrixClient) GetUserInfo(ctx context.Context, ghost *bridgev2.Ghost) (*bridgev2.UserInfo, error) {
	p, err := c.cli.GetProfile(ctx, id.UserID(ghost.ID))
	if err != nil {
		return nil, err
	}
	return c.userInfo(id.UserID(ghost.ID), p.DisplayName, p.AvatarURL.CUString()), nil
}

// userInfo builds a ghost's profile from a display name and an avatar URI.
func (c *MatrixClient) userInfo(userID id.UserID, displayName string, avatar id.ContentURIString) *bridgev2.UserInfo {
	name := strings.TrimSpace(displayName)
	if name == "" {
		name = userID.Localpart()
	}
	if name == "" {
		name = string(userID)
	}
	info := &bridgev2.UserInfo{Name: &name, Identifiers: []string{"matrix:" + string(userID)}}
	if uri, err := avatar.Parse(); err == nil && uri.IsValid() {
		info.Avatar = &bridgev2.Avatar{
			ID:  networkid.AvatarID(avatar),
			Get: func(ctx context.Context) ([]byte, error) { return c.download(ctx, uri, nil) },
		}
	}
	return info
}

// GetChatInfo reads a room's full state: its members, name and kind (matrix.md "Conversations").
func (c *MatrixClient) GetChatInfo(ctx context.Context, portal *bridgev2.Portal) (*bridgev2.ChatInfo, error) {
	roomID := id.RoomID(portal.ID)
	state, err := c.cli.State(ctx, roomID)
	if err != nil {
		return nil, err
	}
	if create := state[event.StateCreate][""]; create != nil && isSpace([]*event.Event{create}) {
		return nil, errSpace
	}
	// State also refreshed the full member list in the state store, which encryption needs.
	c.membersMu.Lock()
	c.members[roomID] = true
	c.membersMu.Unlock()
	info := c.chatInfo(roomID, state, portal.MXID == "")
	if info.Type != nil && *info.Type == database.RoomTypeDefault {
		c.saveGroupRosterProof(ctx, roomID, completeMatrixPeers(state[event.StateMember], c.ownID()))
	}
	return info, nil
}

func (c *MatrixClient) saveGroupRosterProof(ctx context.Context, roomID id.RoomID, peers []string) {
	local, ok := c.login.Bridge.Matrix.(*localmx.Connector)
	if ok {
		if err := local.SetGroupRosterProof(ctx, "matrix", c.portalKey(roomID), peers); err != nil {
			c.log.Err(err).Msg("Could not store Matrix group roster evidence")
		}
	}
}

func completeMatrixPeers(members map[string]*event.Event, owner id.UserID) []string {
	if owner == "" || len(members) > localmx.GroupRosterProofLimit+1 {
		return nil
	}
	var peers []string
	joined := false
	for key, evt := range members {
		if evt == nil {
			return nil
		}
		parse(evt)
		member, ok := evt.Content.Parsed.(*event.MemberEventContent)
		if !ok || member == nil {
			return nil
		}
		userID := id.UserID(key)
		if _, _, err := userID.Parse(); err != nil {
			return nil
		}
		switch member.Membership {
		case event.MembershipJoin:
			if userID == owner {
				joined = true
			} else {
				peers = append(peers, string(userID))
			}
		case event.MembershipInvite, event.MembershipLeave, event.MembershipBan, event.MembershipKnock:
		default:
			return nil
		}
	}
	if !joined {
		return nil
	}
	return peers
}

// chatInfo builds a portal's info from the room's full state; isNew marks a portal being created,
// whose large groups start muted.
func (c *MatrixClient) chatInfo(roomID id.RoomID, state mautrix.RoomStateMap, isNew bool) *bridgev2.ChatInfo {
	own := c.ownID()
	members := bridgev2.ChatMemberMap{}
	var others []string
	var other id.UserID
	joined := 0
	for key, evt := range state[event.StateMember] {
		parse(evt)
		m := evt.Content.AsMember()
		if m.Membership != event.MembershipJoin && m.Membership != event.MembershipInvite {
			continue
		}
		if m.Membership == event.MembershipJoin {
			joined++
		}
		userID := id.UserID(key)
		info := c.userInfo(userID, m.Displayname, m.AvatarURL)
		members.Set(bridgev2.ChatMember{EventSender: c.sender(userID), Membership: m.Membership, UserInfo: info})
		if userID != own {
			others = append(others, *info.Name)
			other = userID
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
	if evt := state[event.StateTopic][""]; evt != nil {
		parse(evt)
		if topic := strings.TrimSpace(evt.Content.AsTopic().Topic); topic != "" {
			info.Topic = &topic
		}
	}
	if evt := state[event.StateRoomAvatar][""]; evt != nil {
		parse(evt)
		if url := evt.Content.AsRoomAvatar().URL; url != "" {
			if uri, err := url.Parse(); err == nil && uri.IsValid() {
				info.Avatar = &bridgev2.Avatar{ID: networkid.AvatarID(url), Get: func(ctx context.Context) ([]byte, error) { return c.download(ctx, uri, nil) }}
			}
		}
	}
	c.mu.Lock()
	directWith, direct := c.meta().Direct[roomID]
	c.mu.Unlock()
	if direct && directWith != "" && directWith != own {
		other = directWith
	}
	if (direct || (len(members) == 2 && name == "")) && other != "" {
		dm := database.RoomTypeDM
		info.Type = &dm
		info.Members.OtherUserID = GhostID(other)
		return info
	}
	group := database.RoomTypeDefault
	info.Type = &group
	if name == "" {
		if evt := state[event.StateCanonicalAlias][""]; evt != nil {
			parse(evt)
			name = string(evt.Content.AsCanonicalAlias().Alias)
		}
	}
	if name == "" {
		sortNames(others)
		name = strings.Join(others, ", ")
	}
	if name != "" {
		info.Name = &name
	}
	if isNew && c.mc.MuteLargeRooms && joined > LargeRoom {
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

// isSpace reports whether a room is a space, which is not a chat.
func isSpace(state []*event.Event) bool {
	for _, evt := range state {
		if evt != nil && evt.Type.Type == event.StateCreate.Type && evt.StateKey != nil && *evt.StateKey == "" {
			parse(evt)
			if cc, ok := evt.Content.Parsed.(*event.CreateEventContent); ok && cc.Type == event.RoomTypeSpace {
				return true
			}
		}
	}
	return false
}
