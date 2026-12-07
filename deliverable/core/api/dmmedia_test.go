package api

import (
	"context"
	"testing"

	telegram "go.mau.fi/mautrix-telegram/pkg/connector"
	whatsapp "go.mau.fi/mautrix-whatsapp/pkg/connector"
	"go.mau.fi/mautrix-whatsapp/pkg/waid"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/event"
)

// capsByPortal answers fixed room features per portal ID, like a connector whose chats differ.
type capsByPortal struct {
	bridgev2.NetworkAPI
	caps map[networkid.PortalID]*event.RoomFeatures
}

func (c capsByPortal) GetCapabilities(_ context.Context, p *bridgev2.Portal) *event.RoomFeatures {
	return c.caps[p.ID]
}

// panicky is a connector that fails on any portal it is asked about.
type panicky struct{ bridgev2.NetworkAPI }

func dmPortal(id, receiver string, meta any) *bridgev2.Portal {
	return &bridgev2.Portal{Portal: &database.Portal{
		PortalKey: networkid.PortalKey{ID: networkid.PortalID(id), Receiver: networkid.UserLoginID(receiver)},
		RoomType:  database.RoomTypeDM, Metadata: meta,
	}}
}

func imageCaps() *event.RoomFeatures {
	return &event.RoomFeatures{File: event.FileFeatureMap{
		event.MsgImage: {MimeTypes: map[string]event.CapabilitySupportLevel{"image/jpeg": event.CapLevelFullySupported}},
	}}
}

// TestDMMediaForNewChat: a merged person's "WhatsApp · new chat" channel gets WhatsApp's 1:1 media
// from the pinned connector, so the composer is not left with emoji alone (views.md "Composer").
func TestDMMediaForNewChat(t *testing.T) {
	ctx := context.Background()
	mf := dmMediaFrom(ctx, &whatsapp.WhatsAppClient{}, "1", nil, dmPortal("", "1", &waid.PortalMetadata{}))
	if mf == nil {
		t.Fatal("WhatsApp 1:1 media: none")
	}
	for _, kind := range []string{"image", "video", "file", "voice"} {
		if mf.Kinds[kind] == nil {
			t.Errorf("WhatsApp 1:1 media lacks %q: %v", kind, mf.Kinds)
		}
	}
	if !mf.Location {
		t.Error("WhatsApp 1:1 media lacks location")
	}
}

// TestDMMediaPicksAListingChat: the first of the login's own 1:1s whose features list media wins;
// groups, other logins' chats and chats that list nothing are skipped.
func TestDMMediaPicksAListingChat(t *testing.T) {
	ctx := context.Background()
	client := capsByPortal{caps: map[networkid.PortalID]*event.RoomFeatures{
		"empty": {}, "group": imageCaps(), "other": imageCaps(), "good": imageCaps(),
	}}
	group := dmPortal("group", "1", nil)
	group.RoomType = database.RoomTypeDefault
	portals := []*bridgev2.Portal{dmPortal("empty", "1", nil), group, dmPortal("other", "2", nil), dmPortal("good", "1", nil)}
	mf := dmMediaFrom(ctx, client, "1", portals, nil)
	if mf == nil || mf.Kinds["image"] == nil {
		t.Fatalf("media: %+v", mf)
	}
	if mf := dmMediaFrom(ctx, client, "1", portals[:3], dmPortal("", "1", nil)); mf != nil {
		t.Errorf("nothing lists media for login 1, got %+v", mf)
	}
}

// TestDMMediaSurvivesConnectorPanics: a connector that fails on an unexpected portal yields no
// media rather than crashing the core; a connector that answers nothing yields empty features.
func TestDMMediaSurvivesConnectorPanics(t *testing.T) {
	ctx := context.Background()
	if mf := dmMediaFrom(ctx, panicky{}, "1", []*bridgev2.Portal{dmPortal("a", "1", nil)}, dmPortal("", "1", nil)); mf != nil {
		t.Errorf("panicking connector: %+v", mf)
	}
	// Telegram's zero client fails on a portal without its metadata; it must not take the core down.
	_ = dmMediaFrom(ctx, &telegram.TelegramClient{}, "1", nil, dmPortal("", "1", nil))
	if mf := mediaFeatures(nil); mf == nil || mf.offersAny() {
		t.Errorf("no room features: %+v", mf)
	}
}
