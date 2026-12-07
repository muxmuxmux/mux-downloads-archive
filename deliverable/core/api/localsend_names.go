package api

import "most/core/sources/localsend"

// Refresh names only for existing chats. Seeing a new nearby device is not permission to create a chat.
func (c *Core) refreshLocalSendDeviceNames() {
	l := &c.localsend
	l.mu.Lock()
	defer l.mu.Unlock()
	peer, in := l.peer, l.inbox
	if peer == nil || in == nil {
		return
	}
	for _, d := range peer.Devices() {
		id, account, err := c.Store.ConversationIDByNativeID(c.ctx, in.ConversationID(d.Fingerprint))
		if err != nil || id == 0 || account != in.AccountID || d.Alias == "" {
			continue
		}
		if !d.Authenticated {
			reviewed, err := c.Store.LocalSendTrust(c.ctx, peer.Fingerprint(), d.Fingerprint)
			if err != nil || reviewed != "" {
				continue
			}
		}
		if c.updateLocalSendDeviceName(in, d, id) {
			c.markPeopleDirty()
		}
	}
}

func (c *Core) updateLocalSendDeviceName(in *localsend.Inbox, d localsend.Device, id int64) bool {
	conv, err := c.Store.GetConversation(c.ctx, id)
	if err != nil || conv == nil || conv.Title == d.Alias {
		return false
	}
	if _, _, err = in.Conversation(c.ctx, d); err != nil {
		return false
	}
	(*sink)(c).ConversationChanged(c.ctx, id)
	return true
}
