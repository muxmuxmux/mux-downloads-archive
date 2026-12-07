package api

import (
	"context"
	"encoding/json"
	"strings"

	"maunium.net/go/mautrix/event"

	"most/core/store"
)

// ChatState is a chat's room state that is not a message, shown in Chat info (views.md "Chat info").
type ChatState struct {
	Topic        string              `json:"topic,omitempty"`
	Disappearing *ChatDisappearing   `json:"disappearing,omitempty"`
	AdminsOnly   bool                `json:"admins_only,omitempty"`
	Pinned       []ChatPinnedMessage `json:"pinned"`
}

// ChatDisappearing is the chat's disappearing-message timer: "after_send" or "after_read".
type ChatDisappearing struct {
	Type    string `json:"type"`
	TimerMS int64  `json:"timer_ms"`
}

// ChatPinnedMessage is one pinned message, newest pin first. ItemID is 0 when it is not on this device.
type ChatPinnedMessage struct {
	EventID    string `json:"event_id"`
	ItemID     int64  `json:"item_id,omitempty"`
	SenderName string `json:"sender_name,omitempty"`
	FromMe     bool   `json:"from_me,omitempty"`
	Summary    string `json:"summary,omitempty"`
	TS         int64  `json:"ts,omitempty"`
}

func (c *Core) handleChatState(method string, params json.RawMessage) (any, bool, error) {
	if method != "conversation.chat_state" {
		return nil, false, nil
	}
	p, err := parse[struct {
		ConversationID int64  `json:"conversation_id"`
		ProfileID      string `json:"profile_id"`
	}](params)
	if err != nil {
		return nil, true, err
	}
	ctx := context.Background()
	conv, err := c.Store.GetConversation(ctx, p.ConversationID)
	if err != nil || conv == nil {
		return nil, true, err
	}
	if p.ProfileID != "" && p.ProfileID != store.EverythingProfile {
		membership, err := c.reads.LoadMembership(ctx)
		if err != nil || !membership.In(conv, p.ProfileID) {
			return nil, true, err
		}
	}
	st, err := chatStateOf(ctx, c.Store, conv)
	return st, true, err
}

// chatStateOf reads a chat conversation's stored room state (chat-networks.md "Chat state").
func chatStateOf(ctx context.Context, st *store.Store, conv *store.Conversation) (*ChatState, error) {
	out := &ChatState{Pinned: []ChatPinnedMessage{}}
	if !strings.HasPrefix(conv.NativeID, "!") {
		return out, nil
	}
	room := conv.NativeID
	read := func(typ string, v any) (bool, error) {
		s, err := st.GetState(ctx, room, typ, "")
		if err != nil || s == nil {
			return false, err
		}
		return json.Unmarshal(s.Content, v) == nil, nil
	}
	var topic event.TopicEventContent
	if _, err := read(event.StateTopic.Type, &topic); err != nil {
		return nil, err
	}
	out.Topic = strings.TrimSpace(topic.Topic)

	var timer struct {
		Type  string `json:"type"`
		Timer int64  `json:"timer"`
	}
	if ok, err := read(event.StateBeeperDisappearingTimer.Type, &timer); err != nil {
		return nil, err
	} else if ok && timer.Timer > 0 && timer.Type != "" && timer.Type != string(event.DisappearingTypeNone) {
		out.Disappearing = &ChatDisappearing{Type: timer.Type, TimerMS: timer.Timer}
	}

	var pl event.PowerLevelsEventContent
	if ok, err := read(event.StatePowerLevels.Type, &pl); err != nil {
		return nil, err
	} else if ok {
		out.AdminsOnly = pl.EventsDefault > pl.UsersDefault
	}

	var pins event.PinnedEventsEventContent
	if _, err := read(event.StatePinnedEvents.Type, &pins); err != nil {
		return nil, err
	}
	if len(pins.Pinned) > 0 {
		ids := make([]string, len(pins.Pinned))
		for i, e := range pins.Pinned {
			ids[i] = string(e)
		}
		items, err := st.ItemsByNativeIDs(ctx, ids)
		if err != nil {
			return nil, err
		}
		byID := map[string]*store.Item{}
		for _, it := range items {
			if it.ConversationID == conv.ID {
				byID[it.NativeID] = it
			}
		}
		// m.room.pinned_events lists the oldest pin first.
		for i := len(ids) - 1; i >= 0; i-- {
			pm := ChatPinnedMessage{EventID: ids[i]}
			if it := byID[ids[i]]; it != nil {
				pm.ItemID, pm.SenderName, pm.FromMe, pm.Summary, pm.TS = it.ID, it.SenderName, it.FromMe, it.Summary, it.TS
			}
			out.Pinned = append(out.Pinned, pm)
		}
	}
	return out, nil
}
