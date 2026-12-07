package api

import (
	"encoding/json"
	"errors"
	"fmt"

	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"most/core/localmx"
	"most/core/sources/github"
	"most/core/store"
)

func chatSendProfile(profileID string) string {
	if profileID == "" {
		return store.EverythingProfile
	}
	return profileID
}

func (c *Core) chatSendAccess(conv *store.Conversation, profileID string) error {
	if conv == nil || conv.Kind == store.KindStoryFeed {
		return errors.New("no such conversation")
	}
	if profileID == store.EverythingProfile {
		return nil
	}
	membership, err := c.reads.LoadMembership(c.ctx)
	if err != nil {
		return err
	}
	if !membership.In(conv, profileID) {
		return errors.New("this conversation is outside the active profile")
	}
	return nil
}

func (c *Core) sendDirectText(convID int64, profileID, text, replyTo string) (*store.Item, error) {
	if text == "" {
		return nil, errors.New("empty message")
	}
	conv, err := c.Store.GetConversation(c.ctx, convID)
	if err != nil {
		return nil, err
	}
	profileID = chatSendProfile(profileID)
	if err = c.chatSendAccess(conv, profileID); err != nil {
		return nil, err
	}
	var item *store.Item
	switch {
	case muxAIConversation(conv):
		return c.muxAISubmit(conv, profileID, text)
	case kdeconnectConversation(conv):
		item, err = c.sendDirectKDEText(conv, profileID, text)
	case bitchatConversation(conv):
		item, err = c.sendDirectBitchat(conv, profileID, text)
	case localsendConversation(conv):
		_, items, sendErr := c.localsendSendToChat(conv.ID, "", "", nil, text, profileID)
		if sendErr != nil {
			return nil, sendErr
		}
		item = items[0]
	case conv.Network == github.Network:
		item, err = c.sendGitHub(store.WithNativeSendProfile(c.ctx, profileID), conv, text, replyTo)
	case conv.Kind == "email_thread":
		acc := c.gmailAccount(conv)
		if acc == nil {
			return nil, errors.New("the original email account is unavailable")
		}
		item, err = acc.Reply(store.WithNativeSendProfile(c.ctx, profileID), conv.ID, text)
	case localmx.LoginOfAccount(conv.Network, conv.AccountID) != "":
		if _, _, valid := localmx.ParseRoomID(id.RoomID(conv.NativeID)); !valid {
			return c.sendText(convID, text, replyTo)
		}
		evt := localmx.TextEvent(id.RoomID(conv.NativeID), text, id.EventID(replyTo))
		item, err = c.sendDirectBridgeEvent(conv, profileID, evt)
	default:
		return c.sendText(convID, text, replyTo)
	}
	if err == nil {
		c.clearConversationDraft(convID)
	}
	return item, err
}

func (c *Core) sendDirectBridgeEvent(conv *store.Conversation, profileID string, evt *event.Event) (*store.Item, error) {
	bridgeID, key, valid := localmx.ParseRoomID(evt.RoomID)
	loginID := localmx.LoginOfAccount(bridgeID, conv.AccountID)
	if !valid || key.ID == "" || bridgeID != conv.Network || loginID == "" || (key.Receiver != "" && key.Receiver != loginID) {
		return nil, errors.New("this conversation has no exact chat route")
	}
	profileID = chatSendProfile(profileID)
	if err := c.chatSendAccess(conv, profileID); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(&evt.Content)
	if err != nil {
		return nil, err
	}
	mapped, _ := localmx.MapEvent(evt.Type.Type, raw, "")
	item := &store.Item{
		AccountID: conv.AccountID, ConversationID: conv.ID, Kind: "message", NativeID: string(evt.ID),
		EventType: evt.Type.Type, FromMe: true, TS: evt.Timestamp, Summary: mapped.Summary, Payload: raw,
		BlobRef: localmx.BlobHash(mapped.MediaURL), SendStatus: "pending",
	}
	room, routeErr := c.directBridgeRoute(conv)
	if routeErr != nil {
		item.SendStatus, item.SendError = "failed", routeErr.Error()
	}
	ctx := store.WithChatSend(c.ctx, store.ChatSendRoute{ProfileID: profileID, NativeID: conv.NativeID, Network: conv.Network})
	inserted, err := c.Store.InsertItem(ctx, item, false)
	if err != nil {
		return nil, err
	}
	if !inserted {
		return nil, errors.New("the chat send already exists")
	}
	(*sink)(c).ItemAdded(c.ctx, item, false)
	if room != nil {
		c.queueDirectChatEvent(room, evt)
	}
	return c.Store.GetItem(c.ctx, item.ID)
}

func (c *Core) directBridgeRoute(conv *store.Conversation) (*chatRoom, error) {
	// The repository's unkeyed group portals may otherwise select another linked login.
	bridgeID, key, valid := localmx.ParseRoomID(id.RoomID(conv.NativeID))
	loginID := localmx.LoginOfAccount(bridgeID, conv.AccountID)
	if !valid || key.ID == "" || bridgeID != conv.Network || loginID == "" || (key.Receiver != "" && key.Receiver != loginID) {
		return nil, errors.New("the original chat route is unavailable")
	}
	room, err := c.chatRoomFor(conv)
	if err != nil {
		return nil, err
	}
	if room.portal == nil || room.portal.MXID != room.roomID || room.login == nil ||
		room.login.ID != loginID || room.login.UserMXID != localmx.OwnerMXID ||
		room.login.Client == nil || !room.login.Client.IsLoggedIn() {
		return nil, errors.New("the original account is disconnected")
	}
	if room.portal.UserBlocked {
		return nil, errors.New("the original chat is blocked")
	}
	if key.Receiver == "" {
		links, err := room.h.br.DB.UserPortal.GetAllForUserInPortal(c.ctx, localmx.OwnerMXID, key)
		if err != nil {
			return nil, err
		}
		if len(links) != 1 || links[0].LoginID != loginID {
			return nil, errors.New("the original account is unavailable for this chat")
		}
	}
	return room, nil
}

func (c *Core) queueDirectChatEvent(room *chatRoom, evt *event.Event) {
	if res := room.h.br.QueueMatrixEvent(c.ctx, evt); res.Error != nil {
		// A queue error alone cannot establish non-delivery. A definite connector status, if
		// already received, wins over this fallback.
		c.setChatSendStatus(string(evt.ID), "uncertain", "Delivery could not be confirmed")
	}
}

func (c *Core) setChatSendStatus(nativeID, status, detail string) {
	convID, err := c.Store.SetItemSendStatus(c.ctx, nativeID, status, detail)
	if err != nil {
		c.log.Warn().Err(err).Msg("Could not save chat delivery state")
	} else if convID != 0 {
		(*sink)(c).ItemChanged(c.ctx, convID, nativeID)
	}
}

func (c *Core) claimChatSendRetry(item *store.Item, nextNativeID string) (bool, error) {
	claimed, err := c.Store.ClaimChatSendRetry(c.ctx, item, nextNativeID)
	if claimed {
		(*sink)(c).ItemChanged(c.ctx, item.ConversationID, nextNativeID)
	}
	return claimed, err
}

func (c *Core) retryChatSend(convID, itemID int64, profileID string, nativeAttempt int64) (*store.Item, error) {
	item, err := c.Store.GetItem(c.ctx, itemID)
	if err != nil {
		return nil, err
	}
	if item == nil || item.ConversationID != convID || !item.FromMe {
		return nil, errors.New("no such chat send")
	}
	conv, err := c.Store.GetConversation(c.ctx, convID)
	if err != nil {
		return nil, err
	}
	profileID = chatSendProfile(profileID)
	if err = c.chatSendAccess(conv, profileID); err != nil {
		return nil, err
	}
	if item.Kind == "email" || item.Kind == "github" {
		if item.ChatSendProfileID == "" || item.ChatSendProfileID != profileID || conv.AccountID != item.AccountID {
			return nil, errors.New("the original submission is unavailable in this profile")
		}
		if !item.CanRetrySend || nativeAttempt != item.NativeSendAttempt {
			return item, nil
		}
		if item.Kind == "email" {
			if acc := c.gmailByID(item.AccountID); acc != nil && acc.CanSend() {
				return acc.RetrySend(c.ctx, item, profileID)
			}
		} else if acc := c.githubAccount(conv); acc != nil {
			return acc.RetrySend(c.ctx, conv, item, profileID)
		}
		return nil, errors.New("the original account is unavailable")
	}
	if item.Kind != "message" {
		return nil, errors.New("no such chat send")
	}
	route, err := c.Store.ChatSendRoute(c.ctx, itemID)
	if err != nil {
		return nil, err
	}
	if route == nil || route.ProfileID != profileID || route.NativeID != conv.NativeID ||
		route.Network != conv.Network || item.AccountID != conv.AccountID {
		return nil, errors.New("the original chat route is unavailable in this profile")
	}
	if !item.CanRetrySend {
		return item, nil
	}
	switch {
	case kdeconnectConversation(conv):
		err = c.retryDirectKDESend(conv, item, route.TargetKey)
	case bitchatConversation(conv):
		err = c.retryBitchat(conv, item)
	case localsendConversation(conv):
		err = c.retryLocalSend(conv, item, route.TargetKey)
	default:
		err = c.retryDirectBridgeSend(conv, item)
	}
	if err != nil {
		return nil, err
	}
	return c.Store.GetItem(c.ctx, itemID)
}

func (c *Core) retryDirectBridgeSend(conv *store.Conversation, item *store.Item) error {
	room, err := c.directBridgeRoute(conv)
	if err != nil {
		c.setChatSendStatus(item.NativeID, "failed", err.Error())
		return nil
	}
	var content event.MessageEventContent
	if err = json.Unmarshal(item.Payload, &content); err != nil {
		return fmt.Errorf("the saved chat message could not be read: %w", err)
	}
	if item.BlobRef != "" {
		if _, err = c.blobs.PathFor(c.blobs.URI(item.BlobRef)); err != nil {
			c.setChatSendStatus(item.NativeID, "failed", "The saved attachment is unavailable")
			return nil
		}
	}
	evt := localmx.MessageEvent(room.roomID, &content, item.EventType == event.EventSticker.Type)
	claimed, err := c.claimChatSendRetry(item, string(evt.ID))
	if err == nil && claimed {
		c.queueDirectChatEvent(room, evt)
	}
	return err
}
