package api

import (
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"most/core/sources/devicecalendar"
	"most/core/store"
)

const calendarNoticeScope = "calendar.pending_reminders"

type calendarNotice struct {
	ID      int64 `json:"item_id"`
	Start   int64 `json:"start_ts"`
	Minutes int   `json:"minutes"`
}

func (n calendarNotice) key() string {
	return fmt.Sprintf("%d/%d/%d", n.ID, n.Start, n.Minutes)
}

func (c *Core) calendarNoticeEvent(item *store.Item, p *devicecalendar.Payload, n calendarNotice, now int64) (map[string]any, error) {
	if item.TS != n.Start || p.Cancelled || p.SelfStatus == "declined" || max(p.End, item.TS+1) <= now {
		return nil, nil
	}
	// Alerts follow the calendar account. Assigning an attendee's chat to another profile
	// does not change the work calendar's schedule.
	owner := &store.Conversation{AccountID: item.AccountID, Kind: store.ConversationKindEvent}
	delivery, _, err := c.deliveryOf(c.ctx, owner, time.UnixMilli(now), false)
	if err != nil || delivery.Level < store.LevelSilent {
		return nil, err
	}
	return map[string]any{
		"type": "event.reminder", "category": "calendar", "notice_key": n.key(),
		"item_id": item.ID, "delivery": delivery.Level.String(),
		"due_ts":          n.Start - int64(n.Minutes)*time.Minute.Milliseconds(),
		"conversation_id": item.ConversationID, "title": p.Title, "start_ts": item.TS, "end_ts": p.End,
		"all_day": p.AllDay, "location": p.Location, "join_url": p.JoinURL, "join_kind": p.JoinKind,
		"minutes": n.Minutes,
	}, nil
}

// pendingCalendarNotices recovers notices emitted while Android's foreground service was starting.
func (c *Core) pendingCalendarNotices() ([]map[string]any, error) {
	calendarFireMu.Lock()
	defer calendarFireMu.Unlock()
	pending, err := c.Store.Prefs(c.ctx, calendarNoticeScope)
	if err != nil {
		return nil, err
	}
	prefs, err := c.Store.Prefs(c.ctx, devicecalendar.PrefScope)
	if err != nil {
		return nil, err
	}
	now := time.Now().UnixMilli()
	out := []map[string]any{}
	for key, raw := range pending {
		var n calendarNotice
		var event map[string]any
		if json.Unmarshal([]byte(raw), &n) == nil && key == n.key() {
			it, err := c.Store.GetItem(c.ctx, n.ID)
			if err != nil {
				return nil, err
			}
			var p devicecalendar.Payload
			if it != nil && it.Kind == "event" && json.Unmarshal(it.Payload, &p) == nil &&
				notifies(prefs, p.CalendarID) && slices.Contains(p.Reminders, n.Minutes) {
				event, err = c.calendarNoticeEvent(it, &p, n, now)
				if err != nil {
					return nil, err
				}
			}
		}
		if event != nil {
			out = append(out, event)
		} else if err = c.Store.SetPref(c.ctx, calendarNoticeScope, key, ""); err != nil {
			return nil, err
		}
	}
	return out, nil
}
