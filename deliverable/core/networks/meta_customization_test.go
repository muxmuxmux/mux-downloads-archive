//go:build !no_messenger || !no_instagram

package networks

import (
	"testing"

	"go.mau.fi/mautrix-meta/pkg/chatcustom"
)

func TestMetaCustomizationBecomesTheCoreEvent(t *testing.T) {
	if newMetaCustomization("messenger", &Settings{}) != nil {
		t.Fatal("no core callback, no observer")
	}
	var got ChatCustomizationEvent
	obs := newMetaCustomization("messenger", &Settings{ChatCustomization: func(e ChatCustomizationEvent) { got = e }})
	obs.ChatCustomized(t.Context(), nil, nil, chatcustom.Chat{
		Thread: &chatcustom.Thread{ThemeID: 55, BubbleColor: 0xFF0084FF, Emoji: "🔥"},
		Theme: &chatcustom.Theme{ID: 55, Label: "Ocean", FallbackColor: 0xFF000000, Gradient: []chatcustom.GradientColor{
			{Index: 0, Color: 0xFF112233}, {Index: 1, Color: 0xFF445566}, {Index: 0, Color: 0xFFFFFFFF, Type: 1}}},
	})
	if got.Network != "messenger" || got.Thread == nil || got.Thread.ThemeID != "55" || got.Thread.BubbleColor != "#0084FF" || got.Thread.QuickReaction != "🔥" {
		t.Fatalf("thread: %+v", got.Thread)
	}
	if got.Theme == nil || got.Theme.Label != "Ocean" || len(got.Theme.Colors) != 2 || got.Theme.Colors[1] != "#445566" {
		t.Fatalf("only the first gradient type is the background: %+v", got.Theme)
	}
	if th := metaTheme(chatcustom.Theme{ID: 1, FallbackColor: 0xFFABCDEF}); len(th.Colors) != 1 || th.Colors[0] != "#ABCDEF" {
		t.Fatalf("fallback colour: %+v", th)
	}
}
