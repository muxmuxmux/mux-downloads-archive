package networks

import (
	"fmt"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"
)

// Chat customizations a connector delivers (chat-networks.md "Chat customizations").

// ChatTheme is one theme of a network's catalogue, with colours as #RRGGBB.
type ChatTheme struct {
	ID                string   `json:"id"`
	Label             string   `json:"label,omitempty"`
	Colors            []string `json:"colors,omitempty"`
	IncomingTextColor string   `json:"incoming_text_color,omitempty"`
	OutgoingTextColor string   `json:"outgoing_text_color,omitempty"`
}

// ChatThread is what one chat row says about how the chat is drawn.
type ChatThread struct {
	ThemeID       string
	BubbleColor   string
	QuickReaction string
}

// ChatCustomizationEvent is one portal's customizations from one update. Thread is nil when the
// update carried no chat row; Nicknames is nil when it carried no member. NicknamesFull says that
// Nicknames covers every member, so members missing from it have none. An empty nickname is none.
type ChatCustomizationEvent struct {
	Network       string
	Login         *bridgev2.UserLogin
	Portal        *bridgev2.Portal
	Thread        *ChatThread
	Theme         *ChatTheme
	Nicknames     map[networkid.UserID]string
	NicknamesFull bool
}

// ChatThemesEvent is a batch of theme catalogue rows of one login.
type ChatThemesEvent struct {
	Network string
	Login   *bridgev2.UserLogin
	Themes  []ChatTheme
}

// HexColor turns a LightSpeed colour integer into #RRGGBB, or "" for none. A value with an alpha
// byte is 0xAARRGGBB; a fully transparent one is none. [unverified] against a live known theme.
func HexColor(v int64) string {
	u := uint64(v) & 0xFFFFFFFF
	if u == 0 {
		return ""
	}
	if u > 0xFFFFFF && u>>24 == 0 {
		return ""
	}
	return fmt.Sprintf("#%06X", u&0xFFFFFF)
}
