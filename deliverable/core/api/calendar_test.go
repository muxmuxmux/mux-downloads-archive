package api

import (
	"encoding/json"
	"testing"
	"time"

	"most/core/sources/devicecalendar"
	"most/core/store"
)

// The phone calendar through the API: a sync, the calendar settings, and event reminders that are
// on by default, can be set globally or per calendar, and fire once with Join (calendar-meetings.md).
func TestCalendarAPI(t *testing.T) {
	c, events := newBareCore(t)
	now := time.Now().UnixMilli()
	const minute = int64(60_000)
	req := devicecalendar.Request{
		Network: "androidcalendar", WindowStart: now - 30*24*60*minute, WindowEnd: now + 14*24*60*minute,
		Calendars: []devicecalendar.Calendar{
			{ID: "1", AccountName: "me@gmail.com", AccountType: "com.google", Name: "Personal", Owner: "me@gmail.com", Access: 700, Visible: true},
			{ID: "2", AccountName: "me@gmail.com", AccountType: "com.google", Name: "Holidays", Access: 200, Visible: true},
			{ID: "3", AccountName: "me@work.com", AccountType: "com.google", Name: "Work", Owner: "me@work.com", Access: 700, Visible: true},
		},
		Instances: []devicecalendar.Instance{
			// Starts in 5 minutes, with a 10-minute reminder (already due) and a 1-minute one.
			{EventID: "2", CalendarID: "1", Begin: now + 5*minute, End: now + 35*minute, Title: "Team sync",
				Description: "https://teams.microsoft.com/l/meetup-join/19%3ameeting_abc%40thread.v2/0"},
			// Declined: never reminds.
			{EventID: "4", CalendarID: "1", Begin: now + 6*minute, End: now + 16*minute, Title: "Declined thing", SelfStatus: 2},
			// On the work calendar, starting in 3 minutes with a 5-minute reminder.
			{EventID: "5", CalendarID: "3", Begin: now + 3*minute, End: now + 30*minute, Title: "Standup"},
		},
		Reminders: map[string][]int{"2": {10, 1}, "4": {10}, "5": {5}},
	}
	var res devicecalendar.Result
	if err := json.Unmarshal(call(t, c, "calendar.device_sync", req), &res); err != nil || res.Events != 3 {
		t.Fatalf("sync: %+v %v", res, err)
	}

	var settings CalendarSettings
	_ = json.Unmarshal(call(t, c, "calendar.settings", nil), &settings)
	if !settings.Reminders || len(settings.Calendars) != 3 || !settings.Calendars[0].On || settings.Calendars[1].On || !settings.Calendars[0].Notify {
		t.Fatalf("settings: %+v", settings)
	}
	_ = json.Unmarshal(call(t, c, "calendar.set_calendar", map[string]any{"id": "2", "on": true}), &settings)
	if !settings.Calendars[1].On {
		t.Errorf("switched on: %+v", settings)
	}

	// With no stored choice, the future personal alert is scheduled normally.
	c.fireCalendar()
	if next := c.nextCalendarDue(); next != now+4*minute {
		t.Fatalf("next reminder with default settings = %d, want %d", next, now+4*minute)
	}
	_ = json.Unmarshal(call(t, c, "calendar.set_reminders", map[string]any{"on": false}), &settings)
	if settings.Reminders || settings.Calendars[0].Notify || c.nextCalendarDue() != 0 {
		t.Fatalf("explicit global off: %+v", settings)
	}

	// A due alert is suppressed while reminders are explicitly off.
	_ = c.Store.SetPref(c.ctx, devicecalendar.PrefScope, "reminded_until", itoa64(now-6*minute))
	c.fireCalendar()
	if n := countType(events(), "event.reminder"); n != 0 {
		t.Fatalf("reminders while off: %d", n)
	}
	// Turned on for the work calendar only, from now: its 5-minute reminder (due 2 minutes ago)
	// does not fire, and nothing of the personal calendar is due.
	_ = json.Unmarshal(call(t, c, "calendar.set_notify", map[string]any{"id": "3", "on": true}), &settings)
	if !settings.Calendars[2].Notify || settings.Calendars[0].Notify {
		t.Fatalf("per-calendar notify: %+v", settings)
	}
	if next := c.nextCalendarDue(); next != 0 {
		t.Errorf("every event has surfaced and no reminder is still due: next %d", next)
	}
	_ = c.Store.SetPref(c.ctx, devicecalendar.PrefScope, "reminded_until", itoa64(now-6*minute))
	c.fireCalendar()
	var fired []map[string]any
	for _, e := range events() {
		if e["type"] == "event.reminder" {
			fired = append(fired, e)
		}
	}
	if len(fired) != 1 || fired[0]["title"] != "Standup" {
		t.Fatalf("only the work calendar reminds: %+v", fired)
	}

	// Globally on, with the work calendar switched off: the personal 10-minute reminder fires once,
	// with its Join link; the declined event does not remind.
	_ = json.Unmarshal(call(t, c, "calendar.set_notify", map[string]any{"id": "3", "on": false}), &settings)
	_ = json.Unmarshal(call(t, c, "calendar.set_reminders", map[string]any{"on": true}), &settings)
	if !settings.Reminders || !settings.Calendars[0].Notify || settings.Calendars[2].Notify {
		t.Fatalf("global reminders with a calendar off: %+v", settings)
	}
	_ = c.Store.SetPref(c.ctx, devicecalendar.PrefScope, "reminded_until", itoa64(now-6*minute))
	c.fireCalendar()
	c.fireCalendar()
	fired = nil
	for _, e := range events() {
		if e["type"] == "event.reminder" {
			fired = append(fired, e)
		}
	}
	if len(fired) != 2 || fired[1]["title"] != "Team sync" || fired[1]["join_kind"] != "teams" || fired[1]["minutes"] != float64(10) {
		t.Fatalf("fired: %+v", fired)
	}

	// Enable reminders for shown calendars without changing a hidden calendar’s override.
	call(t, c, "calendar.set_calendar", map[string]any{"id": "2", "on": false})
	call(t, c, "calendar.set_notify", map[string]any{"id": "2", "on": false})
	call(t, c, "calendar.set_reminders", map[string]any{"on": false})
	if err := json.Unmarshal(call(t, c, "calendar.enable_all_reminders", nil), &settings); err != nil {
		t.Fatal(err)
	}
	if !settings.Reminders || !settings.Calendars[0].Notify || settings.Calendars[1].Notify || !settings.Calendars[2].Notify {
		t.Fatalf("enable reminders for shown calendars: %+v", settings)
	}
}

func countType(evts []map[string]any, typ string) int {
	n := 0
	for _, e := range evts {
		if e["type"] == typ {
			n++
		}
	}
	return n
}

func itoa64(n int64) string { b, _ := json.Marshal(n); return string(b) }

func TestCalendarParticipantChatsRejectInactiveProfile(t *testing.T) {
	c, _ := newBareCore(t)
	payload := map[string]any{"profile_id": store.EverythingProfile, "emails": []string{"fixture@example.com"}}
	if callErr(c, "calendar.participant_chats", payload) == "" {
		t.Fatal("requested profile bypassed active profile")
	}
	payload["profile_id"] = store.GlobalProfile
	if raw := call(t, c, "calendar.participant_chats", payload); string(raw) != "{}" {
		t.Fatalf("unmatched addresses should return an empty object: %s", raw)
	}
}
