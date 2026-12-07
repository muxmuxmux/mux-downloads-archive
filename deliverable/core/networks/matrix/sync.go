//go:build goolm

package matrix

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/bridgev2/simplevent"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"most/core/localmx"
)

// backfillBundle is a room's timeline from the sync that found it, handed to the first backfill.
type backfillBundle struct {
	Events []*event.Event
}

// typingTimeout is how long a typing notice lasts without a refresh.
const typingTimeout = 15 * time.Second

// handleSync turns one /sync response into bridgev2 remote events. The crypto machine sees the
// response first, so room keys that came with it decrypt its messages. On the first sync each joined
// room becomes a chat resync carrying its timeline for the first backfill. Invites are only kept
// for Requests, never answered; room tags, unread marks and push-rule mutes are applied after the
// chats they concern (matrix.md "Conversations").
func (c *MatrixClient) handleSync(ctx context.Context, resp *mautrix.RespSync, since string) {
	initial := since == ""
	var pushRules *event.Event
	for _, evt := range resp.AccountData.Events {
		if evt == nil {
			continue
		}
		switch evt.Type.Type {
		case event.AccountDataDirectChats.Type:
			c.setDirect(evt)
		case pushRulesType:
			pushRules = evt
		}
	}
	if mach := c.machine(); mach != nil {
		mach.ProcessSyncResponse(ctx, resp, since)
	}
	c.noteInvites(resp)
	for roomID := range resp.Rooms.Leave {
		c.saveGroupRosterProof(ctx, roomID, nil)
		c.forgetRoom(roomID)
	}
	for roomID, room := range resp.Rooms.Join {
		if room == nil {
			continue
		}
		var state []*event.Event
		for _, evt := range room.State.Events {
			prepare(evt, roomID)
			state = append(state, evt)
			if isCallMember(evt.Type.Type) {
				c.calls.observe(evt, c.ownID(), false, time.Now())
			}
		}
		evts := room.Timeline.Events
		for _, evt := range evts {
			prepare(evt, roomID)
			if evt.StateKey != nil {
				state = append(state, evt)
				if initial && isCallMember(evt.Type.Type) {
					c.calls.observe(evt, c.ownID(), false, time.Now())
				}
			}
		}
		c.updateState(ctx, state)
		if isSpace(state) {
			c.e2ee.markSpace(roomID)
		}
		if c.e2ee.isSpace(roomID) {
			continue
		}
		key := c.portalKey(roomID)
		latest := latestMessageTS(evts)
		if initial || room.Timeline.Limited {
			// A first sight, or a gap: resync the chat; bridgev2 backfills what it is missing, from
			// the bundled timeline on a first sight and from the homeserver after a gap.
			resync := &simplevent.ChatResync{
				EventMeta:       simplevent.EventMeta{Type: bridgev2.RemoteEventChatResync, PortalKey: key, CreatePortal: true},
				GetChatInfoFunc: c.GetChatInfo,
				LatestMessageTS: latest,
			}
			if initial {
				resync.BundledBackfillData = &backfillBundle{Events: evts}
			}
			c.queue(resync)
		}
		c.handleRoomAccountData(key, roomID, room.AccountData.Events, initial)
		if initial {
			continue
		}
		stateChanged := false
		for _, evt := range evts {
			if evt.StateKey != nil {
				if isBeaconInfo(evt.Type.Type) {
					c.handleBeaconInfo(key, evt)
				}
				if isCallMember(evt.Type.Type) {
					c.handleCall(key, evt, true)
				}
				switch evt.Type.Type {
				case event.StateMember.Type, event.StateRoomName.Type, event.StateRoomAvatar.Type, event.StateTopic.Type:
					stateChanged = true
				}
				continue
			}
			c.handleTimelineEvent(ctx, key, evt)
		}
		if stateChanged {
			c.queue(&simplevent.ChatResync{
				EventMeta:       simplevent.EventMeta{Type: bridgev2.RemoteEventChatResync, PortalKey: key},
				GetChatInfoFunc: c.GetChatInfo,
			})
		}
		for _, evt := range room.Ephemeral.Events {
			evt.Type.Class = event.EphemeralEventType
			evt.RoomID = roomID
			parse(evt)
			c.handleEphemeral(key, evt)
		}
	}
	if pushRules != nil {
		c.handlePushRules(pushRules, initial)
	}
	c.handleProfileStatuses(resp.Presence.Events)
}

func (c *MatrixClient) handleProfileStatuses(events []*event.Event) {
	if (c.mc.OnProfileStatus == nil && c.mc.OnPresence == nil) || len(events) == 0 {
		return
	}
	own := c.ownID()
	statuses := make(map[id.UserID]string)
	online := make(map[id.UserID]bool)
	for _, evt := range events {
		if evt == nil || evt.Type.Type != event.EphemeralEventPresence.Type || evt.Sender == own {
			continue
		}
		if local, _, err := evt.Sender.Parse(); err != nil || local == "" {
			continue
		}
		evt.Type.Class = event.EphemeralEventType
		parse(evt)
		content, ok := evt.Content.Parsed.(*event.PresenceEventContent)
		if !ok || content == nil {
			continue
		}
		switch content.Presence {
		case event.PresenceOnline, event.PresenceOffline, event.PresenceUnavailable:
			statuses[evt.Sender] = content.StatusMessage
			online[evt.Sender] = content.Presence == event.PresenceOnline
		}
	}
	if c.mc.OnProfileStatus != nil {
		for peer, text := range statuses {
			c.mc.OnProfileStatus(c.login, GhostID(peer), text)
		}
	}
	if c.mc.OnPresence != nil {
		for peer, on := range online {
			c.mc.OnPresence(c.login, GhostID(peer), on)
		}
	}
}

// setDirect keeps the account's m.direct rooms.
func (c *MatrixClient) setDirect(evt *event.Event) {
	evt.Type.Class = event.AccountDataEventType
	parse(evt)
	content, ok := evt.Content.Parsed.(*event.DirectChatsEventContent)
	if !ok || content == nil {
		return
	}
	direct := map[id.RoomID]id.UserID{}
	for user, rooms := range *content {
		for _, room := range rooms {
			direct[room] = user
		}
	}
	c.mu.Lock()
	c.meta().Direct = direct
	c.mu.Unlock()
}

// updateState feeds state events to the state store and the crypto machine, which track who is in
// each encrypted room.
func (c *MatrixClient) updateState(ctx context.Context, state []*event.Event) {
	mach := c.machine()
	for _, evt := range state {
		if c.cli.StateStore != nil {
			mautrix.UpdateStateStore(ctx, c.cli.StateStore, evt)
		}
		if mach == nil {
			continue
		}
		switch evt.Type.Type {
		case event.StateMember.Type:
			mach.HandleMemberEvent(ctx, evt)
		case event.StateHistoryVisibility.Type:
			mach.HandleHistoryVisibility(ctx, evt)
		}
	}
}

// prepare sets what /sync leaves out of an event (its room and type class) and parses it.
func prepare(evt *event.Event, roomID id.RoomID) {
	if evt == nil {
		return
	}
	evt.RoomID = roomID
	if evt.StateKey != nil {
		evt.Type.Class = event.StateEventType
	} else {
		evt.Type.Class = event.MessageEventType
	}
	parse(evt)
}

// isMessage reports whether an event is a visible message (not an edit or a redacted husk). An
// encrypted event without a cleartext edit or reaction relation counts as one.
func isMessage(evt *event.Event) bool {
	if evt.StateKey != nil {
		return false
	}
	switch evt.Type.Type {
	case event.EventEncrypted.Type:
		return !isEncryptedRelation(evt)
	case event.EventMessage.Type, event.EventSticker.Type:
	default:
		return false
	}
	msg, ok := evt.Content.Parsed.(*event.MessageEventContent)
	if !ok || msg == nil || (msg.MsgType == "" && evt.Type.Type == event.EventMessage.Type) {
		return false
	}
	return msg.RelatesTo == nil || msg.RelatesTo.GetReplaceID() == ""
}

// isEncryptedRelation reports whether an encrypted event is an edit, a reaction or a reference (a
// poll response or end, a live location update), by its cleartext m.relates_to.
func isEncryptedRelation(evt *event.Event) bool {
	enc, ok := evt.Content.Parsed.(*event.EncryptedEventContent)
	if !ok || enc == nil || enc.RelatesTo == nil {
		return false
	}
	return enc.RelatesTo.Type == event.RelReplace || enc.RelatesTo.Type == event.RelAnnotation || enc.RelatesTo.Type == event.RelReference
}

func latestMessageTS(evts []*event.Event) time.Time {
	var latest time.Time
	for _, evt := range evts {
		if isShown(evt) {
			if ts := time.UnixMilli(evt.Timestamp); ts.After(latest) {
				latest = ts
			}
		}
	}
	return latest
}

func (c *MatrixClient) queue(evt bridgev2.RemoteEvent) {
	res := c.mc.br.QueueRemoteEvent(c.login, evt)
	if res.Error != nil {
		c.log.Warn().Err(res.Error).Msg("Failed to queue a Matrix event")
	}
}

// handleTimelineEvent turns one live timeline event into a remote event, decrypting it first.
func (c *MatrixClient) handleTimelineEvent(ctx context.Context, key networkid.PortalKey, evt *event.Event) {
	if evt.Type.Type == event.EventEncrypted.Type {
		dec, err := c.decrypt(ctx, evt)
		if err != nil {
			c.undecryptable(ctx, key, evt, err)
			return
		}
		evt = dec
	}
	if isBeacon(evt.Type.Type) {
		c.handleBeacon(ctx, key, evt)
		return
	}
	if isCallEvent(evt.Type.Type) {
		c.handleCall(key, evt, true)
		return
	}
	if isPollEvent(evt) {
		c.routePollEvent(key, evt)
		return
	}
	meta := simplevent.EventMeta{PortalKey: key, Sender: c.sender(evt.Sender), Timestamp: time.UnixMilli(evt.Timestamp)}
	switch evt.Type.Type {
	case event.EventMessage.Type, event.EventSticker.Type:
		msg, ok := evt.Content.Parsed.(*event.MessageEventContent)
		if !ok || msg == nil {
			return
		}
		if target := msg.RelatesTo.GetReplaceID(); target != "" {
			if msg.NewContent == nil {
				return
			}
			meta.Type = bridgev2.RemoteEventEdit
			c.queue(&simplevent.Message[*event.Event]{
				EventMeta: meta, ID: networkid.MessageID(evt.ID), TargetMessage: networkid.MessageID(target), Data: evt,
				ConvertEditFunc: c.convertEdit,
			})
			return
		}
		if !isMessage(evt) {
			return
		}
		meta.Type = bridgev2.RemoteEventMessage
		meta.CreatePortal = true
		c.queue(&simplevent.Message[*event.Event]{
			EventMeta: meta, ID: networkid.MessageID(evt.ID), Data: evt,
			ConvertMessageFunc: c.convertMessageFunc,
		})
	case event.EventReaction.Type:
		r := evt.Content.AsReaction()
		if r.RelatesTo.Type != event.RelAnnotation || r.RelatesTo.EventID == "" || r.RelatesTo.Key == "" {
			return
		}
		meta.Type = bridgev2.RemoteEventReaction
		c.queue(&simplevent.Reaction{
			EventMeta: meta, TargetMessage: networkid.MessageID(r.RelatesTo.EventID),
			EmojiID: networkid.EmojiID(r.RelatesTo.Key), Emoji: r.RelatesTo.Key,
			ReactionDBMeta: &ReactionMetadata{EventID: evt.ID},
		})
	case event.EventRedaction.Type:
		target := evt.Redacts
		if target == "" {
			target = evt.Content.AsRedaction().Redacts
		}
		if target != "" {
			c.handleRedaction(ctx, key, meta, target)
		}
	}
}

// undecryptable handles an event whose room key has not arrived: a message becomes a pending
// placeholder, an edit or reaction waits in memory, and the key is looked for (matrix.md "Messages
// waiting for their key").
func (c *MatrixClient) undecryptable(ctx context.Context, key networkid.PortalKey, evt *event.Event, err error) {
	enc, _ := evt.Content.Parsed.(*event.EncryptedEventContent)
	if enc == nil {
		return
	}
	c.log.Debug().Err(err).Str("event_id", evt.ID.String()).Str("session_id", enc.SessionID.String()).Msg("Couldn't decrypt an event yet")
	// The session is marked pending before the placeholder is queued, so a key that arrives before
	// the placeholder is stored retries until it finds it.
	c.findKey(evt)
	if isEncryptedRelation(evt) {
		c.e2ee.later(enc.SessionID, evt)
	} else {
		c.queue(&simplevent.Message[*event.Event]{
			EventMeta: simplevent.EventMeta{
				Type: bridgev2.RemoteEventMessage, PortalKey: key, Sender: c.sender(evt.Sender),
				Timestamp: time.UnixMilli(evt.Timestamp), CreatePortal: true,
			},
			ID: networkid.MessageID(evt.ID), Data: evt, ConvertMessageFunc: c.convertMessageFunc,
		})
	}
}

// handleRedaction removes a message, or a reaction found by its event ID.
func (c *MatrixClient) handleRedaction(ctx context.Context, key networkid.PortalKey, meta simplevent.EventMeta, target id.EventID) {
	br := c.mc.br
	if msg, err := br.DB.Message.GetFirstPartByID(ctx, c.login.ID, networkid.MessageID(target)); err == nil && msg != nil {
		meta.Type = bridgev2.RemoteEventMessageRemove
		c.queue(&simplevent.MessageRemove{EventMeta: meta, TargetMessage: msg.ID})
		return
	}
	var msgID networkid.MessageID
	var sender networkid.UserID
	var emojiID networkid.EmojiID
	err := br.DB.QueryRow(ctx, `SELECT message_id, sender_id, emoji_id FROM reaction
		WHERE bridge_id=$1 AND room_receiver=$2 AND json_extract(metadata, '$.event_id')=$3 LIMIT 1`,
		br.ID, c.login.ID, string(target)).Scan(&msgID, &sender, &emojiID)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			c.log.Warn().Err(err).Msg("Failed to look up a redacted reaction")
		}
		return
	}
	meta.Type = bridgev2.RemoteEventReactionRemove
	meta.Sender = bridgev2.EventSender{Sender: sender, IsFromMe: sender == GhostID(c.ownID())}
	if meta.Sender.IsFromMe {
		meta.Sender.SenderLogin = c.login.ID
	}
	c.queue(&simplevent.Reaction{EventMeta: meta, TargetMessage: msgID, EmojiID: emojiID})
}

// handleEphemeral turns receipts and typing into remote events.
func (c *MatrixClient) handleEphemeral(key networkid.PortalKey, evt *event.Event) {
	switch evt.Type.Type {
	case event.EphemeralEventReceipt.Type:
		receipts, ok := evt.Content.Parsed.(*event.ReceiptEventContent)
		if !ok || receipts == nil {
			return
		}
		for eventID, byType := range *receipts {
			for rtype, byUser := range byType {
				if rtype != event.ReceiptTypeRead && rtype != event.ReceiptTypeReadPrivate {
					continue
				}
				for userID, r := range byUser {
					meta := simplevent.EventMeta{Type: bridgev2.RemoteEventReadReceipt, PortalKey: key, Sender: c.sender(userID), Timestamp: r.Timestamp}
					target := networkid.MessageID(eventID)
					if publicPeerRoomRead(meta.Sender, rtype, r) {
						meta.PreHandleFunc = func(ctx context.Context, room *bridgev2.Portal) {
							c.observePublicReadPosition(ctx, room, key, target, meta.Sender.Sender)
						}
					}
					c.queue(&simplevent.Receipt{EventMeta: meta, LastTarget: target})
				}
			}
		}
	case event.EphemeralEventTyping.Type:
		t, ok := evt.Content.Parsed.(*event.TypingEventContent)
		if !ok || t == nil {
			return
		}
		roomID := id.RoomID(key.ID)
		own := c.ownID()
		now := map[id.UserID]bool{}
		for _, u := range t.UserIDs {
			if u != own {
				now[u] = true
			}
		}
		before := c.typing[roomID]
		for u := range now {
			c.queue(&simplevent.Typing{EventMeta: simplevent.EventMeta{Type: bridgev2.RemoteEventTyping, PortalKey: key, Sender: c.sender(u)}, Timeout: typingTimeout})
		}
		for u := range before {
			if !now[u] {
				c.queue(&simplevent.Typing{EventMeta: simplevent.EventMeta{Type: bridgev2.RemoteEventTyping, PortalKey: key, Sender: c.sender(u)}, Timeout: 0})
			}
		}
		c.typing[roomID] = now
	}
}

func publicPeerRoomRead(sender bridgev2.EventSender, kind event.ReceiptType, receipt event.ReadReceipt) bool {
	return !sender.IsFromMe && sender.Sender != "" && kind == event.ReceiptTypeRead && !receipt.IsThread()
}

// Resolve the provider's exact event while the room processes events in order. The generic
// bridge receipt callback may substitute a time-based target, which is insufficient here.
func (c *MatrixClient) observePublicReadPosition(ctx context.Context, room *bridgev2.Portal, key networkid.PortalKey, target networkid.MessageID, reader networkid.UserID) {
	mx, ok := c.mc.br.Matrix.(*localmx.Connector)
	if !ok || room.PortalKey != key || key.Receiver != c.login.ID || target == "" {
		return
	}
	msg, err := c.mc.br.DB.Message.GetLastPartByID(ctx, key.Receiver, target)
	if err == nil && msg != nil && msg.Room == key && !msg.HasFakeMXID() {
		mx.ObserveGroupReadPosition(ctx, room.MXID, msg.MXID, reader)
	}
}

// FetchMessages backfills a room: the bundled timeline of the sync that found it, the messages after
// an anchor (catch-up), or older history before a cursor or anchor.
func (c *MatrixClient) FetchMessages(ctx context.Context, p bridgev2.FetchMessagesParams) (*bridgev2.FetchMessagesResponse, error) {
	roomID := id.RoomID(p.Portal.ID)
	count := p.Count
	if count <= 0 || count > 100 {
		count = 50
	}
	resp := &bridgev2.FetchMessagesResponse{Forward: p.Forward}
	var evts []*event.Event
	if bundle, ok := p.BundledData.(*backfillBundle); ok && p.Forward && bundle != nil {
		evts = bundle.Events
	} else if p.Forward {
		if p.AnchorMessage == nil {
			msgs, err := c.cli.Messages(ctx, roomID, "", "", mautrix.DirectionBackward, nil, count)
			if err != nil {
				return nil, err
			}
			evts = reversed(msgs.Chunk)
		} else {
			around, err := c.cli.Context(ctx, roomID, id.EventID(p.AnchorMessage.ID), nil, 0)
			if err != nil {
				return nil, err
			}
			msgs, err := c.cli.Messages(ctx, roomID, around.End, "", mautrix.DirectionForward, nil, count)
			if err != nil {
				return nil, err
			}
			evts = msgs.Chunk
		}
	} else {
		from := string(p.Cursor)
		if from == "" && p.AnchorMessage != nil {
			around, err := c.cli.Context(ctx, roomID, id.EventID(p.AnchorMessage.ID), nil, 0)
			if err != nil {
				return nil, err
			}
			from = around.Start
		}
		msgs, err := c.cli.Messages(ctx, roomID, from, "", mautrix.DirectionBackward, nil, count)
		if err != nil {
			return nil, err
		}
		evts = reversed(msgs.Chunk)
		resp.Cursor = networkid.PaginationCursor(msgs.End)
		resp.HasMore = len(msgs.Chunk) > 0 && msgs.End != ""
	}
	var after time.Time
	if p.Forward && p.AnchorMessage != nil {
		after = p.AnchorMessage.Timestamp
	}
	resp.Messages = c.backfillMessages(ctx, p.Portal, roomID, evts, after)
	return resp, nil
}

func reversed(evts []*event.Event) []*event.Event {
	out := make([]*event.Event, len(evts))
	for i, evt := range evts {
		out[len(evts)-1-i] = evt
	}
	return out
}

// backfillMessages converts a chronological batch into backfill messages, decrypting what it can,
// applying the batch's edits to their targets and attaching its reactions; messages at or before
// after are skipped. Messages that can't be decrypted yet become placeholders.
func (c *MatrixClient) backfillMessages(ctx context.Context, portal *bridgev2.Portal, roomID id.RoomID, evts []*event.Event, after time.Time) []*bridgev2.BackfillMessage {
	byID := map[id.EventID]*bridgev2.BackfillMessage{}
	edits := map[id.EventID]*event.MessageEventContent{}
	var reactions []*event.Event
	var out []*bridgev2.BackfillMessage
	var calls callTracker
	own := c.ownID()
	pollEdits := map[id.EventID]*event.Event{}
	plain := make([]*event.Event, 0, len(evts))
	for _, evt := range evts {
		prepare(evt, roomID)
		if evt.Type.Type == event.EventEncrypted.Type && evt.StateKey == nil {
			if dec, err := c.decrypt(ctx, evt); err == nil {
				evt = dec
			} else {
				if enc, _ := evt.Content.Parsed.(*event.EncryptedEventContent); enc != nil && isEncryptedRelation(evt) {
					c.e2ee.later(enc.SessionID, evt)
				}
				c.findKey(evt)
			}
		}
		plain = append(plain, evt)
		switch {
		case evt.Type.Type == event.EventReaction.Type:
			reactions = append(reactions, evt)
		case isPollEdit(evt):
			// A poll edited within the batch is stored as edited; history carries no edit of its own.
			_, target := relation(contentMap(evt))
			pollEdits[target] = evt
		case evt.Type.Type == event.EventMessage.Type && !isMessage(evt):
			if msg, ok := evt.Content.Parsed.(*event.MessageEventContent); ok && msg.NewContent != nil {
				edits[msg.RelatesTo.GetReplaceID()] = msg.NewContent
			}
		case evt.StateKey == nil && isCallEvent(evt.Type.Type):
			// History shows a 1:1 call's end, never a ringing call (matrix.md "Calls").
			item := calls.observe(evt, own, false, time.Now())
			if item == nil || !after.IsZero() && !time.UnixMilli(item.ts).After(after) {
				continue
			}
			out = append(out, &bridgev2.BackfillMessage{
				Sender: c.sender(item.sender), ID: networkid.MessageID(item.id), Timestamp: time.UnixMilli(item.ts),
				ConvertedMessage: callMessage(item),
			})
		case isShown(evt), evt.StateKey == nil && isPollRelation(evt.Type.Type):
			if !after.IsZero() && !time.UnixMilli(evt.Timestamp).After(after) {
				continue
			}
			bm := &bridgev2.BackfillMessage{
				Sender: c.sender(evt.Sender), ID: networkid.MessageID(evt.ID), Timestamp: time.UnixMilli(evt.Timestamp),
			}
			byID[evt.ID] = bm
			out = append(out, bm)
		}
	}
	for _, evt := range plain {
		bm := byID[evt.ID]
		if bm == nil {
			continue
		}
		if pe := pollEdits[evt.ID]; pe != nil && isPollStart(evt.Type.Type) {
			if nc, ok := contentMap(pe)["m.new_content"].(map[string]any); ok {
				cp := *evt
				cp.Content = event.Content{VeryRaw: mustMarshal(nc)}
				evt = &cp
			}
		}
		if edited := edits[evt.ID]; edited != nil {
			cp := *evt
			cp.Content = event.Content{Parsed: edited}
			evt = &cp
		}
		cm, err := c.convertMessage(ctx, portal, c.mc.br.Bot, evt)
		if err != nil {
			c.log.Warn().Err(err).Str("event_id", evt.ID.String()).Msg("Failed to convert a backfilled message")
			cm = &bridgev2.ConvertedMessage{Parts: []*bridgev2.ConvertedMessagePart{{Type: event.EventMessage, Content: &event.MessageEventContent{MsgType: event.MsgNotice, Body: "Couldn't show this message"}}}}
		}
		bm.ConvertedMessage = cm
	}
	for _, r := range reactions {
		rc := r.Content.AsReaction()
		if bm := byID[rc.RelatesTo.EventID]; bm != nil && rc.RelatesTo.Key != "" {
			bm.Reactions = append(bm.Reactions, &bridgev2.BackfillReaction{
				Sender: c.sender(r.Sender), Timestamp: time.UnixMilli(r.Timestamp),
				EmojiID: networkid.EmojiID(rc.RelatesTo.Key), Emoji: rc.RelatesTo.Key,
				DBMetadata: &ReactionMetadata{EventID: r.ID},
			})
		}
	}
	return out
}
