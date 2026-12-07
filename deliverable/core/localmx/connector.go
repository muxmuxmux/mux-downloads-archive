// Package localmx is most's implementation of bridgev2's Matrix side (MatrixConnector + MatrixAPI).
//
// There is no homeserver: portals become conversations, ghosts become identities and message events
// become items in the local store. User actions go back to a connector through
// Bridge.QueueMatrixEvent (see the api package).
//
// Rule: never call back into bridgev2 from these methods; bridgev2 may hold its own locks while
// calling us.
package localmx

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/bridgev2/status"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"most/core/people"
	"most/core/store"
)

// Sink receives store changes so the api package can push events to the UI.
type Sink interface {
	ItemAdded(ctx context.Context, it *store.Item, notify bool)
	ItemChanged(ctx context.Context, conversationID int64, nativeID string)
	GroupSeenChanged(ctx context.Context, conversationID int64)
	ConversationChanged(ctx context.Context, conversationID int64)
	BridgeState(ctx context.Context, bridgeID string, state *status.BridgeState)
	// Typing reports someone typing in a conversation; it is never stored.
	Typing(ctx context.Context, t Typing)
}

// Typing is one typing notification from a contact. Typing is false when they stopped.
type Typing struct {
	ConversationID int64
	IdentityID     int64
	Typing         bool
	Recording      bool
	Timeout        time.Duration
}

// NopSink ignores every change.
type NopSink struct{}

func (NopSink) ItemAdded(context.Context, *store.Item, bool)             {}
func (NopSink) ItemChanged(context.Context, int64, string)               {}
func (NopSink) GroupSeenChanged(context.Context, int64)                  {}
func (NopSink) ConversationChanged(context.Context, int64)               {}
func (NopSink) BridgeState(context.Context, string, *status.BridgeState) {}
func (NopSink) Typing(context.Context, Typing)                           {}

// notifyWindow: live messages older than this (offline catch-up of long ago) don't raise notifications.
const notifyWindow = time.Hour

// Connector is one bridge's view of "the Matrix server".
type Connector struct {
	Bridge   *bridgev2.Bridge
	BridgeID string
	Network  string
	Store    *store.Store
	Blobs    *Blobs
	Sink     Sink
	Log      zerolog.Logger
	// StartMuted, when set, reports from a new room's m.bridge info whether its conversation starts
	// muted on this device (chat-networks.md "Discord"). It never reaches the network.
	StartMuted func(info *event.BridgeEventContent) bool
	// RequestChanged, when set, is told when a conversation becomes or stops being a pending message
	// request (requests.md). ConversationChanged follows as usual.
	RequestChanged func(ctx context.Context, conversationID int64, request bool)
	// PostConfirmed is notified after the first provider confirmation of a locally queued post.
	PostConfirmed func(conversationID int64, nativeID string)
	// InvitesAsRequests makes a room the user is only invited to a pending request until the user
	// joins it, such as a Google Chat space invitation (requests.md). AnswerInviteEvent answers it.
	InvitesAsRequests bool
	// StoriesChanged announces private story updates without a chat or notification event.
	StoriesChanged func()
	// CanKeepRevokedContent checks bridge-native metadata for protected content.
	CanKeepRevokedContent func(metadata any) bool

	bot *Intent
	// router is the HTTP mux of MatrixConnectorWithServer. Nothing serves it: there is no
	// homeserver to reach the bridge.
	router *http.ServeMux
}

var (
	_ bridgev2.MatrixConnector                       = (*Connector)(nil)
	_ bridgev2.MatrixConnectorWithArbitraryRoomState = (*Connector)(nil)
	_ bridgev2.MatrixConnectorWithServer             = (*Connector)(nil)
)

// New creates the connector for one bridge. network is the most_account network name.
func New(bridgeID, network string, st *store.Store, blobs *Blobs, sink Sink, log zerolog.Logger) *Connector {
	if sink == nil {
		sink = NopSink{}
	}
	c := &Connector{BridgeID: bridgeID, Network: network, Store: st, Blobs: blobs, Sink: sink,
		Log: log.With().Str("component", "localmx").Logger()}
	c.bot = &Intent{c: c, mxid: BotMXID(bridgeID), kind: intentBot}
	c.router = http.NewServeMux()
	return c
}

func (c *Connector) Init(br *bridgev2.Bridge)        { c.Bridge = br }
func (c *Connector) Start(ctx context.Context) error { return nil }
func (c *Connector) PreStop()                        {}
func (c *Connector) Stop()                           {}
func (c *Connector) ServerName() string              { return ServerName }

// GetPublicAddress reports no public address, so a connector builds no direct-media or webhook
// URLs. LINE's connector refuses to start without the interface but uses neither method
// (chat-networks.md "LINE").
func (c *Connector) GetPublicAddress() string { return "" }

// GetRouter returns a mux that no listener serves: routes a connector adds are never reached.
func (c *Connector) GetRouter() *http.ServeMux { return c.router }

func (c *Connector) GetCapabilities() *bridgev2.MatrixCapabilities {
	// BatchSending must be true, otherwise bridgev2 skips history backfill.
	return &bridgev2.MatrixCapabilities{AutoJoinInvites: true, BatchSending: true, ExtraProfileMeta: true}
}

func (c *Connector) ParseGhostMXID(userID id.UserID) (networkid.UserID, bool) {
	return ParseGhostMXID(c.BridgeID, userID)
}

func (c *Connector) FormatGhostMXID(userID networkid.UserID) id.UserID {
	return GhostMXID(c.BridgeID, userID)
}

func (c *Connector) GhostIntent(userID networkid.UserID) bridgev2.MatrixAPI {
	return &Intent{c: c, mxid: GhostMXID(c.BridgeID, userID), ghost: userID, kind: intentGhost}
}

func (c *Connector) BotIntent() bridgev2.MatrixAPI { return c.bot }

// NewUserIntent is the owner's double puppet: messages the user sends from their phone are stored as
// from_me instead of as their own ghost.
func (c *Connector) NewUserIntent(ctx context.Context, userID id.UserID, accessToken string) (bridgev2.MatrixAPI, string, error) {
	if userID != OwnerMXID {
		return nil, "", fmt.Errorf("only the device owner can be puppeted, not %s", userID)
	}
	return &Intent{c: c, mxid: OwnerMXID, kind: intentOwner}, accessToken, nil
}

func (c *Connector) SendBridgeStatus(ctx context.Context, state *status.BridgeState) error {
	c.Log.Info().Str("state", string(state.StateEvent)).Str("error", string(state.Error)).
		Str("remote_id", string(state.RemoteID)).Str("message", state.Message).Msg("Bridge state")
	c.Sink.BridgeState(ctx, c.BridgeID, state)
	return nil
}

// SendMessageStatus records delivery of a message the user sent from most.
func (c *Connector) SendMessageStatus(ctx context.Context, st *bridgev2.MessageStatus, evt *bridgev2.MessageStatusEventInfo) {
	if evt == nil || evt.SourceEventID == "" {
		return
	}
	var statusText, errText string
	chatSend := c.Store.IsChatSend(ctx, string(evt.SourceEventID))
	switch st.Status {
	case event.MessageStatusSuccess:
		statusText = "sent"
		if len(st.DeliveredTo) > 0 {
			statusText = "delivered"
		}
	case event.MessageStatusPending:
		statusText = "pending"
	case event.MessageStatusRetriable:
		statusText = "retrying"
		if chatSend {
			// Bridge v2 uses this status for completed calls that returned a retryable error.
			// It describes a retry opportunity, not a retry already scheduled.
			statusText = "uncertain"
			if st.IsCertain {
				statusText = "failed"
			}
		}
	default:
		statusText = "failed"
		if !st.IsCertain && (c.Store.IsBlastAttempt(ctx, string(evt.SourceEventID)) || chatSend) {
			statusText = "uncertain"
		}
	}
	if statusText != "sent" && statusText != "delivered" {
		errText = st.Message
		if errText == "" && st.InternalError != nil {
			errText = st.InternalError.Error()
		}
	}
	if statusText == "sent" || statusText == "delivered" {
		// An outbound relation only reaches this path after the provider confirmed it.
		switch c.Network {
		case "whatsapp", "signal", "telegram":
			ctx = store.WithMessageDeletion(ctx, c.BridgeID, true, false, c.deletionMediaExists)
		}
	}
	convID, post, err := c.Store.SetItemSendStatusWithPost(ctx, string(evt.SourceEventID), statusText, errText)
	if err != nil {
		c.Log.Err(err).Msg("Failed to save message status")
		return
	}
	if convID != 0 {
		c.Sink.ItemChanged(ctx, convID, string(evt.SourceEventID))
		if post && c.PostConfirmed != nil {
			c.PostConfirmed(convID, string(evt.SourceEventID))
		}
	}
}

// Direct media (files left on the network until opened) is not enabled; these exist for the interface.
func (c *Connector) GenerateContentURI(ctx context.Context, mediaID networkid.MediaID) (id.ContentURIString, error) {
	return id.ContentURI{Homeserver: ServerName, FileID: "direct." + c.BridgeID + "." + b64.EncodeToString(mediaID)}.CUString(), nil
}

func (c *Connector) ParseContentURI(ctx context.Context, uri id.ContentURIString) (networkid.MediaID, error) {
	parsed, err := uri.Parse()
	if err != nil {
		return nil, err
	}
	prefix := "direct." + c.BridgeID + "."
	if parsed.Homeserver != ServerName || !strings.HasPrefix(parsed.FileID, prefix) {
		return nil, fmt.Errorf("%s is not direct media of %s", uri, c.BridgeID)
	}
	return b64.DecodeString(strings.TrimPrefix(parsed.FileID, prefix))
}

func (c *Connector) GetStateEvent(ctx context.Context, roomID id.RoomID, evtType event.Type, stateKey string) (*event.Event, error) {
	st, err := c.Store.GetState(ctx, string(roomID), evtType.Type, stateKey)
	if err != nil || st == nil {
		return nil, err
	}
	evt := &event.Event{
		RoomID: roomID, Type: evtType, StateKey: &st.StateKey, Sender: id.UserID(st.Sender), Timestamp: st.TS,
		Content: event.Content{VeryRaw: st.Content},
	}
	evt.Type.Class = event.StateEventType
	if err = evt.Content.ParseRaw(evt.Type); err != nil && !strings.Contains(err.Error(), "unsupported") {
		c.Log.Debug().Err(err).Str("type", evtType.Type).Msg("Failed to parse stored state")
	}
	return evt, nil
}

func (c *Connector) GetPowerLevels(ctx context.Context, roomID id.RoomID) (*event.PowerLevelsEventContent, error) {
	st, err := c.Store.GetState(ctx, string(roomID), event.StatePowerLevels.Type, "")
	if err != nil || st == nil {
		return nil, err
	}
	var pl event.PowerLevelsEventContent
	if err = json.Unmarshal(st.Content, &pl); err != nil {
		return nil, err
	}
	return &pl, nil
}

func (c *Connector) GetMembers(ctx context.Context, roomID id.RoomID) (map[id.UserID]*event.MemberEventContent, error) {
	states, err := c.Store.StatesOfType(ctx, string(roomID), event.StateMember.Type)
	if err != nil {
		return nil, err
	}
	out := make(map[id.UserID]*event.MemberEventContent, len(states))
	for _, st := range states {
		var m event.MemberEventContent
		if json.Unmarshal(st.Content, &m) == nil {
			out[id.UserID(st.StateKey)] = &m
		}
	}
	return out, nil
}

func (c *Connector) GetMemberInfo(ctx context.Context, roomID id.RoomID, userID id.UserID) (*event.MemberEventContent, error) {
	st, err := c.Store.GetState(ctx, string(roomID), event.StateMember.Type, userID.String())
	if err != nil {
		return nil, err
	} else if st == nil {
		// Connectors read Membership without a nil check (deleting a WhatsApp or Messenger group).
		// The owner is in every room it has; anyone else unknown is not.
		if userID == OwnerMXID {
			return &event.MemberEventContent{Membership: event.MembershipJoin}, nil
		}
		return &event.MemberEventContent{Membership: event.MembershipLeave}, nil
	}
	var m event.MemberEventContent
	if err = json.Unmarshal(st.Content, &m); err != nil {
		return nil, err
	}
	return &m, nil
}

// BatchSend stores backfilled history (and forward batches) in one go.
//
// Notifications follow one policy whatever the path (chat-networks.md "Notifications"): a message
// notifies when it is unread (the batch does not mark the chat read), not history from before the
// conversation's oldest message (backward backfill), and younger than notifyWindow. A message
// already stored is never stored again, so it never notifies twice. bridgev2 sends the first
// messages of a new chat, and the catch-up after a reconnect, as non-forward batches without
// SendNotification and then drops the live copy as a duplicate, so the flags alone would lose them.
func (c *Connector) BatchSend(ctx context.Context, roomID id.RoomID, req *mautrix.ReqBeeperBatchSend, extras []*bridgev2.MatrixSendExtra) (*mautrix.RespBeeperBatchSend, error) {
	ids := make([]id.EventID, len(req.Events))
	var oldestTS int64
	if convID, _, err := c.Store.ConversationIDByNativeID(ctx, string(roomID)); err == nil && convID != 0 {
		oldestTS, _ = c.Store.OldestItemTS(ctx, convID)
	}
	quietHistory, _ := ctx.Value(olderHistoryKey{}).(bool)
	unread := req.MarkReadBy == "" && !quietHistory
	for i, evt := range req.Events {
		if evt.ID == "" {
			evt.ID = RandomEventID()
		}
		evt.RoomID = roomID
		if evt.Timestamp == 0 {
			evt.Timestamp = time.Now().UnixMilli()
		}
		ids[i] = evt.ID
		isNew := oldestTS == 0 || evt.Timestamp >= oldestTS
		recent := time.Since(time.UnixMilli(evt.Timestamp)) < notifyWindow
		notify := unread && isNew && recent
		bumpUnread := unread && isNew && (req.Forward || recent)
		if _, err := c.saveEvent(ctx, evt, notify, bumpUnread, false); err != nil {
			return nil, err
		}
	}
	if !quietHistory && !c.isStoryRoom(roomID) && req.MarkReadBy != "" {
		if convID, _, err := c.Store.ConversationIDByNativeID(ctx, string(roomID)); err == nil && convID != 0 {
			_ = c.Store.MarkConversationRead(ctx, convID)
			c.Sink.ConversationChanged(ctx, convID)
		}
	}
	if !c.isStoryRoom(roomID) {
		c.Log.Debug().Stringer("room_id", roomID).Int("events", len(ids)).Bool("forward", req.Forward).Msg("Saved batch")
	}
	return &mautrix.RespBeeperBatchSend{EventIDs: ids}, nil
}

func (c *Connector) GenerateDeterministicRoomID(key networkid.PortalKey) id.RoomID {
	return RoomIDFor(c.BridgeID, key)
}

func (c *Connector) GenerateDeterministicEventID(roomID id.RoomID, key networkid.PortalKey, messageID networkid.MessageID, partID networkid.PartID) id.EventID {
	return DeterministicEventID(roomID, key, messageID, partID)
}

func (c *Connector) GenerateReactionEventID(roomID id.RoomID, targetMessage *database.Message, sender networkid.UserID, emojiID networkid.EmojiID) id.EventID {
	return RandomEventID()
}

// ---- store mapping ----

// conversationFor finds or creates the conversation of a portal room. Rooms that are not portals of
// this bridge (management rooms, spaces) have none.
func (c *Connector) conversationFor(ctx context.Context, roomID id.RoomID, kind string) (int64, string, error) {
	convID, accountID, err := c.Store.ConversationIDByNativeID(ctx, string(roomID))
	if err != nil || convID != 0 {
		return convID, accountID, err
	}
	bridgeID, key, ok := ParseRoomID(roomID)
	if !ok || bridgeID != c.BridgeID {
		return 0, "", nil
	}
	if c.isStoryRoom(roomID) {
		kind = store.KindStoryFeed
	} else if kind == "" {
		kind = "group"
	}
	accountID = AccountID(c.BridgeID, c.portalReceiver(ctx, key))
	convID, _, err = c.Store.EnsureConversation(ctx, string(roomID), accountID, kind)
	return convID, accountID, err
}

// portalReceiver is the login a portal's conversation belongs to. A bridge without split portals
// keys shared rooms without a receiver, such as Google Chat's spaces (chat-networks.md "Google
// Chat"); such a room belongs to the first of the logins in it, or else of the owner's logins, by ID.
func (c *Connector) portalReceiver(ctx context.Context, key networkid.PortalKey) networkid.UserLoginID {
	if key.Receiver != "" || c.Bridge == nil {
		return key.Receiver
	}
	var ids []networkid.UserLoginID
	if logins, err := c.Bridge.GetUserLoginsInPortal(ctx, key); err == nil {
		for _, l := range logins {
			ids = append(ids, l.ID)
		}
	}
	if len(ids) == 0 {
		if user, err := c.Bridge.GetUserByMXID(ctx, OwnerMXID); err == nil && user != nil {
			ids = user.GetUserLoginIDs()
		}
	}
	return FirstLoginID(ids)
}

// FirstLoginID is the smallest of ids, or "" for none.
func FirstLoginID(ids []networkid.UserLoginID) networkid.UserLoginID {
	var first networkid.UserLoginID
	for _, id := range ids {
		if id != "" && (first == "" || id < first) {
			first = id
		}
	}
	return first
}

// LoginOfAccount is the login ID of a most_account ID of this bridge (AccountID), or "".
func LoginOfAccount(bridgeID, accountID string) networkid.UserLoginID {
	if rest, ok := strings.CutPrefix(accountID, bridgeID+":"); ok {
		return networkid.UserLoginID(rest)
	}
	return ""
}

// senderIdentity maps a Matrix sender to an identity; the owner and the bridge bot have none.
func (c *Connector) senderIdentity(ctx context.Context, sender id.UserID) (*int64, bool, error) {
	if sender == OwnerMXID {
		return nil, true, nil
	}
	userID, ok := c.ParseGhostMXID(sender)
	if !ok {
		return nil, false, nil
	}
	identityID, err := c.ensureIdentity(ctx, userID)
	if err != nil {
		return nil, false, err
	}
	return &identityID, false, nil
}

func (c *Connector) ensureIdentity(ctx context.Context, userID networkid.UserID) (int64, error) {
	identityID, created, err := c.Store.EnsureIdentity(ctx, c.Network, string(userID), string(GhostMXID(c.BridgeID, userID)))
	if err != nil {
		return 0, err
	}
	if created {
		for _, key := range people.KeysFromNativeID(c.Network, string(userID)) {
			if err = c.Store.AddIdentityKey(ctx, identityID, key[0], key[1]); err != nil {
				return 0, err
			}
		}
		if _, err = people.Resolve(ctx, c.Store, identityID); err != nil {
			return 0, err
		}
	}
	return identityID, nil
}

// saveEvent stores one timeline event as an item. It reports whether the item is new.
func (c *Connector) saveEvent(ctx context.Context, evt *event.Event, notify, bumpUnread, freshReaction bool) (bool, error) {
	raw, err := json.Marshal(&evt.Content)
	if err != nil {
		return false, fmt.Errorf("marshal content: %w", err)
	}
	mapped, ok := MapEvent(evt.Type.Type, raw, string(evt.Redacts))
	if !ok {
		return false, nil
	}
	if c.isStoryRoom(evt.RoomID) {
		return c.saveStoryEvent(ctx, evt, raw, mapped)
	}
	convID, accountID, err := c.conversationFor(ctx, evt.RoomID, "")
	if err != nil || convID == 0 {
		return false, err
	}
	senderID, fromMe, err := c.senderIdentity(ctx, evt.Sender)
	if err != nil {
		return false, err
	}
	if senderID != nil {
		_ = c.Store.AddConversationIdentity(ctx, convID, *senderID)
	}
	if mapped.RelationType == "edit" {
		if resolved, err := c.resolvePending(ctx, evt, convID, mapped.RelatesTo, NewContentOf(raw), notify, bumpUnread); err != nil || resolved {
			return resolved, err
		}
	}
	it := &store.Item{
		AccountID: accountID, ConversationID: convID, Kind: mapped.Kind, NativeID: string(evt.ID),
		EventType: evt.Type.Type, SenderIdentityID: senderID, FromMe: fromMe, TS: evt.Timestamp,
		Summary: mapped.Summary, Payload: raw, RelatesTo: mapped.RelatesTo, RelationType: mapped.RelationType,
	}
	if mapped.Kind == "call" {
		info := CallInfoOf(evt.Type.Type, raw)
		it.Payload = WithCallFields(raw, info)
		if fromMe {
			it.Payload, it.Summary = OwnCall(it.Payload, info, it.Summary)
		}
	}
	if hash := blobHash(mapped.MediaURL); hash != "" {
		it.BlobRef = hash
	}
	var inserted bool
	var reactionLine string
	if quietHistory, _ := ctx.Value(olderHistoryKey{}).(bool); quietHistory {
		inserted, err = c.Store.InsertHistoricalItem(ctx, it)
	} else if freshReaction && mapped.RelationType == "reaction" {
		inserted, reactionLine, err = c.Store.InsertLiveReaction(ctx, it)
	} else {
		inserted, err = c.Store.InsertItem(ctx, it, bumpUnread && mapped.RelationType == "")
	}
	if err != nil || !inserted {
		return false, err
	}
	if mapped.RelationType != "" {
		c.Sink.ItemChanged(ctx, convID, mapped.RelatesTo)
		if reactionLine != "" {
			if full, err := c.Store.GetItem(ctx, it.ID); err == nil && full != nil {
				it = full
			}
			// The alert carries the actor and item kind only. It never carries the target's
			// message content or attachments.
			notice := *it
			notice.Summary, notice.Payload, notice.BlobRef = reactionLine, json.RawMessage("{}"), ""
			c.announce(ctx, &notice, notify)
		}
		return true, nil
	}
	if it.Redacted {
		c.Sink.ItemChanged(ctx, convID, it.NativeID)
		return true, nil
	}
	if it.Kind == store.KindPending {
		// A placeholder stays silent until its message arrives (chat-networks.md "WhatsApp messages
		// waiting for decryption").
		c.Sink.ItemAdded(ctx, it, false)
		return true, nil
	}
	if full, err := c.Store.GetItem(ctx, it.ID); err == nil && full != nil {
		it = full
	}
	c.announce(ctx, it, notify && !fromMe)
	return true, nil
}

// announce tells the UI about a new timeline item. A chat the network had deleted or moved away
// (bridgev2 DeleteRoom) comes back with its next message; the portal is re-created under the same
// room ID.
func (c *Connector) announce(ctx context.Context, it *store.Item, notify bool) {
	if conv, err := c.Store.GetConversation(ctx, it.ConversationID); err == nil && conv != nil && conv.Archived {
		if err = c.Store.SetConversationArchived(ctx, it.ConversationID, false); err == nil {
			c.Sink.ConversationChanged(ctx, it.ConversationID)
		}
	}
	c.Sink.ItemAdded(ctx, it, notify)
}

// resolvePending applies the edit that carries the message a pending placeholder was waiting for: the
// content replaces the placeholder in place, and the message is then a new incoming message. It
// notifies when it arrives live (bumpUnread), whatever the message's age, because the user has not
// seen it yet (chat-networks.md "WhatsApp messages waiting for decryption"). It reports false when
// the edit's target is not a pending placeholder of this conversation.
func (c *Connector) resolvePending(ctx context.Context, evt *event.Event, convID int64, targetID string, newContent json.RawMessage, notify, bumpUnread bool) (bool, error) {
	target, err := c.Store.ItemByNativeID(ctx, targetID)
	if err != nil || len(newContent) == 0 || target == nil || target.Kind != store.KindPending || target.ConversationID != convID {
		return false, err
	}
	// The new content maps as it would have as a message of its own (a call, a card).
	m, ok := MapEvent(evt.Type.Type, newContent, "")
	if !ok || m.RelationType != "" || m.Kind == store.KindPending {
		return false, nil
	}
	if m.Kind == "call" {
		newContent = WithCallFields(newContent, CallInfoOf(evt.Type.Type, newContent))
	}
	it, err := c.Store.ResolvePending(ctx, target.NativeID, m.Kind, evt.Type.Type, m.Summary, newContent, blobHash(m.MediaURL), bumpUnread)
	if err != nil || it == nil {
		return false, err
	}
	if it.Redacted {
		c.Sink.ItemChanged(ctx, convID, it.NativeID)
		return true, nil
	}
	c.announce(ctx, it, (notify || bumpUnread) && !it.FromMe)
	return true, nil
}

// BlobHash is the blob a most.local media URI points at, or "".
func BlobHash(uri string) string { return blobHash(uri) }

func blobHash(uri string) string {
	if uri == "" {
		return ""
	}
	parsed, err := id.ContentURIString(uri).Parse()
	if err != nil || parsed.Homeserver != ServerName || len(parsed.FileID) != 64 {
		return ""
	}
	return parsed.FileID
}

// saveState stores a state event and applies what the conversation shows (name, avatar, members).
func (c *Connector) saveState(ctx context.Context, roomID id.RoomID, sender id.UserID, evtType event.Type, stateKey string, content *event.Content, ts int64) error {
	raw, err := json.Marshal(content)
	if err != nil {
		return err
	}
	if ts == 0 {
		ts = time.Now().UnixMilli()
	}
	if err = c.Store.PutState(ctx, &store.StateEvent{RoomID: string(roomID), Type: evtType.Type, StateKey: stateKey, Sender: string(sender), Content: raw, TS: ts}); err != nil {
		return err
	}
	if c.isStoryRoom(roomID) {
		return nil
	}
	convID, _, err := c.Store.ConversationIDByNativeID(ctx, string(roomID))
	if err != nil || convID == 0 {
		return err
	}
	changed := false
	switch evtType.Type {
	case event.StateRoomName.Type:
		var v struct {
			Name string `json:"name"`
		}
		_ = json.Unmarshal(raw, &v)
		err, changed = c.Store.SetConversationTitle(ctx, convID, v.Name), true
	case event.StateRoomAvatar.Type:
		var v struct {
			URL string `json:"url"`
		}
		_ = json.Unmarshal(raw, &v)
		err, changed = c.Store.SetConversationAvatar(ctx, convID, v.URL), true
	case event.StateMember.Type:
		var v struct {
			Membership  string `json:"membership"`
			Displayname string `json:"displayname"`
		}
		_ = json.Unmarshal(raw, &v)
		if c.Network == "signal" && id.UserID(stateKey) == OwnerMXID && c.StoriesChanged != nil {
			defer c.StoriesChanged()
		}
		if id.UserID(stateKey) == OwnerMXID && c.InvitesAsRequests {
			// The user's own membership: invited is a pending invitation, joined accepts it.
			changed, err = c.setRequest(ctx, convID, v.Membership == string(event.MembershipInvite))
			break
		}
		changed, err = c.applyMember(ctx, convID, id.UserID(stateKey), v.Membership, v.Displayname)
	case event.StateBridge.Type:
		// The portal's message-request flag (requests.md): bridgev2 resends m.bridge whenever the
		// connector reports a change, so the conversation follows it.
		if stateKey == "" {
			var v struct {
				Channel struct {
					MessageRequest bool `json:"com.beeper.message_request"`
				} `json:"channel"`
			}
			_ = json.Unmarshal(raw, &v)
			request := v.Channel.MessageRequest
			if !request && c.InvitesAsRequests {
				// A room the user is only invited to stays a request whatever m.bridge says.
				request, err = c.ownerInvited(ctx, roomID)
			}
			if err == nil {
				changed, err = c.setRequest(ctx, convID, request)
			}
		}
	}
	if err == nil && changed {
		c.Sink.ConversationChanged(ctx, convID)
	}
	return err
}

// setRequest sets whether a conversation is a pending request and reports a change.
func (c *Connector) setRequest(ctx context.Context, convID int64, request bool) (bool, error) {
	changed, err := c.Store.SetConversationRequest(ctx, convID, request)
	if err == nil && changed && c.RequestChanged != nil {
		c.RequestChanged(ctx, convID, request)
	}
	return changed, err
}

// ownerInvited reports whether the user is only invited to a room, not joined.
func (c *Connector) ownerInvited(ctx context.Context, roomID id.RoomID) (bool, error) {
	st, err := c.Store.GetState(ctx, string(roomID), event.StateMember.Type, OwnerMXID.String())
	if err != nil || st == nil {
		return false, err
	}
	var m event.MemberEventContent
	return json.Unmarshal(st.Content, &m) == nil && m.Membership == event.MembershipInvite, nil
}

// markInvited records that the user is only invited to a room, which makes its conversation a
// pending invitation (requests.md).
func (c *Connector) markInvited(ctx context.Context, roomID id.RoomID) error {
	return c.saveState(ctx, roomID, c.bot.mxid, event.StateMember, OwnerMXID.String(),
		&event.Content{Parsed: &event.MemberEventContent{Membership: event.MembershipInvite}}, 0)
}

// applyMember keeps the conversation's participant identities in sync with member events.
func (c *Connector) applyMember(ctx context.Context, convID int64, userID id.UserID, membership, displayname string) (bool, error) {
	ghost, ok := c.ParseGhostMXID(userID)
	if !ok {
		return false, nil
	}
	if membership != "" && membership != string(event.MembershipJoin) {
		// A non-join event can remove an existing participant without introducing a new identity.
		return true, c.Store.RemoveConversationIdentityByNative(ctx, convID, c.Network, string(ghost))
	}
	identityID, err := c.ensureIdentity(ctx, ghost)
	if err != nil {
		return false, err
	}
	if err = c.Store.AddConversationIdentity(ctx, convID, identityID); err != nil {
		return false, err
	}
	c.recordStoredGhostProfile(ctx, identityID, ghost)
	if displayname != "" {
		if ident, err := c.Store.GetIdentity(ctx, identityID); err == nil && ident != nil && ident.DisplayName == "" {
			_ = c.Store.SetIdentityName(ctx, identityID, displayname)
			_ = people.RefreshName(ctx, c.Store, identityID, displayname)
		}
	}
	return true, c.updateThreadPerson(ctx, convID)
}

// updateThreadPerson links a DM to the person of its single other participant (views.md).
func (c *Connector) updateThreadPerson(ctx context.Context, convID int64) error {
	conv, err := c.Store.GetConversation(ctx, convID)
	if err != nil || conv == nil || conv.Kind != "dm" {
		return err
	}
	all, err := c.Store.ConversationIdentities(ctx, convID)
	if err != nil {
		return err
	}
	// The user's own ghost (same remote ID as the login) is not the other participant.
	_, key, _ := ParseRoomID(id.RoomID(conv.NativeID))
	var members []int64
	for _, identityID := range all {
		ident, err := c.Store.GetIdentity(ctx, identityID)
		if err != nil {
			return err
		}
		if ident != nil && ident.NativeID != string(key.Receiver) {
			members = append(members, identityID)
		}
	}
	if len(members) != 1 {
		return nil
	}
	personID, err := people.Resolve(ctx, c.Store, members[0])
	if err != nil {
		return err
	}
	return c.Store.SetConversationThreadPerson(ctx, convID, personID)
}
