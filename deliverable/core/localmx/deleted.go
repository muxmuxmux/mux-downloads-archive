package localmx

import (
	"context"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/event"

	"most/core/store"
)

func (c *Connector) deletionMediaExists(hash string) bool {
	if c.Blobs == nil {
		return false
	}
	_, err := c.Blobs.PathFor(c.Blobs.URI(hash))
	return err == nil
}

func (c *Connector) remoteDeletionContext(ctx context.Context, sender intentKind, redaction *event.RedactionEventContent, extra *bridgev2.MatrixSendExtra) context.Context {
	knownRevokes := c.Network == "whatsapp" || c.Network == "signal"
	// On these adapters delete-for-me has no actor. bridgev2 leaves the bot as its intent,
	// while revokes carry the actual actor. Expiration comes from the bot with its own reason.
	purge := redaction.Reason == "Message disappeared" || knownRevokes && sender == intentBot
	keep := knownRevokes && !purge && redaction.Reason == "" && !redaction.DontRenderPlaceholder &&
		extra != nil && extra.MessageMeta != nil && extra.MessageMeta.MXID == redaction.Redacts
	if keep && c.Network == "signal" {
		keep = c.CanKeepRevokedContent != nil && c.CanKeepRevokedContent(extra.MessageMeta.Metadata)
	}
	return store.WithMessageDeletion(ctx, c.BridgeID, keep, purge, c.deletionMediaExists)
}
