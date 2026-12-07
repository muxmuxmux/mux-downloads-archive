package api

import (
	"errors"
	"time"

	"most/core/sources/bitchat"
	"most/core/store"
)

func (c *Core) sendDirectBitchat(conv *store.Conversation, profileID, text string) (*store.Item, error) {
	node, in := c.bitchatNode()
	if in == nil || in.AccountID != conv.AccountID {
		in = &bitchat.Inbox{Store: c.Store, Sink: (*sink)(c), AccountID: conv.AccountID}
		node = nil
	}
	peer, private := in.PeerOfConversation(conv.NativeID)
	pieces := []string{text}
	switch {
	case private:
		pieces = bitchat.SplitPrivate(text)
	case conv.NativeID != in.MeshConversationID():
		return nil, errors.New("this Bitchat conversation cannot be sent to")
	case len(text) > bitchatMaxPublic:
		return nil, errors.New("a public Bitchat message holds at most 4000 bytes")
	}
	ctx := store.WithChatSend(c.ctx, store.ChatSendRoute{ProfileID: profileID, NativeID: conv.NativeID, Network: conv.Network})
	now := time.Now()
	var item *store.Item
	for i, piece := range pieces {
		id := bitchat.NewMessageID(nil)
		var err error
		item, err = in.Outgoing(ctx, conv.ID, id, piece, now.Add(time.Duration(i)*time.Millisecond), "pending")
		if err != nil {
			return nil, err
		}
		switch {
		case node == nil:
			c.setChatSendStatus(item.NativeID, "failed", "Bitchat is off")
		case private:
			node.SendPrivate(peer, id, piece)
		default:
			c.dispatchBitchatPublic(node, in, conv.ID, item.NativeID, piece)
		}
	}
	if item == nil {
		return nil, errors.New("empty message")
	}
	(*sink)(c).ConversationChanged(c.ctx, conv.ID)
	return c.Store.GetItem(c.ctx, item.ID)
}

func (c *Core) retryBitchat(conv *store.Conversation, item *store.Item) error {
	node, in := c.bitchatNode()
	if node == nil || in == nil || in.AccountID != conv.AccountID {
		c.setChatSendStatus(item.NativeID, "failed", "Bitchat is off")
		return nil
	}
	peer, private := in.PeerOfConversation(conv.NativeID)
	if !private && conv.NativeID != in.MeshConversationID() {
		return errors.New("the original Bitchat route is unavailable")
	}
	msgID := bitchat.NewMessageID(nil)
	nativeID := in.ItemID(msgID)
	claimed, err := c.claimChatSendRetry(item, nativeID)
	if err != nil || !claimed {
		return err
	}
	if private {
		// Bitchat's own durable outbox can resume this protocol intent with the very same ID.
		node.SendPrivate(peer, msgID, item.Summary)
		return nil
	}
	c.dispatchBitchatPublic(node, in, item.ConversationID, nativeID, item.Summary)
	return nil
}

func (c *Core) dispatchBitchatPublic(node *bitchat.Node, in *bitchat.Inbox, convID int64, nativeID, text string) {
	echoID, err := node.SendPublic(text)
	if err != nil {
		c.setChatSendStatus(nativeID, "failed", err.Error())
		return
	}
	echoNative := in.ItemID(echoID)
	if err = c.Store.CompleteChatSendWithEchoID(c.ctx, nativeID, echoNative); err != nil {
		c.setChatSendStatus(nativeID, "uncertain", "Delivery could not be confirmed")
		return
	}
	(*sink)(c).ItemChanged(c.ctx, convID, echoNative)
}
