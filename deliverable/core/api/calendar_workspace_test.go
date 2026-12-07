package api

import (
	"encoding/json"
	"testing"
	"time"

	"most/core/sources/devicecalendar"
	"most/core/store"
)

func TestCalendarWorkspaceProfileSettings(t *testing.T) {
	c, _ := newBareCore(t)
	req := devicecalendar.Request{
		Network: devicecalendar.NetworkAndroid,
		Calendars: []devicecalendar.Calendar{
			{ID: "1", AccountName: "alice@example.com", AccountType: "test", Name: "Personal", Access: 700, Visible: true},
			{ID: "2", AccountName: "alice@example.com", AccountType: "test", Name: "Sports", Access: 200, Visible: true},
			{ID: "3", AccountName: "bob@example.com", AccountType: "test", Name: "Work", Access: 700, Visible: true},
			{ID: "4", AccountName: "bob@example.com", AccountType: "test", Name: "Projects", Access: 600, Visible: true},
			{ID: "5", AccountName: "holidays@example.com", AccountType: "test", Name: "Holidays", Access: 200, Visible: false},
		},
	}
	call(t, c, "calendar.device_sync", req)
	work, err := c.Store.CreateProfile(c.ctx, "Work", "", "")
	if err != nil {
		t.Fatal(err)
	}
	id := devicecalendar.AccountID(req.Network, "test", "bob@example.com")
	if err := c.Store.SetAccountMember(c.ctx, work.ID, id, true); err != nil {
		t.Fatal(err)
	}
	read := func(method, profile, calendar string, shown bool) calendarWorkspace {
		t.Helper()
		var got calendarWorkspace
		if err := json.Unmarshal(call(t, c, method, map[string]any{
			"profile_id": profile, "id": calendar, "on": shown,
		}), &got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	global := read("calendar.workspace", store.GlobalProfile, "", false)
	if len(global.Calendars) != 3 || global.DefaultID != "1" || global.Calendars[2].Shown {
		t.Fatalf("Global calendars: %+v", global)
	}
	workView := read("calendar.workspace", work.ID, "", false)
	if len(workView.Calendars) != 2 || workView.DefaultID != "3" {
		t.Fatalf("Work calendars: %+v", workView)
	}
	workView = read("calendar.workspace_default", work.ID, "4", false)
	if workView.DefaultID != "4" {
		t.Fatalf("Work default: %+v", workView)
	}
	workView = read("calendar.workspace_visibility", work.ID, "4", false)
	if workView.Calendars[1].Shown || workView.DefaultID != "3" {
		t.Fatalf("Work fallback: %+v", workView)
	}
	all := read("calendar.workspace", store.EverythingProfile, "", false)
	if len(all.Calendars) != 5 || !all.Calendars[3].Shown || all.DefaultID != "1" {
		t.Fatalf("All calendars: %+v", all)
	}
	global = read("calendar.workspace_visibility", store.GlobalProfile, "2", true)
	if !global.Calendars[1].Shown || global.Calendars[1].Writable || global.DefaultID != "1" {
		t.Fatalf("Shown read-only calendar: %+v", global)
	}
	prefs, err := c.Store.Prefs(c.ctx, devicecalendar.PrefScope)
	if err != nil || prefs["cal/2"] != "" {
		t.Fatalf("Workspace visibility changed inbox calendar settings: %v %v", prefs, err)
	}
}

func TestCalendarReminderUsesAccountProfileAndQuietHours(t *testing.T) {
	c, events := newBareCore(t)
	call(t, c, "device.timezone", map[string]any{"zone": "UTC"})
	work, err := c.Store.CreateProfile(c.ctx, "Work", "", "")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	day := (int(now.UTC().Weekday())+3)%7 + 1
	call(t, c, "profiles.update", map[string]any{"id": work.ID, "outside": "mute",
		"schedule": []map[string]any{{"days": []int{day}, "start": "10:00", "end": "11:00"}}})
	cals := []devicecalendar.Calendar{
		{ID: "1", AccountName: "alice@example.com", AccountType: "test", Name: "Personal", Access: 700, Visible: true},
		{ID: "2", AccountName: "bob@example.com", AccountType: "test", Name: "Work", Access: 700, Visible: true},
	}
	begin, end := now.Add(5*time.Minute).UnixMilli(), now.Add(time.Hour).UnixMilli()
	call(t, c, "calendar.device_sync", devicecalendar.Request{
		Network: devicecalendar.NetworkAndroid, Calendars: cals,
		WindowStart: now.Add(-24 * time.Hour).UnixMilli(), WindowEnd: now.Add(24 * time.Hour).UnixMilli(),
		Instances: []devicecalendar.Instance{
			{EventID: "1", CalendarID: "1", Title: "Personal", Begin: begin, End: end},
			{EventID: "2", CalendarID: "2", Title: "Planning", Begin: begin, End: end},
		},
		Reminders: map[string][]int{"1": {10}, "2": {10}},
	})
	if err := c.Store.SetAccountMember(c.ctx, work.ID,
		devicecalendar.AccountID(devicecalendar.NetworkAndroid, "test", "bob@example.com"), true); err != nil {
		t.Fatal(err)
	}
	call(t, c, "calendar.set_reminders", map[string]any{"on": true})
	// A continuous quiet window, including midnight, keeps the personal alert silent.
	call(t, c, "profiles.set_quiet", map[string]any{"mode": "silent",
		"windows": []map[string]any{{"days": []int{1, 2, 3, 4, 5, 6, 7}, "start": "12:00", "end": "11:59"},
			{"days": []int{1, 2, 3, 4, 5, 6, 7}, "start": "11:58", "end": "12:01"}}})
	if err := c.Store.SetPref(c.ctx, devicecalendar.PrefScope, "reminded_until", itoa64(now.Add(-6*time.Minute).UnixMilli())); err != nil {
		t.Fatal(err)
	}
	c.fireCalendar()
	c.fireCalendar()
	if n := countType(events(), "event.reminder"); n != 1 {
		t.Fatalf("expected one personal alert, got %d", n)
	}
	evt := lastEvent(events(), "event.reminder")
	if evt["title"] != "Personal" || evt["delivery"] != "silent" {
		t.Fatalf("personal quiet delivery: %+v", evt)
	}
	var pending []map[string]any
	if err := json.Unmarshal(call(t, c, "calendar.pending_reminders", nil), &pending); err != nil {
		t.Fatal(err)
	}
	if len(pending) != 1 || pending[0]["notice_key"] != evt["notice_key"] || pending[0]["delivery"] != "silent" {
		t.Fatalf("startup replay did not recover the same notice: %+v", pending)
	}
	call(t, c, "calendar.reminder_ack", map[string]any{"key": evt["notice_key"]})
	if err := json.Unmarshal(call(t, c, "calendar.pending_reminders", nil), &pending); err != nil || len(pending) != 0 {
		t.Fatalf("acknowledged event was replayed: %+v %v", pending, err)
	}
}
