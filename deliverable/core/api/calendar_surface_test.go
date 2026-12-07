package api

import (
	"encoding/json"
	"testing"
	"time"

	"most/core/sources/devicecalendar"
	"most/core/store"
)

// An event enters the inbox at its first alert, every alert posts its reminder, and the row sorts
// by the event's start above earlier chat activity; each daily occurrence has its own alerts
// (calendar-meetings.md "Surfacing" and "Event reminders").
func TestCalendarSurfacesAtAlertsAndSortsByStart(t *testing.T) {
	c, events := newBareCore(t)
	ctx := c.ctx
	now := time.Now().UnixMilli()
	const minute = int64(60_000)
	const day = 24 * 60 * minute

	// A chat message from a minute ago.
	if err := c.Store.UpsertAccount(ctx, &store.Account{ID: "telegram:me", Network: "telegram", Kind: "chat"}); err != nil {
		t.Fatal(err)
	}
	chat, _, err := c.Store.EnsureConversation(ctx, "chat-1", "telegram:me", "dm")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = c.Store.InsertItem(ctx, &store.Item{AccountID: "telegram:me", ConversationID: chat, Kind: "message",
		NativeID: "m1", TS: now - minute, Summary: "Hi"}, false); err != nil {
		t.Fatal(err)
	}

	// A weekday series at the same time each day, with 10- and 5-minute alerts: yesterday's
	// occurrence, today's starting in 3 minutes (both alerts due), and tomorrow's.
	start := now + 3*minute
	req := devicecalendar.Request{
		Network: "androidcalendar", WindowStart: now - 7*day, WindowEnd: now + 7*day,
		Calendars: []devicecalendar.Calendar{
			{ID: "1", AccountName: "me@example.com", AccountType: "com.google", Name: "Family", Owner: "me@example.com", Access: 700, Visible: true},
		},
		Instances: []devicecalendar.Instance{
			{EventID: "7", CalendarID: "1", Begin: start - day, End: start - day + 30*minute, Title: "Pickup", Recurring: true},
			{EventID: "7", CalendarID: "1", Begin: start, End: start + 30*minute, Title: "Pickup", Recurring: true},
			{EventID: "7", CalendarID: "1", Begin: start + day, End: start + day + 30*minute, Title: "Pickup", Recurring: true},
		},
		Reminders: map[string][]int{"7": {10, 5}},
	}
	var res devicecalendar.Result
	if err = json.Unmarshal(call(t, c, "calendar.device_sync", req), &res); err != nil || res.Events != 3 {
		t.Fatalf("sync: %+v %v", res, err)
	}

	// Each occurrence has both alerts, at its own start.
	prefs, err := c.Store.Prefs(ctx, devicecalendar.PrefScope)
	if err != nil {
		t.Fatal(err)
	}
	alerts, err := c.eventReminders(prefs, start-day-20*minute, start+day+minute)
	if err != nil {
		t.Fatal(err)
	}
	dues := map[int64]bool{}
	for _, r := range alerts {
		dues[r.due] = true
	}
	for _, at := range []int64{start - day, start, start + day} {
		if !dues[at-10*minute] || !dues[at-5*minute] {
			t.Errorf("the occurrence at %d lacks its 10- or 5-minute alert: %v", at, dues)
		}
	}

	// Both of today's alerts are due: each posts a reminder.
	if err = c.Store.SetPref(ctx, devicecalendar.PrefScope, "reminded_until", itoa64(start-11*minute)); err != nil {
		t.Fatal(err)
	}
	c.fireCalendar()
	var minutes []float64
	for _, e := range events() {
		if e["type"] == "event.reminder" {
			minutes = append(minutes, e["minutes"].(float64))
		}
	}
	if len(minutes) != 2 {
		t.Fatalf("both due alerts post a reminder: %v", minutes)
	}

	// The event row is at the top of the inbox, sorted by today's start, with that occurrence previewed.
	rows, err := c.Store.ListThreads(ctx, store.HubFilter{})
	if err != nil || len(rows) < 2 {
		t.Fatalf("threads: %d, %v", len(rows), err)
	}
	top := rows[0]
	if top.ConversationKind != store.ConversationKindEvent || top.LastActivityTS != start ||
		top.PreviewEvent == nil || top.PreviewEvent.Start != start {
		t.Fatalf("the event sorts first by its start %d: %+v", start, top)
	}

	// Tomorrow's occurrence has not surfaced; the timer wakes at its 10-minute alert.
	if next, _ := c.Store.NextEventSurface(ctx, now); next != start+day-10*minute {
		t.Errorf("next surface %d, want tomorrow's first alert %d", next, start+day-10*minute)
	}
}
