//go:build !no_telegram

package networks

import (
	"context"
	"fmt"
	"strings"

	telegram "go.mau.fi/mautrix-telegram/pkg/connector"
	"go.mau.fi/mautrix-telegram/pkg/connector/ids"
	"go.mau.fi/mautrix-telegram/pkg/gotd/tg"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"
)

// telegramLookObserver turns a group's or channel's theme and wallpaper into a chat customization
// (chat-networks.md "Chat customizations"), or is nil when the core takes none.
func telegramLookObserver(s *Settings) telegram.ChatLookObserver {
	if s == nil || s.ChatCustomization == nil {
		return nil
	}
	publish := s.ChatCustomization
	return func(_ context.Context, login *bridgev2.UserLogin, portal *bridgev2.Portal, look telegram.ChatLook) {
		publish(telegramLookEvent(login, portal, look))
	}
}

func telegramHex(c int) string { return fmt.Sprintf("#%06X", c&0xFFFFFF) }

// telegramLookEvent: a chat without theme or wallpaper clears the stored one.
func telegramLookEvent(login *bridgev2.UserLogin, portal *bridgev2.Portal, look telegram.ChatLook) ChatCustomizationEvent {
	evt := ChatCustomizationEvent{Network: "telegram", Login: login, Portal: portal, Thread: &ChatThread{}}
	if len(look.Background) == 0 && len(look.Bubble) == 0 {
		return evt
	}
	theme := ChatTheme{Label: look.ThemeEmoticon}
	for _, c := range look.Background {
		theme.Colors = append(theme.Colors, telegramHex(c))
	}
	var bubble string
	if n := len(look.Bubble); n > 0 {
		bubble = telegramHex(look.Bubble[n-1])
	}
	// The theme's identity is what it draws, so a changed wallpaper replaces the stored one.
	theme.ID = "tg:" + look.ThemeEmoticon + ":" + strings.Join(theme.Colors, ",") + ":" + bubble
	evt.Thread.ThemeID, evt.Thread.BubbleColor = theme.ID, bubble
	evt.Theme = &theme
	return evt
}

// telegramFetchDMLook reads a direct chat's theme and wallpaper from the peer's full profile, one
// users.getFullUser, only when the user opens the chat (chat-networks.md "Telegram").
func telegramFetchDMLook(ctx context.Context, login *bridgev2.UserLogin, portalID networkid.PortalID) (ChatCustomizationEvent, error) {
	peer, userID, _, err := ids.ParsePortalID(portalID)
	if err != nil || peer != ids.PeerTypeUser || userID <= 0 {
		return ChatCustomizationEvent{}, fmt.Errorf("this is not a Telegram direct chat")
	}
	client, ok := login.Client.(*telegram.TelegramClient)
	if !ok || client.ScopedStore == nil {
		return ChatCustomizationEvent{}, fmt.Errorf("Telegram is not connected")
	}
	if ids.UserLoginIDToUserID(login.ID) == ids.MakeUserID(userID) {
		return ChatCustomizationEvent{}, fmt.Errorf("this is your own Telegram chat")
	}
	hash, err := client.ScopedStore.GetAccessHash(ctx, peer, userID)
	if err != nil {
		return ChatCustomizationEvent{}, err
	}
	api, err := telegramAPI(login)
	if err != nil {
		return ChatCustomizationEvent{}, err
	}
	res, err := api.UsersGetFullUser(ctx, &tg.InputUser{UserID: userID, AccessHash: hash})
	if err != nil {
		return ChatCustomizationEvent{}, err
	}
	if res.FullUser.ID != userID {
		return ChatCustomizationEvent{}, fmt.Errorf("Telegram returned a different profile")
	}
	return telegramLookEvent(login, nil, client.UserChatLook(ctx, &res.FullUser)), nil
}
