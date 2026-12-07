package api

import (
	"encoding/json"
	"errors"

	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"most/core/localmx"
	"most/core/muxai"
	"most/core/networks"
	"most/core/store"
)

// Chat actions and the message actions that stay on this device (chat-networks.md "Chat actions").
// Each runs only because the UI asked for it after a user action.

// chatConversation loads a conversation that has chat actions (not an email thread).
func (c *Core) chatConversation(convID int64) (*store.Conversation, error) {
	conv, err := c.Store.GetConversation(c.ctx, convID)
	if err != nil {
		return nil, err
	} else if conv == nil || conv.Kind == store.KindStoryFeed {
		return nil, errors.New("no such conversation")
	} else if c.gmailAccount(conv) != nil {
		return nil, errors.New("email threads have their own actions")
	} else if _, _, ok := localmx.ParseRoomID(id.RoomID(conv.NativeID)); !ok {
		return nil, errors.New("this conversation is not a chat")
	}
	return conv, nil
}

// queueToNetwork hands a chat action to the connector when it takes it (supported), and reports
// the network's error. A conversation whose network is not running is changed locally only.
func (c *Core) queueToNetwork(convID int64, supported bool, build func(id.RoomID) *event.Event) error {
	if !supported {
		return nil
	}
	r, err := c.chatRoom(convID)
	if err != nil || r.portal == nil {
		return nil
	}
	if res := r.h.br.QueueMatrixEvent(c.ctx, build(r.roomID)); res.Error != nil {
		return res.Error
	}
	return nil
}

func (c *Core) muteChat(convID int64, muted bool) error {
	conv, err := c.chatConversation(convID)
	if err != nil {
		return err
	}
	// A share in the chat ends with it, sending the network's stop first (location-sharing.md "Sending").
	_ = c.stopLiveSharesWhere(func(s *liveShare) bool { return s.ConversationID == convID })
	f, err := c.features(convID)
	if err != nil {
		return err
	}
	if err = c.queueToNetwork(convID, f.NetworkMute, func(room id.RoomID) *event.Event { return localmx.MuteEvent(room, muted) }); err != nil {
		return err
	}
	if err = c.Store.SetConversationMuted(c.ctx, conv.ID, muted); err != nil {
		return err
	}
	(*sink)(c).ConversationChanged(c.ctx, conv.ID)
	return nil
}

func (c *Core) markChatUnread(convID int64) error {
	conv, err := c.chatConversation(convID)
	if err != nil {
		return err
	}
	f, err := c.features(convID)
	if err != nil {
		return err
	}
	if err = c.queueToNetwork(convID, f.NetworkMarkUnread, func(room id.RoomID) *event.Event { return localmx.MarkedUnreadEvent(room, true) }); err != nil {
		return err
	}
	anchor, _, err := c.Store.LatestIncomingItem(c.ctx, conv.ID)
	if err != nil {
		return err
	}
	if err = c.Store.RecordUnreadStart(c.ctx, conv.ID, anchor, conv.UnreadCount); err != nil {
		return err
	}
	(*sink)(c).ConversationChanged(c.ctx, conv.ID)
	return nil
}

// deleteChat deletes the chat on the network where it can, then removes it and its history here.
func (c *Core) deleteChat(convID int64) error {
	if mc, err := c.Store.GetConversation(c.ctx, convID); err == nil && mc != nil && mc.Network == muxai.Network {
		// The mux assistant chat lives only here: stop its turn, forget its cached history, then
		// remove it. The next muxai.open makes a fresh chat (mux-ai.md "Profile").
		c.forgetMuxAIChat(mc.ID)
		if err := c.Store.DeleteConversation(c.ctx, mc.ID); err != nil {
			return err
		}
		(*sink)(c).ConversationChanged(c.ctx, mc.ID)
		c.publish(map[string]any{"type": "conversation.deleted", "conversation_id": mc.ID})
		return nil
	}
	conv, err := c.chatConversation(convID)
	if err != nil {
		return err
	}
	f, err := c.features(convID)
	if err != nil {
		return err
	}
	person := conv.Kind == "dm" && conv.ThreadPersonID != nil && f.NetworkDeleteChat
	if person {
		if err = c.personActionPace(conv.Network, conv.AccountID); err != nil {
			return err
		}
	}
	if r, rerr := c.chatRoom(convID); rerr == nil && c.canCloseDM(r) {
		// Discord's connector has no delete-chat handler; mux closes the DM through its session.
		err = networks.CloseDM(c.ctx, r.conv.Network, r.login, r.portal.PortalKey)
	} else {
		err = c.queueToNetwork(convID, f.NetworkDeleteChat, func(room id.RoomID) *event.Event { return localmx.DeleteChatEvent(room) })
	}
	if person {
		c.logPersonNetworkAction(conv, ActionNetworkDeleteChat, err)
	}
	if err != nil {
		return err
	}
	if err = c.Store.DeleteConversation(c.ctx, conv.ID); err != nil {
		return err
	}
	(*sink)(c).ConversationChanged(c.ctx, conv.ID)
	c.publish(map[string]any{"type": "conversation.deleted", "conversation_id": conv.ID})
	return nil
}

// markUnreadFrom marks the conversation unread from one of its messages (views.md "Message actions"):
// the unread count becomes the messages from others from it on, at least one, and the message is the
// unread start. The network gets the whole chat marked unread where it takes that.
func (c *Core) markUnreadFrom(convID int64, nativeID string) (map[string]any, error) {
	conv, err := c.Store.GetConversation(c.ctx, convID)
	if err != nil {
		return nil, err
	} else if conv == nil {
		return nil, errors.New("no such conversation")
	}
	it, err := c.Store.ItemByNativeID(c.ctx, nativeID)
	if err != nil {
		return nil, err
	} else if it == nil || it.ConversationID != convID || it.RelationType != "" {
		return nil, errors.New("no such message in this conversation")
	}
	n, err := c.Store.IncomingFrom(c.ctx, convID, it.TS, it.ID)
	if err != nil {
		return nil, err
	}
	if n < 1 {
		n = 1
	}
	network := false
	if _, err := c.chatConversation(convID); err == nil {
		if f, err := c.features(convID); err == nil && f.NetworkMarkUnread {
			if err = c.queueToNetwork(convID, true, func(room id.RoomID) *event.Event { return localmx.MarkedUnreadEvent(room, true) }); err != nil {
				return nil, err
			}
			network = true
		}
	}
	if err = c.Store.RecordUnreadStart(c.ctx, convID, nativeID, n); err != nil {
		return nil, err
	}
	(*sink)(c).ConversationChanged(c.ctx, convID)
	return map[string]any{"unread_count": n, "network": network}, nil
}

// unreadFrom is the conversation's unread start, or "" (cleared by marking it read).
func (c *Core) unreadFrom(convID int64) string {
	anchor, _ := c.Store.UnreadStart(c.ctx, convID)
	return anchor
}

func (c *Core) unreadView(convID int64) (map[string]any, error) {
	conv, err := c.Store.GetConversation(c.ctx, convID)
	if err != nil || conv == nil {
		return nil, err
	}
	msg, err := c.Store.ItemByNativeID(c.ctx, c.unreadFrom(convID))
	if err != nil {
		return nil, err
	}
	var id int64
	if msg != nil {
		id = msg.ID
	}
	return map[string]any{"ok": true, "item_id": id, "unread_count": conv.UnreadCount}, nil
}

// deleteForMe removes one message from this device only.
func (c *Core) deleteForMe(convID int64, nativeID string) error {
	it, err := c.Store.ItemByNativeID(c.ctx, nativeID)
	if err != nil {
		return err
	} else if it == nil || it.ConversationID != convID || it.RelationType != "" {
		return errors.New("no such message in this conversation")
	}
	if err = c.Store.DeleteItemForMe(c.ctx, nativeID); err != nil {
		return err
	}
	_ = c.Store.RefreshConversationActivity(c.ctx, convID)
	(*sink)(c).ItemChanged(c.ctx, convID, nativeID)
	(*sink)(c).ConversationChanged(c.ctx, convID)
	return nil
}

// forward sends a copy of a message's content to another chat conversation as a new message.
func (c *Core) forward(fromNativeID string, toConvID int64, profileID string) (*store.Item, error) {
	src, err := c.Store.ItemByNativeID(c.ctx, fromNativeID)
	if err != nil {
		return nil, err
	} else if src == nil || src.RelationType != "" || src.Kind != "message" {
		return nil, errors.New("this message cannot be forwarded")
	}
	conv, err := c.chatConversation(toConvID)
	if err != nil {
		return nil, err
	}
	if err = c.chatSendAccess(conv, chatSendProfile(profileID)); err != nil {
		return nil, err
	}
	sticker := src.EventType == event.EventSticker.Type
	content := localmx.ForwardContent(src.Payload)
	if content == nil && sticker {
		var sc event.MessageEventContent
		if json.Unmarshal(src.Payload, &sc) == nil && sc.URL != "" {
			sc.RelatesTo, sc.NewContent, sc.Mentions = nil, nil, nil
			content = &sc
		}
	}
	if content == nil {
		return nil, errors.New("this message cannot be forwarded")
	}
	if content.URL != "" {
		// The copy points at the same stored file; it must still be on this device.
		if _, err = c.blobs.PathFor(content.URL); err != nil {
			return nil, errors.New("the file of this message is not on this device")
		}
	}
	return c.sendChatEvent(conv, localmx.MessageEvent(id.RoomID(conv.NativeID), content, sticker))
}

// handleChatActions routes the chat-action methods; ok is false for any other method.
func (c *Core) handleChatActions(method string, params json.RawMessage) (result any, ok bool, err error) {
	if method == "chat.blocking" {
		return c.handleChatBlocking(params)
	}
	if method == "chat.remove_connection" {
		p, err := parse[struct {
			ConversationID int64  `json:"conversation_id"`
			ProfileID      string `json:"profile_id"`
		}](params)
		if err != nil {
			return nil, true, err
		}
		return nil, true, c.removeConnection(p.ConversationID, p.ProfileID)
	}
	p, err := parse[struct {
		ConversationID   int64   `json:"conversation_id"`
		ConversationIDs  []int64 `json:"conversation_ids"`
		ToConversationID int64   `json:"to_conversation_id"`
		ProfileID        string  `json:"profile_id"`
		NativeID         string  `json:"native_id"`
		Muted            bool    `json:"muted"`
		FailedOnly       bool    `json:"failed_only"`
	}](params)
	if err != nil {
		return nil, true, err
	}
	switch method {
	case "chat.direct_seen":
		positions, err := c.reads.DirectSeen(c.ctx, p.ConversationIDs, p.ProfileID)
		return positions, true, err
	case "chat.mute":
		if len(p.ConversationIDs) == 0 {
			return nil, true, c.muteChat(p.ConversationID, p.Muted)
		}
		// A thread: every chat conversation of it; its email threads have no mute.
		for _, convID := range p.ConversationIDs {
			if _, err := c.chatConversation(convID); err != nil {
				continue
			}
			if err := c.muteChat(convID, p.Muted); err != nil {
				return nil, true, err
			}
		}
		return nil, true, nil
	case "chat.mark_unread":
		if err = c.markChatUnread(p.ConversationID); err != nil {
			return nil, true, err
		}
		res, err := c.unreadView(p.ConversationID)
		return res, true, err
	case "chat.delete":
		return nil, true, c.deleteChat(p.ConversationID)
	case "channel.mark_unread_from":
		res, err := c.markUnreadFrom(p.ConversationID, p.NativeID)
		return res, true, err
	case "channel.delete_for_me":
		if p.FailedOnly {
			if err := c.Store.DiscardFailedItem(c.ctx, p.ConversationID, p.NativeID); err != nil {
				return nil, true, err
			}
			_ = c.Store.RefreshConversationActivity(c.ctx, p.ConversationID)
			(*sink)(c).ItemChanged(c.ctx, p.ConversationID, p.NativeID)
			(*sink)(c).ConversationChanged(c.ctx, p.ConversationID)
			return nil, true, nil
		}
		return nil, true, c.deleteForMe(p.ConversationID, p.NativeID)
	case "channel.forward":
		res, err := c.forward(p.NativeID, p.ToConversationID, p.ProfileID)
		return res, true, err
	}
	return nil, false, nil
}
