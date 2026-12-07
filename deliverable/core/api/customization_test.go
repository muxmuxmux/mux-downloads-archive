package api

import (
	"context"
	"encoding/json"
	"testing"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"

	"most/core/localmx"
	"most/core/networks"
)

// A chat's customizations are stored as room state, merged update by update, and passed to the UI
// with the features; the per-chat preference turns the theme off (chat-networks.md "Chat
// customizations").
func TestChatCustomizationReachesFeatures(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := context.Background()
	key := networkid.PortalKey{ID: "1001", Receiver: "42"}
	room := localmx.RoomIDFor("messenger", key)
	account := localmx.AccountID("messenger", "42")
	conv, _, err := c.Store.EnsureConversation(ctx, room.String(), account, "group")
	if err != nil {
		t.Fatal(err)
	}
	alice, _, err := c.Store.EnsureIdentity(ctx, "messenger", "7", "")
	if err != nil {
		t.Fatal(err)
	}
	bob, _, _ := c.Store.EnsureIdentity(ctx, "messenger", "8", "")
	portal := &bridgev2.Portal{Portal: &database.Portal{PortalKey: key}}
	login := &bridgev2.UserLogin{UserLogin: &database.UserLogin{ID: "42"}}
	features := func() *ChatCustomization {
		t.Helper()
		var f Features
		if err := json.Unmarshal(call(t, c, "channel.features", map[string]any{"conversation_id": conv}), &f); err != nil {
			t.Fatal(err)
		}
		return f.Customization
	}
	if got := features(); got != nil {
		t.Fatalf("a chat without customizations has none: %+v", got)
	}

	c.onChatCustomization(networks.ChatCustomizationEvent{Network: "messenger", Login: login, Portal: portal,
		Thread:    &networks.ChatThread{ThemeID: "55", BubbleColor: "#0084FF", QuickReaction: "🔥"},
		Nicknames: map[networkid.UserID]string{"7": "Al", "8": "Bobby"}, NicknamesFull: true})
	got := features()
	if got == nil || got.QuickReaction != "🔥" || got.Theme == nil || got.Theme.BubbleColor != "#0084FF" ||
		len(got.Theme.Colors) != 1 || !got.UseNetworkTheme || got.Nicknames[alice] != "Al" || got.Nicknames[bob] != "Bobby" {
		t.Fatalf("stored customizations: %+v", got)
	}

	// The theme catalogue arrives later and colours the chat that names it.
	c.onChatThemes(networks.ChatThemesEvent{Network: "messenger", Login: login,
		Themes: []networks.ChatTheme{{ID: "55", Label: "Ocean", Colors: []string{"#112233", "#445566"}}}})
	if got = features(); got.Theme.Label != "Ocean" || len(got.Theme.Colors) != 2 || got.Theme.BubbleColor != "#0084FF" {
		t.Fatalf("catalogue theme: %+v", got.Theme)
	}

	// A partial member update changes only the members it names; an empty nickname clears one.
	c.onChatCustomization(networks.ChatCustomizationEvent{Network: "messenger", Login: login, Portal: portal,
		Nicknames: map[networkid.UserID]string{"8": ""}})
	if got = features(); got.Nicknames[alice] != "Al" || got.Nicknames[bob] != "" || got.QuickReaction != "🔥" {
		t.Fatalf("partial nickname update: %+v", got)
	}

	call(t, c, "prefs.set", map[string]any{"conversation_id": conv, "key": networkThemePref, "value": "off"})
	if got = features(); got.UseNetworkTheme || got.Theme == nil {
		t.Fatalf("the chat's theme is turned off but still described: %+v", got)
	}

	// A full member list without nicknames and a chat row without customizations clear them.
	c.onChatCustomization(networks.ChatCustomizationEvent{Network: "messenger", Login: login, Portal: portal,
		Thread: &networks.ChatThread{}, Nicknames: map[networkid.UserID]string{"7": ""}, NicknamesFull: true})
	if got = features(); got != nil {
		t.Fatalf("cleared customizations: %+v", got)
	}
}

// Opening a chat reads nothing for a group or for a network without a per-chat theme read.
func TestOpenedChatLookSkipsChatsWithoutARead(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := context.Background()
	group, _, err := c.Store.EnsureConversation(ctx, localmx.RoomIDFor("telegram", networkid.PortalKey{ID: "chat:1"}).String(), "telegram:1", "group")
	if err != nil {
		t.Fatal(err)
	}
	dm, _, err := c.Store.EnsureConversation(ctx, localmx.RoomIDFor("slack", networkid.PortalKey{ID: "T1-D1", Receiver: "T1-U1"}).String(), "slack:T1-U1", "dm")
	if err != nil {
		t.Fatal(err)
	}
	for _, conv := range []int64{group, dm, 0} {
		var res struct {
			Changed bool `json:"changed"`
		}
		if err := json.Unmarshal(call(t, c, "conversation.opened_look", map[string]any{"conversation_id": conv}), &res); err != nil || res.Changed {
			t.Fatalf("conversation %d: %+v %v", conv, res, err)
		}
	}
}
