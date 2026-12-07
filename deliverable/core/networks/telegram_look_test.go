//go:build !no_telegram

package networks

import (
	"testing"

	telegram "go.mau.fi/mautrix-telegram/pkg/connector"
)

func TestTelegramLookBecomesAChatTheme(t *testing.T) {
	evt := telegramLookEvent(nil, nil, telegram.ChatLook{ThemeEmoticon: "🌊", Background: []int{0x112233, 0x445566}, Bubble: []int{0xFF8800, 0x0084FF}})
	if evt.Network != "telegram" || evt.Theme == nil || evt.Thread == nil || evt.Thread.ThemeID != evt.Theme.ID ||
		evt.Thread.BubbleColor != "#0084FF" || len(evt.Theme.Colors) != 2 || evt.Theme.Colors[0] != "#112233" || evt.Theme.Label != "🌊" {
		t.Fatalf("event: %+v theme %+v", evt.Thread, evt.Theme)
	}
	other := telegramLookEvent(nil, nil, telegram.ChatLook{ThemeEmoticon: "🌊", Background: []int{0x000000}})
	if other.Theme.ID == evt.Theme.ID {
		t.Fatal("a different wallpaper is a different theme")
	}
	if none := telegramLookEvent(nil, nil, telegram.ChatLook{ThemeEmoticon: "🌊"}); none.Thread == nil || none.Theme != nil || none.Thread.ThemeID != "" {
		t.Fatalf("a chat with no colours clears its look: %+v", none)
	}
	if telegramLookObserver(&Settings{}) != nil {
		t.Fatal("no core callback, no observer")
	}
}
