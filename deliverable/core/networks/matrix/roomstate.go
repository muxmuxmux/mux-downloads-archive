//go:build goolm

package matrix

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/bridgev2/simplevent"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"
)

// Room tags, unread marks and push-rule mutes set in other clients (matrix.md "Conversations").
// They reach the conversation through the owner's localmx intent (TagRoom, MarkUnread, MuteRoom).
// Unread marks and mutes are applied only when they change: the first sync applies what is set and
// clears nothing, so a choice the user made in mux stays until the same setting changes in another
// client. Tags are passed on every time; localmx applies only a changed network tag. Nothing is
// written back to the homeserver.

// Account data types read from the sync.
const (
	pushRulesType           = "m.push_rules"
	tagType                 = "m.tag"
	markedUnreadType        = "m.marked_unread"
	markedUnreadUnstable    = "com.famedly.marked_unread"
	pushActionNotify        = "notify"
	pushConditionEventMatch = "event_match"
)

// contentJSON is an event's content as JSON, as the server sent it when known.
func contentJSON(evt *event.Event) []byte {
	if len(evt.Content.VeryRaw) > 0 {
		return evt.Content.VeryRaw
	}
	data, _ := json.Marshal(&evt.Content)
	return data
}

// appliesChange reports whether a setting that went from was to now is applied: always when it
// changed, except that the first sync never clears one.
func appliesChange(was, now, initial bool) bool {
	return was != now && (now || !initial)
}

// setFlag records a per-room flag, keeping only set ones.
func setFlag(m *map[id.RoomID]bool, roomID id.RoomID, on bool) {
	if on {
		if *m == nil {
			*m = map[id.RoomID]bool{}
		}
		(*m)[roomID] = true
	} else {
		delete(*m, roomID)
	}
}

// roomTag is the network tag an m.tag content gives the room: Favourite, else Low priority, else
// none.
func roomTag(content []byte) (event.RoomTag, bool) {
	var v struct {
		Tags map[event.RoomTag]json.RawMessage `json:"tags"`
	}
	if json.Unmarshal(content, &v) != nil {
		return "", false
	}
	for _, tag := range []event.RoomTag{event.RoomTagFavourite, event.RoomTagLowPriority} {
		if _, ok := v.Tags[tag]; ok {
			return tag, true
		}
	}
	return "", true
}

// handleRoomAccountData applies a joined room's tag and unread mark from this sync. The tag goes to
// TagRoom whenever m.tag arrives ("" clears it); localmx keeps the room's last network tag and
// changes the chat only when it changes. An unread mark is applied only when it changed.
func (c *MatrixClient) handleRoomAccountData(key networkid.PortalKey, roomID id.RoomID, events []*event.Event, initial bool) {
	var tag *event.RoomTag
	var stable, unstable *bool
	for _, evt := range events {
		if evt == nil {
			continue
		}
		switch evt.Type.Type {
		case tagType:
			if t, ok := roomTag(contentJSON(evt)); ok {
				tag = &t
			}
		case markedUnreadType, markedUnreadUnstable:
			var v struct {
				Unread bool `json:"unread"`
			}
			if json.Unmarshal(contentJSON(evt), &v) == nil {
				if evt.Type.Type == markedUnreadType {
					stable = &v.Unread
				} else {
					unstable = &v.Unread
				}
			}
		}
	}
	if tag != nil {
		t := *tag
		c.queueLocal(key, func(ctx context.Context, dp bridgev2.MatrixAPI, room id.RoomID) error {
			return dp.TagRoom(ctx, room, t, t != "")
		})
	}
	unread := stable
	if unread == nil {
		unread = unstable
	}
	if unread == nil {
		return
	}
	c.mu.Lock()
	meta := c.meta()
	mark := appliesChange(meta.MarkedUnread[roomID], *unread, initial)
	setFlag(&meta.MarkedUnread, roomID, *unread)
	c.mu.Unlock()
	if mark {
		on := *unread
		c.queueLocal(key, func(ctx context.Context, dp bridgev2.MatrixAPI, room id.RoomID) error {
			return dp.MarkUnread(ctx, room, on)
		})
	}
}

// pushRuleMutes reads the rooms an m.push_rules event mutes: an enabled room rule, or an enabled
// override rule whose only condition matches the room ID, that does not notify. Server default
// rules (IDs starting with ".") are skipped.
func pushRuleMutes(content []byte) map[id.RoomID]bool {
	type rule struct {
		RuleID     string            `json:"rule_id"`
		Enabled    *bool             `json:"enabled"`
		Actions    []json.RawMessage `json:"actions"`
		Conditions []struct {
			Kind    string `json:"kind"`
			Key     string `json:"key"`
			Pattern string `json:"pattern"`
		} `json:"conditions"`
	}
	var v struct {
		Global struct {
			Override []rule `json:"override"`
			Room     []rule `json:"room"`
		} `json:"global"`
	}
	if json.Unmarshal(content, &v) != nil {
		return nil
	}
	silent := func(r rule) bool {
		if strings.HasPrefix(r.RuleID, ".") || (r.Enabled != nil && !*r.Enabled) {
			return false
		}
		for _, a := range r.Actions {
			var s string
			if json.Unmarshal(a, &s) == nil && s == pushActionNotify {
				return false
			}
		}
		return true
	}
	out := map[id.RoomID]bool{}
	for _, r := range v.Global.Room {
		if strings.HasPrefix(r.RuleID, "!") && silent(r) {
			out[id.RoomID(r.RuleID)] = true
		}
	}
	for _, r := range v.Global.Override {
		if len(r.Conditions) != 1 || !silent(r) {
			continue
		}
		cond := r.Conditions[0]
		if cond.Kind == pushConditionEventMatch && cond.Key == "room_id" && strings.HasPrefix(cond.Pattern, "!") && !strings.ContainsAny(cond.Pattern, "*?") {
			out[id.RoomID(cond.Pattern)] = true
		}
	}
	return out
}

// handlePushRules mutes the rooms whose mute rule appeared and unmutes those whose rule went away
// since the last m.push_rules this login saw. The first one mutes only.
func (c *MatrixClient) handlePushRules(evt *event.Event, initial bool) {
	now := pushRuleMutes(contentJSON(evt))
	if now == nil {
		return
	}
	c.mu.Lock()
	meta := c.meta()
	first := initial || !meta.PushRulesSeen
	var mute, unmute []id.RoomID
	for roomID := range now {
		if appliesChange(meta.PushMuted[roomID], true, first) {
			mute = append(mute, roomID)
		}
	}
	for roomID := range meta.PushMuted {
		if !now[roomID] && !first {
			unmute = append(unmute, roomID)
		}
	}
	meta.PushMuted, meta.PushRulesSeen = nil, true
	for roomID := range now {
		setFlag(&meta.PushMuted, roomID, true)
	}
	c.mu.Unlock()
	for _, roomID := range mute {
		c.queueLocal(c.portalKey(roomID), func(ctx context.Context, dp bridgev2.MatrixAPI, room id.RoomID) error {
			return dp.MuteRoom(ctx, room, event.MutedForever)
		})
	}
	for _, roomID := range unmute {
		c.queueLocal(c.portalKey(roomID), func(ctx context.Context, dp bridgev2.MatrixAPI, room id.RoomID) error {
			return dp.MuteRoom(ctx, room, bridgev2.Unmuted)
		})
	}
}

// forgetRoom drops what is kept about a room the account left.
func (c *MatrixClient) forgetRoom(roomID id.RoomID) {
	c.mu.Lock()
	defer c.mu.Unlock()
	meta := c.meta()
	delete(meta.MarkedUnread, roomID)
	delete(meta.Invites, roomID)
}

// queueLocal runs fn with the owner's localmx intent in the room's event queue, after anything
// queued before it (such as the chat's creation). A room without a conversation is skipped.
func (c *MatrixClient) queueLocal(key networkid.PortalKey, fn func(ctx context.Context, dp bridgev2.MatrixAPI, room id.RoomID) error) {
	login := c.login
	c.queue(&simplevent.ChatInfoChange{EventMeta: simplevent.EventMeta{
		Type: bridgev2.RemoteEventChatInfoChange, PortalKey: key, Timestamp: time.Now(),
		Sender: bridgev2.EventSender{IsFromMe: true, SenderLogin: login.ID, Sender: GhostID(c.ownID())},
		PreHandleFunc: func(ctx context.Context, portal *bridgev2.Portal) {
			if portal == nil || portal.MXID == "" || login.User == nil {
				return
			}
			dp := login.User.DoublePuppet(ctx)
			if dp == nil {
				return
			}
			if err := fn(ctx, dp, portal.MXID); err != nil {
				c.log.Warn().Err(err).Msg("Failed to apply a Matrix room setting")
			}
		},
	}})
}
