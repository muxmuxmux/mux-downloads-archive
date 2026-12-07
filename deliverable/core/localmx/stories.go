package localmx

import (
	"context"
	"encoding/json"
	"maunium.net/go/mautrix/bridgev2/networkid"

	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"most/core/store"
)

func (c *Connector) isStoryRoom(roomID id.RoomID) bool {
	if c.Network != "whatsapp" {
		return false
	}
	bridge, portal, ok := ParseRoomID(roomID)
	return ok && bridge == c.BridgeID && portal.ID == "status@broadcast"
}

// Save verified story content and relations in the bridge's private portal. The connector still
// gets the original event ID for deduplication, edits, deletions and explicit seen receipts.
func (c *Connector) saveStoryEvent(ctx context.Context, evt *event.Event, raw json.RawMessage, m Mapped) (bool, error) {
	if m.RelationType != "" && m.RelationType != "edit" && m.RelationType != "redaction" {
		return false, nil
	}
	body := raw
	if m.RelationType == "edit" {
		body = NewContentOf(raw)
	}
	if m.RelationType != "redaction" && m.Kind != store.KindPending {
		var content msgContent
		if evt.Type != event.EventMessage || json.Unmarshal(body, &content) != nil {
			return false, nil
		}
		switch content.MsgType {
		case "m.text", "m.image", "m.video":
		default:
			return false, nil
		}
	}
	var sender *int64
	if m.RelationType != "redaction" {
		ghost, ok := c.ParseGhostMXID(evt.Sender)
		if !ok || ghost == "" {
			return false, nil
		}
		identity, err := c.ensureIdentity(ctx, ghost)
		if err != nil {
			return false, err
		}
		sender = &identity
	}
	convID, account, err := c.conversationFor(ctx, evt.RoomID, store.KindStoryFeed)
	if err != nil || convID == 0 {
		return false, err
	}
	kind := store.KindStory
	if m.Kind == store.KindPending {
		kind = store.KindPending
	}
	blob := blobHash(m.MediaURL)
	if m.RelationType == "edit" {
		target, err := c.Store.ItemByNativeID(ctx, m.RelatesTo)
		if err != nil {
			return false, err
		}
		if target != nil && target.ConversationID == convID && target.Kind == store.KindPending {
			item, err := c.Store.ResolvePending(ctx, m.RelatesTo, kind, evt.Type.Type, m.Summary, body, blob, false)
			if item != nil && c.StoriesChanged != nil {
				c.StoriesChanged()
			}
			return item != nil, err
		}
	}
	it := &store.Item{
		AccountID: account, ConversationID: convID, Kind: kind, NativeID: string(evt.ID),
		EventType: evt.Type.Type, SenderIdentityID: sender, TS: evt.Timestamp,
		Summary: m.Summary, Payload: raw, BlobRef: blob, RelatesTo: m.RelatesTo, RelationType: m.RelationType,
	}
	inserted, err := c.Store.InsertItem(ctx, it, false)
	if inserted && kind == store.KindStory && c.StoriesChanged != nil {
		c.StoriesChanged()
	}
	return inserted, err
}

// StoryAccount resolves the exact receiving login and ignores updates before
// the account exists locally or after it has been removed.
func (c *Connector) StoryAccount(ctx context.Context, loginID networkid.UserLoginID) string {
	if loginID == "" {
		return ""
	}
	accountID := AccountID(c.BridgeID, loginID)
	if account, err := c.Store.GetAccount(ctx, accountID); err == nil && account != nil {
		return accountID
	}
	return ""
}
