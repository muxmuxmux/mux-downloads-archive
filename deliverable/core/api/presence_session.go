package api

import (
	"maunium.net/go/mautrix/bridgev2/networkid"

	"most/core/localmx"
	"most/core/networks"
	"most/core/presence"
)

// Connector-initiated announcements (safety.md "Incognito and presence"): some connectors decide
// by themselves to send session availability or an automatic delivery receipt. They ask
// connectorMayBroadcast, and live sessions re-apply the answer when Incognito or the app's
// visibility changes.

// connectorMayBroadcast applies the gate to a connector's own send. chat, when set, is the
// receipt's chat: its Always use Incognito choice counts too, and a chat mux cannot look up is
// treated as Incognito.
func (c *Core) connectorMayBroadcast(kind presence.Kind, network string, chat networkid.PortalKey) bool {
	policy := c.receiptPolicy()
	if chat.ID != "" {
		policy.Incognito = policy.Incognito || c.chatForcesIncognito(network, chat)
	}
	state := presence.State{Incognito: policy.Incognito, SuppressRead: policy.SuppressRead,
		SuppressType: policy.SuppressType, Foreground: c.appVisible()}
	if kind == presence.Receipt && c.receiptsDisabled() {
		return false
	}
	return presence.MayBroadcast(kind, state)
}

// chatForcesIncognito reports whether the chat's own choice keeps it in Incognito.
func (c *Core) chatForcesIncognito(network string, chat networkid.PortalKey) bool {
	convID, _, err := c.Store.ConversationIDByNativeID(c.ctx, string(localmx.RoomIDFor(network, chat)))
	if err != nil {
		return true
	}
	if convID == 0 {
		// A chat mux has not stored yet has no saved choice.
		return false
	}
	conv, err := c.Store.GetConversation(c.ctx, convID)
	if err != nil || conv == nil {
		return true
	}
	policy, _ := c.chatPrivacy(conv)
	return policy.Incognito
}

// refreshConnectorBroadcast lets every live session that applies the gate itself re-apply it.
func (c *Core) refreshConnectorBroadcast() {
	c.mu.Lock()
	handles := make([]*bridgeHandle, 0, len(c.bridges))
	for _, h := range c.bridges {
		if h.running && h.br != nil {
			handles = append(handles, h)
		}
	}
	c.mu.Unlock()
	for _, h := range handles {
		for _, login := range h.br.GetAllCachedUserLogins() {
			if r, ok := login.Client.(networks.BroadcastRefresher); ok {
				r.RefreshBroadcast()
			}
		}
	}
}
