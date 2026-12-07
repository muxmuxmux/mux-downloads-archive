package localmx

import (
	"context"

	"go.mau.fi/whatsmeow/types"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/id"
)

// groupReadNetworks are the networks whose ghost read receipts name one reader and either an exact
// message or that reader's own read watermark (chat-networks.md "Group reader avatars"). Google
// Messages reads come from the "Read by" names on one message; Meta and Google Chat send a per-member
// watermark, which bridgev2 resolves to the latest message at or before it.
var groupReadNetworks = map[string]bool{
	"whatsapp": true, "signal": true, "telegram": true,
	"messenger": true, "instagram": true, "gmessages": true, "linkedin": true,
	"x": true, "line": true, "googlechat": true,
}

// ObserveGroupReadPosition records a provider-verified remote reader and target: a receipt's own
// message, or the latest message at or before that reader's own read watermark. Aggregate read
// status that names no reader never reaches it.
func (c *Connector) ObserveGroupReadPosition(ctx context.Context, roomID id.RoomID, target id.EventID, reader networkid.UserID) {
	if target == "" || reader == "" {
		return
	}
	bridge, key, ok := ParseRoomID(roomID)
	if !ok || bridge != c.BridgeID || key.Receiver == "" || key.ID == "" {
		return
	}
	switch c.Network {
	case "whatsapp":
		jid, err := types.ParseJID(string(key.ID))
		if err != nil || jid.Server != types.GroupServer {
			return
		}
	case "matrix":
		// The Matrix connector calls this itself, for public unthreaded receipts only.
	default:
		if !groupReadNetworks[c.Network] {
			return
		}
	}
	convID, account, err := c.Store.ConversationIDByNativeID(ctx, string(roomID))
	if err == nil && convID != 0 && account == AccountID(bridge, key.Receiver) {
		var changed bool
		changed, err = c.Store.AdvanceGroupReadPosition(ctx, convID, account, OwnerMXID.String(), c.FormatGhostMXID(reader).String(), target.String())
		if changed && err == nil {
			c.Sink.GroupSeenChanged(ctx, convID)
		}
	}
	if err != nil && ctx.Err() == nil {
		c.Log.Warn().Err(err).Msg("Failed to save the group read position")
	}
}

// MarkOwnReadUpTo records that someone read the user's messages up to a provider message, when the
// network does not say who (Telegram's group and channel read outbox). It only moves the user's own
// messages to read; it creates no reader avatar (chat-networks.md "Message features").
func (c *Connector) MarkOwnReadUpTo(ctx context.Context, key networkid.PortalKey, upTo networkid.MessageID) {
	room := RoomIDFor(c.BridgeID, key)
	convID, _, err := c.Store.ConversationIDByNativeID(ctx, string(room))
	if err != nil || convID == 0 {
		return
	}
	it, err := c.Store.ItemByNativeID(ctx, string(DeterministicEventID(room, key, upTo, "")))
	if err != nil || it == nil || it.ConversationID != convID {
		return
	}
	latest, err := c.Store.MarkOwnMessagesRead(ctx, convID, it.TS)
	if err == nil && latest != "" {
		c.Sink.ItemChanged(ctx, convID, latest)
	} else if err != nil && ctx.Err() == nil {
		c.Log.Warn().Err(err).Msg("Failed to mark own messages read")
	}
}
