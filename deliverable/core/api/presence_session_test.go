package api

import (
	"context"
	"testing"

	"maunium.net/go/mautrix/bridgev2/networkid"

	"most/core/localmx"
	"most/core/presence"
	"most/core/store"
)

// TestConnectorBroadcastFollowsIncognito covers the connector-initiated exits of safety.md
// "Incognito and presence": session availability and automatic delivery receipts stop in global
// Incognito, receipts also stop in a chat kept in Incognito, and session availability does not
// depend on the app being on screen.
func TestConnectorBroadcastFollowsIncognito(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := context.Background()
	if err := c.Store.UpsertAccount(ctx, &store.Account{ID: "xmpp:alice@example.org", Kind: "chat", Network: "xmpp"}); err != nil {
		t.Fatal(err)
	}
	normal := networkid.PortalKey{ID: "dm:bob@example.net", Receiver: "alice@example.org"}
	kept := networkid.PortalKey{ID: "dm:eve@example.net", Receiver: "alice@example.org"}
	unknown := networkid.PortalKey{ID: "dm:carol@example.net", Receiver: "alice@example.org"}
	for _, key := range []networkid.PortalKey{normal, kept} {
		if _, _, err := c.Store.EnsureConversation(ctx, string(localmx.RoomIDFor("xmpp", key)), "xmpp:alice@example.org", "dm"); err != nil {
			t.Fatal(err)
		}
	}
	keptID, _, err := c.Store.ConversationIDByNativeID(ctx, string(localmx.RoomIDFor("xmpp", kept)))
	if err != nil {
		t.Fatal(err)
	}
	keptConv, err := c.Store.GetConversation(ctx, keptID)
	if err != nil {
		t.Fatal(err)
	}
	if err = c.Store.SetShowInIncognito(ctx, keptConv, true); err != nil {
		t.Fatal(err)
	}

	for _, visible := range []bool{false, true} {
		withPresence(c, false, visible)
		if !c.connectorMayBroadcast(presence.Session, "xmpp", networkid.PortalKey{}) {
			t.Fatalf("visible=%v: session availability refused outside Incognito", visible)
		}
		if !c.connectorMayBroadcast(presence.Receipt, "xmpp", normal) || !c.connectorMayBroadcast(presence.Receipt, "xmpp", unknown) {
			t.Fatalf("visible=%v: delivery receipt refused outside Incognito", visible)
		}
		if c.connectorMayBroadcast(presence.Receipt, "xmpp", kept) {
			t.Fatalf("visible=%v: delivery receipt sent in a chat kept in Incognito", visible)
		}

		withPresence(c, true, visible)
		for _, kind := range []presence.Kind{presence.Session, presence.Online, presence.Typing} {
			if c.connectorMayBroadcast(kind, "xmpp", networkid.PortalKey{}) {
				t.Fatalf("visible=%v: %s allowed in Incognito", visible, kind)
			}
		}
		for _, key := range []networkid.PortalKey{normal, kept, unknown} {
			if c.connectorMayBroadcast(presence.Receipt, "xmpp", key) {
				t.Fatalf("visible=%v: delivery receipt for %s sent in Incognito", visible, key.ID)
			}
		}
	}
}

// refreshConnectorBroadcast runs on every Incognito and visibility change, even before any
// bridge has started.
func TestRefreshConnectorBroadcastWithoutBridges(t *testing.T) {
	c, _ := newBareCore(t)
	c.refreshConnectorBroadcast()
}
