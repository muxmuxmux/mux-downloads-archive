//go:build !no_messenger || !no_instagram

package networks

import (
	"context"
	"strconv"

	"go.mau.fi/mautrix-meta/pkg/chatcustom"
	"maunium.net/go/mautrix/bridgev2"
)

// metaCustomization adapts the Meta fork's read-only observer to the core's events.
type metaCustomization struct {
	network string
	chat    func(ChatCustomizationEvent)
	themes  func(ChatThemesEvent)
}

// newMetaCustomization is nil when the core takes neither event.
func newMetaCustomization(network string, s *Settings) chatcustom.Observer {
	if s == nil || (s.ChatCustomization == nil && s.ChatThemes == nil) {
		return nil
	}
	return &metaCustomization{network: network, chat: s.ChatCustomization, themes: s.ChatThemes}
}

func (m *metaCustomization) ChatCustomized(_ context.Context, login *bridgev2.UserLogin, portal *bridgev2.Portal, chat chatcustom.Chat) {
	if m.chat != nil {
		m.chat(metaChatEvent(m.network, login, portal, chat))
	}
}

func (m *metaCustomization) ThemesSeen(_ context.Context, login *bridgev2.UserLogin, themes []chatcustom.Theme) {
	if m.themes == nil || len(themes) == 0 {
		return
	}
	evt := ChatThemesEvent{Network: m.network, Login: login}
	for _, t := range themes {
		evt.Themes = append(evt.Themes, metaTheme(t))
	}
	m.themes(evt)
}

func metaChatEvent(network string, login *bridgev2.UserLogin, portal *bridgev2.Portal, chat chatcustom.Chat) ChatCustomizationEvent {
	evt := ChatCustomizationEvent{Network: network, Login: login, Portal: portal, Nicknames: chat.Nicknames, NicknamesFull: chat.NicknamesFull}
	if t := chat.Thread; t != nil {
		evt.Thread = &ChatThread{BubbleColor: HexColor(t.BubbleColor), QuickReaction: t.Emoji}
		if t.ThemeID != 0 {
			evt.Thread.ThemeID = strconv.FormatInt(t.ThemeID, 10)
		}
	}
	if chat.Theme != nil {
		theme := metaTheme(*chat.Theme)
		evt.Theme = &theme
	}
	return evt
}

// metaTheme keeps the gradient stops of the theme's first gradient type, top to bottom, or its
// fallback colour. Which gradient type is the chat background is [unverified].
func metaTheme(t chatcustom.Theme) ChatTheme {
	out := ChatTheme{ID: strconv.FormatInt(t.ID, 10), Label: t.Label,
		IncomingTextColor: HexColor(t.IncomingTextColor), OutgoingTextColor: HexColor(t.MessageTextColor)}
	for _, stop := range t.Gradient {
		if stop.Type != t.Gradient[0].Type {
			break
		}
		if c := HexColor(stop.Color); c != "" {
			out.Colors = append(out.Colors, c)
		}
	}
	if len(out.Colors) == 0 {
		if c := HexColor(t.FallbackColor); c != "" {
			out.Colors = []string{c}
		}
	}
	return out
}
