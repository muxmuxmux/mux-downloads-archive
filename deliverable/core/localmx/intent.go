package localmx

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"most/core/people"
	"most/core/store"
)

type intentKind int

const (
	intentGhost intentKind = iota
	intentBot
	intentOwner
)

// Intent is one Matrix user acting in rooms: a remote contact (ghost), the bridge bot, or the owner.
type Intent struct {
	c     *Connector
	mxid  id.UserID
	ghost networkid.UserID
	kind  intentKind
}

var _ bridgev2.MatrixAPI = (*Intent)(nil)

var errEncryptedMedia = errors.New("encrypted media is not used by localmx")

func (i *Intent) GetMXID() id.UserID   { return i.mxid }
func (i *Intent) IsDoublePuppet() bool { return i.kind == intentOwner }

func (i *Intent) SendMessage(ctx context.Context, roomID id.RoomID, evtType event.Type, content *event.Content, extra *bridgev2.MatrixSendExtra) (*mautrix.RespSendEvent, error) {
	if roomID == "" {
		return nil, errors.New("no room ID")
	}
	evt := &event.Event{RoomID: roomID, Sender: i.mxid, Type: evtType, Content: *content, Timestamp: time.Now().UnixMilli()}
	if extra != nil && !extra.Timestamp.IsZero() {
		evt.Timestamp = extra.Timestamp.UnixMilli()
	}
	if extra != nil && extra.MessageMeta != nil && evtType != event.EventReaction {
		_, key, _ := ParseRoomID(roomID)
		msgID := extra.MessageMeta.ID
		if evtType == event.EventRedaction {
			// bridgev2 passes the redacted part as the meta; the redaction needs an ID of its own,
			// or it would collide with the message and never be stored.
			msgID = "redaction:" + msgID
		} else if mc, ok := content.Parsed.(*event.MessageEventContent); ok && mc.RelatesTo != nil && mc.RelatesTo.Type == event.RelReplace {
			// An edit names the part it edits as its meta too; its ID comes from the edit's time, so
			// it is stored next to the message and a re-delivered edit is stored once.
			msgID = networkid.MessageID(fmt.Sprintf("edit:%s:%d", msgID, evt.Timestamp))
		}
		evt.ID = DeterministicEventID(roomID, key, msgID, extra.MessageMeta.PartID)
	} else {
		evt.ID = RandomEventID()
	}
	if redaction, ok := content.Parsed.(*event.RedactionEventContent); ok {
		evt.Redacts = redaction.Redacts
		if evtType == event.EventRedaction {
			ctx = i.c.remoteDeletionContext(ctx, i.kind, redaction, extra)
		}
	}
	notify := i.kind == intentGhost && time.Since(time.UnixMilli(evt.Timestamp)) < notifyWindow
	freshReaction := notify && evtType == event.EventReaction && extra != nil && !extra.Timestamp.IsZero()
	if _, err := i.c.saveEvent(ctx, evt, notify, true, freshReaction); err != nil {
		return nil, err
	}
	return &mautrix.RespSendEvent{EventID: evt.ID}, nil
}

func (i *Intent) SendState(ctx context.Context, roomID id.RoomID, evtType event.Type, stateKey string, content *event.Content, ts time.Time) (*mautrix.RespSendEvent, error) {
	var millis int64
	if !ts.IsZero() {
		millis = ts.UnixMilli()
	}
	if err := i.c.saveState(ctx, roomID, i.mxid, evtType, stateKey, content, millis); err != nil {
		return nil, err
	}
	return &mautrix.RespSendEvent{EventID: RandomEventID()}, nil
}

// MarkRead from the owner means the chat was read on another device. From a ghost, it is that
// person's read receipt: the user's own messages up to it are read (chat-networks.md).
func (i *Intent) MarkRead(ctx context.Context, roomID id.RoomID, eventID id.EventID, ts time.Time) error {
	if i.kind == intentBot || i.c.isStoryRoom(roomID) {
		return nil
	}
	convID, _, err := i.c.Store.ConversationIDByNativeID(ctx, string(roomID))
	if err != nil || convID == 0 {
		return err
	}
	if i.kind == intentGhost {
		if groupReadNetworks[i.c.Network] {
			i.c.ObserveGroupReadPosition(ctx, roomID, eventID, i.ghost)
		}
		// The receipt reads up to its target message; ts is when it was read, which can be after
		// later messages the reader has not seen. Without a stored target, ts is all there is.
		upTo := ts.UnixMilli()
		if it, err := i.c.Store.ItemByNativeID(ctx, string(eventID)); err == nil && it != nil {
			upTo = it.TS
		}
		if ts.IsZero() && upTo <= 0 {
			upTo = time.Now().UnixMilli()
		}
		latest, err := i.c.Store.MarkOwnMessagesRead(ctx, convID, upTo)
		if err != nil || latest == "" {
			return err
		}
		i.c.Sink.ItemChanged(ctx, convID, latest)
		return nil
	}
	if err = i.c.Store.MarkConversationRead(ctx, convID); err != nil {
		return err
	}
	i.c.Sink.ConversationChanged(ctx, convID)
	return nil
}

func (i *Intent) MarkUnread(ctx context.Context, roomID id.RoomID, unread bool) error {
	if i.c.isStoryRoom(roomID) {
		return nil
	}
	convID, _, err := i.c.Store.ConversationIDByNativeID(ctx, string(roomID))
	if err != nil || convID == 0 {
		return err
	}
	set := func() error { return i.c.Store.SetConversationUnread(ctx, convID, unread) }
	if i.c.snapshotsChatState() {
		if applied, err := i.c.applyNetworkFlag(ctx, roomID, "unread", unread, set); err != nil || !applied {
			if applied {
				i.c.Sink.ConversationChanged(ctx, convID)
			}
			return err
		}
	} else if err = set(); err != nil {
		return err
	}
	i.c.Sink.ConversationChanged(ctx, convID)
	return nil
}

// MarkTyping is not stored; typing lasts seconds. A ghost's typing goes to the UI as an event.
func (i *Intent) MarkTyping(ctx context.Context, roomID id.RoomID, typingType bridgev2.TypingType, timeout time.Duration) error {
	if i.kind != intentGhost || i.c.isStoryRoom(roomID) {
		return nil
	}
	convID, _, err := i.c.Store.ConversationIDByNativeID(ctx, string(roomID))
	if err != nil || convID == 0 {
		return err
	}
	identityID, err := i.c.ensureIdentity(ctx, i.ghost)
	if err != nil {
		return err
	}
	i.c.Sink.Typing(ctx, Typing{ConversationID: convID, IdentityID: identityID, Typing: timeout > 0,
		Recording: typingType == bridgev2.TypingTypeRecordingMedia, Timeout: timeout})
	return nil
}

func (i *Intent) DownloadMedia(ctx context.Context, uri id.ContentURIString, file *event.EncryptedFileInfo) ([]byte, error) {
	if file != nil {
		return nil, errEncryptedMedia
	}
	p, err := i.c.Blobs.PathFor(uri)
	if err != nil {
		return nil, err
	}
	return os.ReadFile(p)
}

func (i *Intent) DownloadMediaToFile(ctx context.Context, uri id.ContentURIString, file *event.EncryptedFileInfo, writable bool, callback func(*os.File) error) error {
	if file != nil {
		return errEncryptedMedia
	}
	p, err := i.c.Blobs.PathFor(uri)
	if err != nil {
		return err
	}
	f, err := os.Open(p)
	if err != nil {
		return err
	}
	defer f.Close()
	if !writable {
		return callback(f)
	}
	// The callback may change the file, so it gets a copy of the stored original.
	tmp, err := i.c.Blobs.TempFile()
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	if _, err = io.Copy(tmp, f); err != nil {
		return err
	}
	if _, err = tmp.Seek(0, io.SeekStart); err != nil {
		return err
	}
	return callback(tmp)
}

func (i *Intent) UploadMedia(ctx context.Context, roomID id.RoomID, data []byte, fileName, mimeType string) (id.ContentURIString, *event.EncryptedFileInfo, error) {
	hash, err := i.c.Blobs.Put(data)
	if err != nil {
		return "", nil, err
	}
	return i.c.Blobs.URI(hash), nil, nil
}

func (i *Intent) UploadMediaStream(ctx context.Context, roomID id.RoomID, size int64, requireFile bool, cb bridgev2.FileStreamCallback) (id.ContentURIString, *event.EncryptedFileInfo, error) {
	tmp, err := i.c.Blobs.TempFile()
	if err != nil {
		return "", nil, err
	}
	res, err := cb(tmp)
	_ = tmp.Close()
	if err != nil {
		_ = os.Remove(tmp.Name())
		return "", nil, bridgev2.CallbackError{Type: "write", Wrapped: err}
	}
	path := tmp.Name()
	if res != nil && res.ReplacementFile != "" {
		_ = os.Remove(tmp.Name())
		path = res.ReplacementFile
	}
	hash, err := i.c.Blobs.PutFile(path)
	if err != nil {
		return "", nil, err
	}
	return i.c.Blobs.URI(hash), nil, nil
}

func (i *Intent) SetDisplayName(ctx context.Context, name string) error {
	if i.kind != intentGhost {
		return nil
	}
	identityID, err := i.c.ensureIdentity(ctx, i.ghost)
	if err != nil {
		return err
	}
	if err = i.c.Store.SetIdentityName(ctx, identityID, name); err != nil {
		return err
	}
	if err = people.RefreshName(ctx, i.c.Store, identityID, name); err != nil {
		return err
	}
	return i.c.setMemberProfileField(ctx, i.mxid, "displayname", name)
}

func (i *Intent) SetAvatarURL(ctx context.Context, avatarURL id.ContentURIString) error {
	if i.kind != intentGhost {
		return nil
	}
	identityID, err := i.c.ensureIdentity(ctx, i.ghost)
	if err != nil {
		return err
	}
	if err = i.c.Store.SetIdentityAvatar(ctx, identityID, string(avatarURL)); err != nil {
		return err
	}
	return i.c.setMemberProfileField(ctx, i.mxid, "avatar_url", string(avatarURL))
}

// setMemberProfileField carries a ghost's new global display name or avatar into its member event
// in every room it has joined, as a homeserver does. bridgev2 compares those member events with the
// ghost's profile on each member sync, so a stale one would make it push the profile again.
func (c *Connector) setMemberProfileField(ctx context.Context, userID id.UserID, field, value string) error {
	rooms, err := c.Store.RoomsWithMember(ctx, userID.String())
	if err != nil {
		return err
	}
	for _, room := range rooms {
		st, err := c.Store.GetState(ctx, room, event.StateMember.Type, userID.String())
		if err != nil {
			return err
		} else if st == nil {
			continue
		}
		var content map[string]any
		if json.Unmarshal(st.Content, &content) != nil || content["membership"] != string(event.MembershipJoin) {
			continue
		}
		if cur, _ := content[field].(string); cur == value {
			continue
		}
		if value == "" {
			delete(content, field)
		} else {
			content[field] = value
		}
		raw, err := json.Marshal(content)
		if err != nil {
			return err
		}
		st.Content = raw
		if err = c.Store.PutState(ctx, st); err != nil {
			return err
		}
	}
	return nil
}

// SetExtraProfileMeta carries the ghost's contact identifiers (tel:, mailto:), which become identity
// keys, an identifier in the network's own scheme ("instagram:<username>"), which becomes the
// identity's handle (people.md), and display fields such as a headline or time zone, which become
// provider facts and never keys (contact-fields.md).
func (i *Intent) SetExtraProfileMeta(ctx context.Context, data any) error {
	if i.kind != intentGhost || data == nil {
		return nil
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return nil
	}
	var meta struct {
		Identifiers []string `json:"com.beeper.bridge.identifiers"`
	}
	facts := ghostProfileFacts(raw)
	if json.Unmarshal(raw, &meta) != nil || len(meta.Identifiers) == 0 && len(facts) == 0 {
		return nil
	}
	identityID, err := i.c.ensureIdentity(ctx, i.ghost)
	if err != nil {
		return err
	}
	i.c.recordGhostProfile(ctx, identityID, i.ghost, facts)
	for _, key := range people.KeysFromIdentifiers(meta.Identifiers) {
		_ = i.c.Store.AddIdentityKey(ctx, identityID, key[0], key[1])
	}
	// LinkedIn marks a first-degree connection of the logged-in user, and Messenger a Facebook
	// friend (people.md "Tiers and directory identities"): the identity counts as a connection,
	// never as a key.
	if degree, ok := firstDegreeIdentifier[i.c.Network]; ok && slices.Contains(meta.Identifiers, degree) {
		_ = i.c.Store.SetIdentityExtraField(ctx, identityID, store.ConnectionDegreeField, 1)
	}
	schemes := identifierSchemes(i.c.Network)
handles:
	for _, scheme := range schemes {
		for _, ident := range meta.Identifiers {
			if handle, ok := strings.CutPrefix(ident, scheme+":"); ok && handle != "" {
				_ = i.c.Store.SetIdentityHandle(ctx, identityID, handle)
				break handles
			}
		}
	}
	return nil
}

// firstDegreeIdentifier is the identifier a network's connector adds for a first-degree connection
// of the logged-in user.
var firstDegreeIdentifier = map[string]string{"linkedin": "linkedin-degree:1", "messenger": "facebook-degree:1"}

// identifierSchemes lists the schemes a network's connector names its users' handles in, preferred
// first: the network's own ID, and the connector's own name where it differs, such as X's
// connector, which reports "twitter:<handle>" (chat-networks.md "X").
func identifierSchemes(network string) []string {
	switch network {
	case "linkedin":
		// The public profile slug, when LinkedIn reported it, before the member ID
		// (data-exports.md "File imports").
		return []string{"linkedin-public", "linkedin"}
	case "x":
		return []string{"x", "twitter"}
	case "messenger":
		// Meta's connector names Messenger users' usernames in Facebook's scheme.
		return []string{"messenger", "facebook"}
	}
	return []string{network}
}

func (i *Intent) SetProfile(ctx context.Context, data any) error { return nil }

// bridgeInfo returns the m.bridge content among a new room's initial state, or nil.
func bridgeInfo(state []*event.Event) *event.BridgeEventContent {
	for _, evt := range state {
		if evt == nil || evt.Type != event.StateBridge {
			continue
		}
		if info, ok := evt.Content.Parsed.(*event.BridgeEventContent); ok {
			return info
		}
		var info event.BridgeEventContent
		if len(evt.Content.VeryRaw) > 0 && json.Unmarshal(evt.Content.VeryRaw, &info) == nil {
			return &info
		}
	}
	return nil
}

// CreateRoom creates the conversation of a portal and saves its initial state and members.
func (i *Intent) CreateRoom(ctx context.Context, req *mautrix.ReqCreateRoom) (id.RoomID, error) {
	roomID := req.BeeperLocalRoomID
	if roomID == "" {
		roomID = id.RoomID("!" + hashID(string(RandomEventID())) + ":" + ServerName)
	}
	isSpace := req.CreationContent != nil && req.CreationContent["type"] == string(event.RoomTypeSpace)
	storyRoom := i.c.isStoryRoom(roomID)
	if !isSpace {
		kind := "group"
		if storyRoom {
			kind = store.KindStoryFeed
		} else if req.IsDirect {
			kind = "dm"
		}
		convID, _, err := i.c.conversationFor(ctx, roomID, kind)
		if err != nil {
			return "", err
		}
		if convID != 0 {
			if err = i.c.Store.SetConversationKind(ctx, convID, kind); err != nil {
				return "", err
			}
			if i.c.StartMuted != nil && i.c.StartMuted(bridgeInfo(req.InitialState)) {
				if err = i.c.Store.SetConversationMuted(ctx, convID, true); err != nil {
					return "", err
				}
			}
		}
	}
	creation := req.CreationContent
	if creation == nil {
		creation = map[string]any{}
	}
	state := []*event.Event{{Type: event.StateCreate, Content: event.Content{Raw: creation}}}
	if req.PowerLevelOverride != nil {
		state = append(state, &event.Event{Type: event.StatePowerLevels, Content: event.Content{Parsed: req.PowerLevelOverride}})
	}
	if req.Name != "" {
		state = append(state, &event.Event{Type: event.StateRoomName, Content: event.Content{Parsed: &event.RoomNameEventContent{Name: req.Name}}})
	}
	if req.Topic != "" {
		state = append(state, &event.Event{Type: event.StateTopic, Content: event.Content{Parsed: &event.TopicEventContent{Topic: req.Topic}}})
	}
	state = append(state, req.InitialState...)
	for _, evt := range state {
		key := ""
		if evt.StateKey != nil {
			key = *evt.StateKey
		}
		if err := i.c.saveState(ctx, roomID, i.mxid, evt.Type, key, &evt.Content, 0); err != nil {
			return "", err
		}
	}
	members := req.BeeperInitialMembers
	if members == nil {
		members = req.Invite
	}
	members = append([]id.UserID{i.mxid}, members...)
	for _, member := range members {
		if err := i.join(ctx, roomID, member); err != nil {
			return "", err
		}
	}
	if !isSpace && !storyRoom && i.c.InvitesAsRequests && !slices.Contains(members, OwnerMXID) {
		// The user is only invited (bridgev2 leaves invites out of the initial members): the room
		// is a pending invitation until the user accepts it (requests.md).
		if err := i.c.markInvited(ctx, roomID); err != nil {
			return "", err
		}
	}
	if !storyRoom {
		if convID, _, err := i.c.Store.ConversationIDByNativeID(ctx, string(roomID)); err == nil && convID != 0 {
			i.c.Sink.ConversationChanged(ctx, convID)
		}
		i.c.Log.Debug().Stringer("room_id", roomID).Str("name", req.Name).Int("members", len(members)).Msg("Created room")
	}
	return roomID, nil
}

// join saves a join member event unless the user is already joined.
func (i *Intent) join(ctx context.Context, roomID id.RoomID, userID id.UserID) error {
	existing, err := i.c.Store.GetState(ctx, string(roomID), event.StateMember.Type, userID.String())
	if err != nil {
		return err
	}
	if existing != nil {
		var m event.MemberEventContent
		if json.Unmarshal(existing.Content, &m) == nil && m.Membership == event.MembershipJoin {
			return nil
		}
	}
	member := &event.MemberEventContent{Membership: event.MembershipJoin}
	if ghost, ok := i.c.ParseGhostMXID(userID); ok {
		identityID, err := i.c.ensureIdentity(ctx, ghost)
		if err != nil {
			return err
		}
		if ident, _ := i.c.Store.GetIdentity(ctx, identityID); ident != nil {
			member.Displayname = ident.DisplayName
			member.AvatarURL = id.ContentURIString(ident.Avatar)
		}
	}
	return i.c.saveState(ctx, roomID, userID, event.StateMember, userID.String(), &event.Content{Parsed: member}, 0)
}

// DeleteRoom archives the conversation; its history stays on the device.
func (i *Intent) DeleteRoom(ctx context.Context, roomID id.RoomID, puppetsOnly bool) error {
	if puppetsOnly || i.c.isStoryRoom(roomID) {
		return nil
	}
	convID, _, err := i.c.Store.ConversationIDByNativeID(ctx, string(roomID))
	if err != nil || convID == 0 {
		return err
	}
	if err = i.c.Store.ArchiveRemovedConversation(ctx, convID); err != nil {
		return err
	}
	i.c.Sink.ConversationChanged(ctx, convID)
	return nil
}

func (i *Intent) EnsureJoined(ctx context.Context, roomID id.RoomID, params ...bridgev2.EnsureJoinedParams) error {
	return i.join(ctx, roomID, i.mxid)
}

// Rooms here are joined automatically, so invites are joins.
func (i *Intent) EnsureInvited(ctx context.Context, roomID id.RoomID, userID id.UserID) error {
	return i.join(ctx, roomID, userID)
}

func (i *Intent) TagRoom(ctx context.Context, roomID id.RoomID, tag event.RoomTag, isTagged bool) error {
	return i.c.applyNetworkTag(ctx, roomID, tag, isTagged)
}

func (i *Intent) MuteRoom(ctx context.Context, roomID id.RoomID, until time.Time) error {
	if i.c.isStoryRoom(roomID) {
		return nil
	}
	convID, _, err := i.c.Store.ConversationIDByNativeID(ctx, string(roomID))
	if err != nil || convID == 0 {
		return err
	}
	muted := !until.IsZero() && until.After(time.Now())
	set := func() error { return i.c.Store.SetConversationMuted(ctx, convID, muted) }
	if i.c.snapshotsChatState() {
		if applied, err := i.c.applyNetworkFlag(ctx, roomID, "mute", muted, set); err != nil || !applied {
			if applied {
				i.c.Sink.ConversationChanged(ctx, convID)
			}
			return err
		}
	} else if err = set(); err != nil {
		return err
	}
	i.c.Sink.ConversationChanged(ctx, convID)
	return nil
}

func (i *Intent) GetEvent(ctx context.Context, roomID id.RoomID, eventID id.EventID) (*event.Event, error) {
	it, err := i.c.Store.ItemByNativeID(ctx, string(eventID))
	if err != nil {
		return nil, err
	}
	if it == nil {
		return nil, mautrix.MNotFound.WithMessage("event %s not found", eventID)
	}
	return ItemToEvent(it, roomID, i.c.BridgeID)
}

// ItemToEvent rebuilds the Matrix event an item was stored from.
func ItemToEvent(it *store.Item, roomID id.RoomID, bridgeID string) (*event.Event, error) {
	sender := BotMXID(bridgeID)
	if it.FromMe {
		sender = OwnerMXID
	} else if it.SenderMXID != "" {
		sender = id.UserID(it.SenderMXID)
	}
	evt := &event.Event{
		ID: id.EventID(it.NativeID), RoomID: roomID, Sender: sender, Timestamp: it.TS,
		Type:    event.Type{Type: it.EventType, Class: event.MessageEventType},
		Content: event.Content{VeryRaw: json.RawMessage(it.Payload)},
	}
	if it.RelationType == "redaction" {
		evt.Redacts = id.EventID(it.RelatesTo)
	}
	if err := evt.Content.ParseRaw(evt.Type); err != nil && !strings.Contains(err.Error(), "unsupported") {
		return nil, fmt.Errorf("parse stored event: %w", err)
	}
	return evt, nil
}
