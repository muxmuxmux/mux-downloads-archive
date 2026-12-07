package reddit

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
)

// backfillBundle is a room's timeline from the sync that found it, handed to the first backfill.
type backfillBundle struct {
	Events []*event.Event
}

// typingTimeout is how long a typing notice from Reddit lasts without a refresh.
const typingTimeout = 15 * time.Second

// handleSync turns one /sync response into bridgev2 remote events. On the first sync (initial),
// each joined room becomes a chat resync carrying its timeline for the first backfill. Chat
// requests (invites) are only remembered for Requests: they are accepted only on Reddit
// (chat-networks.md, requests.md).
func (c *RedditClient) handleSync(ctx context.Context, resp *mautrix.RespSync, initial bool) {
	c.noteInvites(resp)
	for roomID, room := range resp.Rooms.Join {
		if room == nil {
			continue
		}
		evts := room.Timeline.Events
		for _, evt := range evts {
			prepare(evt, roomID)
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
			if initial {
				continue
			}
		}
		stateChanged := false
		for _, evt := range evts {
			if evt.StateKey != nil {
				switch evt.Type.Type {
				case event.StateMember.Type, event.StateRoomName.Type, event.StateRoomAvatar.Type:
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

// isMessage reports whether an event is a visible message (not an edit or a redacted husk).
func isMessage(evt *event.Event) bool {
	if evt.StateKey != nil || (evt.Type.Type != event.EventMessage.Type && evt.Type.Type != event.EventSticker.Type) {
		return false
	}
	msg, ok := evt.Content.Parsed.(*event.MessageEventContent)
	if !ok || msg == nil || (msg.MsgType == "" && evt.Type.Type == event.EventMessage.Type) {
		return false
	}
	return msg.RelatesTo == nil || msg.RelatesTo.GetReplaceID() == ""
}

func latestMessageTS(evts []*event.Event) time.Time {
	var latest time.Time
	for _, evt := range evts {
		if isMessage(evt) {
			if ts := time.UnixMilli(evt.Timestamp); ts.After(latest) {
				latest = ts
			}
		}
	}
	return latest
}

func (c *RedditClient) queue(evt bridgev2.RemoteEvent) {
	res := c.rc.br.QueueRemoteEvent(c.login, evt)
	if res.Error != nil {
		c.log.Warn().Err(res.Error).Msg("Failed to queue a Reddit event")
	}
}

// handleTimelineEvent turns one live timeline event into a remote event.
func (c *RedditClient) handleTimelineEvent(ctx context.Context, key networkid.PortalKey, evt *event.Event) {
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

// handleRedaction removes a message, or a reaction found by its Reddit event ID.
func (c *RedditClient) handleRedaction(ctx context.Context, key networkid.PortalKey, meta simplevent.EventMeta, target id.EventID) {
	br := c.rc.br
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

// handleEphemeral turns receipts and typing into remote events. Reddit reports the user's own
// (private) read receipts, which mark the chat read here too.
func (c *RedditClient) handleEphemeral(key networkid.PortalKey, evt *event.Event) {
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
					c.queue(&simplevent.Receipt{
						EventMeta:  simplevent.EventMeta{Type: bridgev2.RemoteEventReadReceipt, PortalKey: key, Sender: c.sender(userID), Timestamp: r.Timestamp},
						LastTarget: networkid.MessageID(eventID),
					})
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

// FetchMessages backfills a room from Reddit's homeserver: the bundled timeline of the sync that
// found it, the messages after an anchor (catch-up), or older history before a cursor or anchor.
func (c *RedditClient) FetchMessages(ctx context.Context, p bridgev2.FetchMessagesParams) (*bridgev2.FetchMessagesResponse, error) {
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
			msgs, err := c.client().Messages(ctx, roomID, "", "", mautrix.DirectionBackward, nil, count)
			if err != nil {
				return nil, err
			}
			evts = reversed(msgs.Chunk)
		} else {
			around, err := c.client().Context(ctx, roomID, id.EventID(p.AnchorMessage.ID), nil, 0)
			if err != nil {
				return nil, err
			}
			msgs, err := c.client().Messages(ctx, roomID, around.End, "", mautrix.DirectionForward, nil, count)
			if err != nil {
				return nil, err
			}
			evts = msgs.Chunk
		}
	} else {
		from := string(p.Cursor)
		if from == "" && p.AnchorMessage != nil {
			around, err := c.client().Context(ctx, roomID, id.EventID(p.AnchorMessage.ID), nil, 0)
			if err != nil {
				return nil, err
			}
			from = around.Start
		}
		msgs, err := c.client().Messages(ctx, roomID, from, "", mautrix.DirectionBackward, nil, count)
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

// backfillMessages converts a chronological batch into backfill messages, applying the batch's
// edits to their targets and attaching its reactions; messages at or before after are skipped.
func (c *RedditClient) backfillMessages(ctx context.Context, portal *bridgev2.Portal, roomID id.RoomID, evts []*event.Event, after time.Time) []*bridgev2.BackfillMessage {
	byID := map[id.EventID]*bridgev2.BackfillMessage{}
	edits := map[id.EventID]*event.MessageEventContent{}
	var reactions []*event.Event
	var out []*bridgev2.BackfillMessage
	for _, evt := range evts {
		prepare(evt, roomID)
		switch {
		case evt.Type.Type == event.EventReaction.Type:
			reactions = append(reactions, evt)
		case evt.Type.Type == event.EventMessage.Type && !isMessage(evt):
			if msg, ok := evt.Content.Parsed.(*event.MessageEventContent); ok && msg.NewContent != nil {
				edits[msg.RelatesTo.GetReplaceID()] = msg.NewContent
			}
		case isMessage(evt):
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
	for _, evt := range evts {
		bm := byID[evt.ID]
		if bm == nil {
			continue
		}
		if edited := edits[evt.ID]; edited != nil {
			cp := *evt
			cp.Content = event.Content{Parsed: edited}
			evt = &cp
		}
		cm, err := c.convertMessage(ctx, portal, c.rc.br.Bot, evt)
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

// noteInvites keeps the pending chat requests in the login metadata: an invite adds one, joining
// or leaving the room (accepted or declined on Reddit) removes it. The caller saves the metadata
// with the sync position.
func (c *RedditClient) noteInvites(resp *mautrix.RespSync) {
	c.mu.Lock()
	defer c.mu.Unlock()
	meta := c.meta()
	for roomID, room := range resp.Rooms.Invite {
		if room == nil {
			continue
		}
		req := &ChatRequest{}
		own := meta.UserID
		for _, evt := range room.State.Events {
			if evt == nil || evt.StateKey == nil {
				continue
			}
			evt.Type.Class = event.StateEventType
			parse(evt)
			switch evt.Type.Type {
			case event.StateMember.Type:
				m, _ := evt.Content.Parsed.(*event.MemberEventContent)
				if m == nil {
					continue
				}
				if id.UserID(*evt.StateKey) == own && m.Membership == event.MembershipInvite {
					req.Inviter, req.TS = evt.Sender, evt.Timestamp
				}
			case event.StateRoomName.Type:
				if n, _ := evt.Content.Parsed.(*event.RoomNameEventContent); n != nil {
					req.RoomName = n.Name
				}
			}
		}
		for _, evt := range room.State.Events {
			if evt != nil && evt.StateKey != nil && req.Inviter != "" && id.UserID(*evt.StateKey) == req.Inviter && evt.Type.Type == event.StateMember.Type {
				if m, _ := evt.Content.Parsed.(*event.MemberEventContent); m != nil {
					req.InviterName = m.Displayname
				}
			}
		}
		if meta.Invites == nil {
			meta.Invites = map[id.RoomID]*ChatRequest{}
		}
		meta.Invites[roomID] = req
	}
	for roomID := range resp.Rooms.Join {
		delete(meta.Invites, roomID)
	}
	for roomID := range resp.Rooms.Leave {
		delete(meta.Invites, roomID)
	}
}

// ChatRequests lists the pending chat requests (requests.md) by room.
func (c *RedditClient) ChatRequests() map[id.RoomID]ChatRequest {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := map[id.RoomID]ChatRequest{}
	for roomID, r := range c.meta().Invites {
		if r != nil {
			out[roomID] = *r
		}
	}
	return out
}
