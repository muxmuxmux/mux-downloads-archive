package api

import (
	"context"
	"encoding/json"
	"maps"
	"strings"
	"sync"
	"time"

	"maunium.net/go/mautrix/id"

	"most/core/localmx"
	"most/core/networks"
	"most/core/store"
)

// Chat customizations (chat-networks.md "Chat customizations"): what a connector delivers is kept
// as the room state customizationState and shown with the conversation's features.

// customizationState is the room state type that keeps a chat's customizations.
const customizationState = "io.mux.chat_customization"

// networkThemePref is the per-chat preference that turns the network's theme off ("off").
const networkThemePref = "network_theme"

// themeStateKey is the source state key of one theme of an account's catalogue.
func themeStateKey(network, themeID string) string {
	prefix := network
	if network == "messenger" || network == "instagram" {
		prefix = "meta"
	}
	return prefix + ".theme." + themeID
}

// storedCustomization is the content of customizationState. Nicknames are keyed by the member's
// network user ID.
type storedCustomization struct {
	ThemeID       string              `json:"theme_id,omitempty"`
	Theme         *networks.ChatTheme `json:"theme,omitempty"`
	BubbleColor   string              `json:"bubble_color,omitempty"`
	QuickReaction string              `json:"quick_reaction,omitempty"`
	Nicknames     map[string]string   `json:"nicknames,omitempty"`
}

// ChatCustomization is what the UI gets with a conversation's features.
type ChatCustomization struct {
	Theme           *CustomizationTheme `json:"theme,omitempty"`
	UseNetworkTheme bool                `json:"use_network_theme"`
	QuickReaction   string              `json:"quick_reaction,omitempty"`
	// Nicknames maps a member's identity ID to the nickname set in the chat.
	Nicknames map[int64]string `json:"nicknames,omitempty"`
}

// CustomizationTheme is a chat's theme as the UI draws it; colours are #RRGGBB.
type CustomizationTheme struct {
	Colors            []string `json:"colors,omitempty"`
	BubbleColor       string   `json:"bubble_color,omitempty"`
	IncomingTextColor string   `json:"incoming_text_color,omitempty"`
	OutgoingTextColor string   `json:"outgoing_text_color,omitempty"`
	Label             string   `json:"label,omitempty"`
}

var customizationMu sync.Mutex

// onChatCustomization merges one update into the chat's stored customizations.
func (c *Core) onChatCustomization(e networks.ChatCustomizationEvent) {
	if e.Portal == nil || e.Network == "" {
		return
	}
	roomID := e.Portal.MXID
	if roomID == "" {
		roomID = localmx.RoomIDFor(e.Network, e.Portal.PortalKey)
	}
	changed, err := c.applyChatCustomization(c.ctx, roomID, e)
	if err != nil {
		c.log.Warn().Err(err).Str("network", e.Network).Msg("Failed to store chat customization")
		return
	}
	if !changed {
		return
	}
	if convID, _, err := c.Store.ConversationIDByNativeID(c.ctx, string(roomID)); err == nil && convID != 0 {
		c.publish(map[string]any{"type": "conversation.customization_changed", "conversation_id": convID})
	}
}

func (c *Core) applyChatCustomization(ctx context.Context, roomID id.RoomID, e networks.ChatCustomizationEvent) (bool, error) {
	customizationMu.Lock()
	defer customizationMu.Unlock()
	st, err := c.Store.GetState(ctx, string(roomID), customizationState, "")
	if err != nil {
		return false, err
	}
	var cur storedCustomization
	if st != nil {
		_ = json.Unmarshal(st.Content, &cur)
	}
	next := mergeCustomization(cur, e)
	before, _ := json.Marshal(cur)
	after, err := json.Marshal(next)
	if err != nil || (st != nil && string(before) == string(after)) {
		return false, err
	}
	if st == nil && string(after) == "{}" {
		return false, nil
	}
	return true, c.Store.PutState(ctx, &store.StateEvent{RoomID: string(roomID), Type: customizationState,
		Sender: string(localmx.BotMXID(e.Network)), Content: after, TS: c.now().UnixMilli()})
}

// mergeCustomization applies one update: a chat row replaces the chat-level fields, a full member
// list replaces the nicknames, and a partial one changes only the members it names.
func mergeCustomization(cur storedCustomization, e networks.ChatCustomizationEvent) storedCustomization {
	next := cur
	if t := e.Thread; t != nil {
		next.ThemeID, next.BubbleColor, next.QuickReaction = t.ThemeID, t.BubbleColor, t.QuickReaction
		next.Theme = nil
		if e.Theme != nil && e.Theme.ID == t.ThemeID {
			theme := *e.Theme
			next.Theme = &theme
		}
	}
	if e.Nicknames != nil {
		nicks := map[string]string{}
		if !e.NicknamesFull {
			maps.Copy(nicks, cur.Nicknames)
		}
		for userID, nick := range e.Nicknames {
			if nick = strings.TrimSpace(nick); nick == "" {
				delete(nicks, string(userID))
			} else {
				nicks[string(userID)] = nick
			}
		}
		next.Nicknames = nicks
		if len(nicks) == 0 {
			next.Nicknames = nil
		}
	}
	return next
}

// onChatThemes keeps an account's theme catalogue rows for the chats that name them.
func (c *Core) onChatThemes(e networks.ChatThemesEvent) {
	if e.Login == nil || e.Network == "" {
		return
	}
	account := localmx.AccountID(e.Network, e.Login.ID)
	for _, t := range e.Themes {
		if t.ID == "" {
			continue
		}
		if err := c.Store.SetSourceStateJSON(c.ctx, account, themeStateKey(e.Network, t.ID), t); err != nil {
			c.log.Warn().Err(err).Str("network", e.Network).Msg("Failed to store chat theme")
			return
		}
	}
	c.publish(map[string]any{"type": "conversation.customization_changed", "conversation_id": 0})
}

// chatCustomization reads a conversation's customizations for the UI, or nil when it has none.
func (c *Core) chatCustomization(ctx context.Context, conv *store.Conversation) *ChatCustomization {
	if conv == nil || conv.NativeID == "" {
		return nil
	}
	st, err := c.reads.GetState(ctx, conv.NativeID, customizationState, "")
	if err != nil || st == nil {
		return nil
	}
	var stored storedCustomization
	if json.Unmarshal(st.Content, &stored) != nil {
		return nil
	}
	network := conv.Network
	if network == "" {
		network, _, _ = strings.Cut(conv.AccountID, ":")
	}
	out := &ChatCustomization{QuickReaction: stored.QuickReaction, UseNetworkTheme: true}
	theme := stored.Theme
	if theme == nil && stored.ThemeID != "" {
		var known networks.ChatTheme
		if ok, err := c.reads.SourceStateJSON(ctx, conv.AccountID, themeStateKey(network, stored.ThemeID), &known); err == nil && ok {
			theme = &known
		}
	}
	if theme != nil || stored.BubbleColor != "" {
		out.Theme = &CustomizationTheme{BubbleColor: stored.BubbleColor}
		if theme != nil {
			out.Theme.Colors, out.Theme.Label = theme.Colors, theme.Label
			out.Theme.IncomingTextColor, out.Theme.OutgoingTextColor = theme.IncomingTextColor, theme.OutgoingTextColor
		}
		if len(out.Theme.Colors) == 0 && stored.BubbleColor != "" {
			out.Theme.Colors = []string{stored.BubbleColor}
		}
		if out.Theme.BubbleColor == "" && len(out.Theme.Colors) > 0 {
			out.Theme.BubbleColor = out.Theme.Colors[len(out.Theme.Colors)-1]
		}
		if scope, err := c.reads.ConversationScope(ctx, conv.ID); err == nil {
			if prefs, err := c.reads.Prefs(ctx, scope); err == nil && prefs[networkThemePref] == "off" {
				out.UseNetworkTheme = false
			}
		}
	}
	if len(stored.Nicknames) > 0 {
		native := make([]string, 0, len(stored.Nicknames))
		for userID := range stored.Nicknames {
			native = append(native, userID)
		}
		ids, err := c.reads.IdentityIDsByNative(ctx, network, native)
		if err == nil {
			for userID, nick := range stored.Nicknames {
				if identityID := ids[userID]; identityID != 0 {
					if out.Nicknames == nil {
						out.Nicknames = map[int64]string{}
					}
					out.Nicknames[identityID] = nick
				}
			}
		}
	}
	if out.Theme == nil && out.QuickReaction == "" && out.Nicknames == nil {
		return nil
	}
	return out
}

// lookRecheck is how long a DM's look stays fresh before opening the chat reads it again
// (chat-networks.md "Telegram").
const lookRecheck = 24 * time.Hour

// lookTried remembers when each DM's look was last read this session, so a failed or unchanged
// read is not repeated on every opening.
var lookTried = struct {
	mu sync.Mutex
	at map[string]time.Time
}{at: map[string]time.Time{}}

// openedChatLook reads an opened DM's theme and wallpaper from the network when its network offers
// that read, at most once a day per chat, under the network's profile-read pacing. It reports
// whether the stored look changed. A paced or skipped read is not an error.
func (c *Core) openedChatLook(ctx context.Context, convID int64) (bool, error) {
	conv, err := c.reads.GetConversation(ctx, convID)
	if err != nil || conv == nil || conv.Kind != "dm" {
		return false, err
	}
	network, login, account, portalID, err := c.directProfilePeer(ctx, convID)
	if err != nil || network == nil || network.FetchChatLook == nil || login == nil {
		return false, err
	}
	now := c.now()
	if st, err := c.reads.GetState(ctx, conv.NativeID, customizationState, ""); err != nil {
		return false, err
	} else if st != nil && now.Sub(time.UnixMilli(st.TS)) < lookRecheck {
		return false, nil
	}
	key := account + "\x00" + conv.NativeID
	lookTried.mu.Lock()
	if at, ok := lookTried.at[key]; ok && now.Sub(at) < lookRecheck {
		lookTried.mu.Unlock()
		return false, nil
	}
	lookTried.mu.Unlock()
	if network.ID == "telegram" {
		release, err := c.startTelegramProfileRead(ctx)
		if err != nil {
			return false, nil
		}
		defer release()
	}
	lookTried.mu.Lock()
	lookTried.at[key] = now
	lookTried.mu.Unlock()
	fetchCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	evt, err := network.FetchChatLook(fetchCtx, login, portalID)
	if err != nil {
		if network.ID == "telegram" {
			c.telegramFlood(c.ctx, c.graph, err, networks.Graph)
		}
		return false, err
	}
	evt.Network = network.ID
	changed, err := c.applyChatCustomization(ctx, id.RoomID(conv.NativeID), evt)
	if err == nil && changed {
		c.publish(map[string]any{"type": "conversation.customization_changed", "conversation_id": convID})
	}
	return changed, err
}
