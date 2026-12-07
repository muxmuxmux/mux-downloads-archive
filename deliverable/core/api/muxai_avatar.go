package api

import (
	_ "embed"

	"most/core/muxai"
	"most/core/people"
)

//go:embed mux-assistant-avatar-256.png
var muxAssistantAvatar []byte

// The assistant uses a local media URI, so the hub, profile, chat and notifications
// can render it through their regular avatar loaders.
func (c *Core) ensureMuxAssistantAvatar(conversationID int64) error {
	ctx := c.ctx
	hash, err := c.blobs.Put(muxAssistantAvatar)
	if err != nil {
		return err
	}
	avatar := string(c.blobs.URI(hash))
	identity, _, err := c.Store.EnsureIdentity(ctx, muxai.Network, muxai.HostAccountID, "")
	if err != nil {
		return err
	}
	if err := c.Store.SetIdentityName(ctx, identity, muxai.Title); err != nil {
		return err
	}
	if err := c.Store.SetIdentityAvatar(ctx, identity, avatar); err != nil {
		return err
	}
	if err := c.Store.AddConversationIdentity(ctx, conversationID, identity); err != nil {
		return err
	}
	person, err := people.Resolve(ctx, c.Store, identity)
	if err != nil {
		return err
	}
	if err := c.Store.SetConversationAvatar(ctx, conversationID, avatar); err != nil {
		return err
	}
	// The chat opens in the assistant's own channel, with a contact profile in its header.
	if err := c.Store.SetConversationThread(ctx, conversationID, "standalone", &person); err != nil {
		return err
	}
	c.Store.MarkThreadsDirty()
	return nil
}
