package api

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"most/core/sources/devicecalendar"
	"most/core/store"
	tb "most/core/toolbroker"
)

// Fictional calendars: Work under alice@example.com and Family under alice.home@example.com.
var (
	calWork   = devicecalendar.Calendar{ID: "7", AccountName: "alice@example.com", AccountType: "com.google", Name: "Work", Owner: "alice@example.com", Access: 700, Visible: true}
	calFamily = devicecalendar.Calendar{ID: "9", AccountName: "alice.home@example.com", AccountType: "com.google", Name: "Family", Owner: "alice.home@example.com", Access: 700, Visible: true}
)

func acctOf(c devicecalendar.Calendar) string {
	return devicecalendar.AccountID(devicecalendar.NetworkAndroid, c.AccountType, c.AccountName)
}

func zone(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

// calendarFixture syncs the instances into Android calendars and fixes Core's clock and zone.
func calendarFixture(t *testing.T, now time.Time, loc *time.Location, ins ...devicecalendar.Instance) *mcpFixture {
	t.Helper()
	f := newMCPFixture(t)
	ctx := context.Background()
	f.c.cfg.Now = func() time.Time { return now }
	f.c.cfg.Location = loc
	req := &devicecalendar.Request{Network: devicecalendar.NetworkAndroid, Zone: loc.String(),
		WindowStart: now.Add(-10 * 24 * time.Hour).UnixMilli(), WindowEnd: now.Add(30 * 24 * time.Hour).UnixMilli(),
		Calendars: []devicecalendar.Calendar{calWork, calFamily}, Instances: ins}
	if _, err := devicecalendar.Sync(ctx, f.s, req); err != nil {
		t.Fatal(err)
	}
	if err := f.s.SetSourceStateJSON(ctx, req.Network, "calendars", req.Calendars); err != nil {
		t.Fatal(err)
	}
	return f
}

func inst(id string, cal devicecalendar.Calendar, title string, start time.Time, d time.Duration) devicecalendar.Instance {
	return devicecalendar.Instance{EventID: id, CalendarID: cal.ID, Title: title, Begin: start.UnixMilli(), End: start.Add(d).UnixMilli()}
}

type calEvent struct {
	Subject string
	Fields  map[string]any
}

func listEvents(t *testing.T, f *mcpFixture, p tb.Principal, args map[string]any) ([]calEvent, *tb.Result) {
	t.Helper()
	if _, ok := args["profile_id"]; !ok {
		args["profile_id"] = store.GlobalProfile
	}
	r := f.call(t, p, "mux.list_calendar_events", args)
	var out []calEvent
	for _, rec := range r.Records {
		e := calEvent{Subject: rec.Subject}
		_ = json.Unmarshal(rec.Fields, &e.Fields)
		out = append(out, e)
	}
	return out, r
}

func subjects(es []calEvent) string {
	var s []string
	for _, e := range es {
		s = append(s, e.Subject)
	}
	return strings.Join(s, ",")
}

func torontoDay(t *testing.T) (time.Time, *time.Location, []devicecalendar.Instance) {
	loc := zone(t, "America/Toronto")
	at := func(d, h, m int) time.Time { return time.Date(2026, 12, d, h, m, 0, 0, loc) }
	ins := []devicecalendar.Instance{
		inst("standup", calWork, "Standup", at(3, 9, 30), 15*time.Minute),
		inst("dentist", calFamily, "Dentist", at(3, 8, 30), time.Hour),
		// 22:00 local on December 2 is 03:00 UTC on December 3: the previous local day.
		inst("late", calWork, "Late call", at(2, 22, 0), time.Hour),
		inst("evening", calFamily, "Evening run", at(3, 23, 0), 30*time.Minute),
		// 00:30 local on December 4 is still December 4 at 05:30 UTC.
		inst("breakfast", calFamily, "Breakfast", at(4, 0, 30), time.Hour),
		// An all-day event is stored at UTC midnight of its date.
		{EventID: "holiday", CalendarID: calFamily.ID, Title: "Holiday", AllDay: true, TZ: "UTC",
			Begin: time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC).UnixMilli(), End: time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC).UnixMilli()},
	}
	return time.Date(2026, 12, 3, 13, 0, 0, 0, time.UTC), loc, ins
}

func TestCalendarEventsAcrossAllCalendarsToday(t *testing.T) {
	now, loc, ins := torontoDay(t)
	f := calendarFixture(t, now, loc, ins...)
	p := f.open(t, tb.Grant{Profiles: []string{store.GlobalProfile}, AllAccounts: true, Scopes: []tb.Scope{tb.ScopeCalendar}})

	// 08:00 EST is 13:00 UTC: today is the local December 3.
	es, r := listEvents(t, f, p, map[string]any{"when": "today"})
	if r.Error != nil || subjects(es) != "Holiday,Dentist,Standup,Evening run" {
		t.Fatalf("today = %s %v", subjects(es), r.Error)
	}
	dentist, standup := es[1].Fields, es[2].Fields
	if dentist["calendar"] != "Family" || dentist["calendar_account"] != "alice.home@example.com" || dentist["account_id"] != acctOf(calFamily) ||
		dentist["start"] != "2026-12-03T08:30:00-05:00" || dentist["end"] != "2026-12-03T09:30:00-05:00" {
		t.Fatalf("dentist = %v", dentist)
	}
	if standup["calendar"] != "Work" || standup["calendar_account"] != "alice@example.com" || standup["account_id"] != acctOf(calWork) {
		t.Fatalf("standup = %v", standup)
	}
	if es[0].Fields["start"] != "2026-12-03T00:00:00-05:00" || es[0].Fields["all_day"] != true {
		t.Fatalf("holiday = %v", es[0].Fields)
	}
	var data map[string]any
	_ = json.Unmarshal(r.Data, &data)
	if data["range_start"] != "2026-12-03T00:00:00-05:00" || data["range_end"] != "2026-12-04T00:00:00-05:00" || data["time_zone"] != "America/Toronto" {
		t.Fatalf("data = %v", data)
	}
	if es, _ := listEvents(t, f, p, map[string]any{"when": "tomorrow"}); subjects(es) != "Breakfast" {
		t.Fatalf("tomorrow = %s", subjects(es))
	}
	// Thursday, December 3: the week runs Monday, November 30 to Monday, December 7.
	if es, _ := listEvents(t, f, p, map[string]any{"when": "this_week"}); subjects(es) != "Late call,Holiday,Dentist,Standup,Evening run,Breakfast" {
		t.Fatalf("this week = %s", subjects(es))
	}
	// Paging continues the merged order.
	page, r := listEvents(t, f, p, map[string]any{"when": "today", "limit": 2})
	if subjects(page) != "Holiday,Dentist" || r.NextCursor == "" {
		t.Fatalf("page 1 = %s %q", subjects(page), r.NextCursor)
	}
	if page, _ = listEvents(t, f, p, map[string]any{"when": "today", "limit": 2, "cursor": r.NextCursor}); subjects(page) != "Standup,Evening run" {
		t.Fatalf("page 2 = %s", subjects(page))
	}
	// One calendar still works, with explicit times.
	es, r = listEvents(t, f, p, map[string]any{"calendar_ref": calendarRef(acctOf(calWork), calWork.ID),
		"start": "2026-12-03T00:00:00-05:00", "end": "2026-12-04T00:00:00-05:00"})
	if r.Error != nil || subjects(es) != "Standup" {
		t.Fatalf("work = %s %v", subjects(es), r.Error)
	}
}

func TestCalendarTodayLateInTheEvening(t *testing.T) {
	_, loc, ins := torontoDay(t)
	// 23:30 local on December 3 is 04:30 UTC on December 4.
	f := calendarFixture(t, time.Date(2026, 12, 4, 4, 30, 0, 0, time.UTC), loc, ins...)
	p := f.open(t, tb.Grant{Profiles: []string{store.GlobalProfile}, AllAccounts: true, Scopes: []tb.Scope{tb.ScopeCalendar}})
	if es, r := listEvents(t, f, p, map[string]any{"when": "today"}); r.Error != nil || subjects(es) != "Holiday,Dentist,Standup,Evening run" {
		t.Fatalf("today at 23:30 = %s %v", subjects(es), r.Error)
	}
}

func TestCalendarTodayOnADaylightSavingDay(t *testing.T) {
	loc := zone(t, "America/Toronto")
	at := func(d, h, m int) time.Time { return time.Date(2026, 3, d, h, m, 0, 0, loc) }
	f := calendarFixture(t, time.Date(2026, 3, 8, 12, 0, 0, 0, time.UTC), loc,
		inst("early", calWork, "Early", at(8, 1, 30), 30*time.Minute),
		inst("night", calWork, "Night", at(8, 23, 30), 15*time.Minute),
		inst("next", calWork, "Next day", at(9, 0, 15), 15*time.Minute),
		inst("before", calWork, "Day before", at(7, 23, 45), 10*time.Minute))
	p := f.open(t, tb.Grant{Profiles: []string{store.GlobalProfile}, AllAccounts: true, Scopes: []tb.Scope{tb.ScopeCalendar}})
	es, r := listEvents(t, f, p, map[string]any{"when": "today"})
	if r.Error != nil || subjects(es) != "Early,Night" {
		t.Fatalf("DST day = %s %v", subjects(es), r.Error)
	}
	var data map[string]any
	_ = json.Unmarshal(r.Data, &data)
	// A 23-hour day: midnight standard time to midnight daylight time.
	if data["range_start"] != "2026-03-08T00:00:00-05:00" || data["range_end"] != "2026-03-09T00:00:00-04:00" {
		t.Fatalf("range = %v", data)
	}
	if es[1].Fields["start"] != "2026-03-08T23:30:00-04:00" {
		t.Fatalf("night = %v", es[1].Fields)
	}
}

func TestCalendarWhenValidation(t *testing.T) {
	now, loc, ins := torontoDay(t)
	f := calendarFixture(t, now, loc, ins...)
	p := f.open(t, tb.Grant{Profiles: []string{store.GlobalProfile}, AllAccounts: true, Scopes: []tb.Scope{tb.ScopeCalendar}})
	for name, args := range map[string]map[string]any{
		"when and start": {"when": "today", "start": "2026-12-03T00:00:00Z"},
		"when and end":   {"when": "today", "end": "2026-12-04T00:00:00Z"},
		"no range":       {},
		"start only":     {"start": "2026-12-03T00:00:00Z"},
		"unknown when":   {"when": "yesterday"},
		"unknown ref":    {"when": "today", "calendar_ref": acctOf(calWork) + "|99"},
	} {
		if _, r := listEvents(t, f, p, args); r.Error == nil || r.Error.Class != tb.ErrInvalidArgument {
			t.Errorf("%s: %+v", name, r.Error)
		}
	}
	if _, r := listEvents(t, f, p, map[string]any{"when": "today", "calendar_ref": "made-up"}); r.Error == nil ||
		!strings.Contains(r.Error.Message, "unknown calendar_ref") {
		t.Fatalf("invented ref = %+v", r.Error)
	}
}

func TestCalendarEventsStayInsideProfileAndGrant(t *testing.T) {
	now, loc, ins := torontoDay(t)
	f := calendarFixture(t, now, loc, ins...)
	ctx := context.Background()
	work, err := f.s.CreateProfile(ctx, "Work", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.s.SetAccountMember(ctx, work.ID, acctOf(calWork), true); err != nil {
		t.Fatal(err)
	}
	p := f.open(t, tb.Grant{Profiles: []string{work.ID}, AllAccounts: true, Scopes: []tb.Scope{tb.ScopeCalendar}})
	es, r := listEvents(t, f, p, map[string]any{"profile_id": work.ID, "when": "this_week"})
	if r.Error != nil || subjects(es) != "Late call,Standup" {
		t.Fatalf("work profile = %s %v", subjects(es), r.Error)
	}
	// A calendar outside the profile is unknown, not empty.
	if _, r := listEvents(t, f, p, map[string]any{"profile_id": work.ID, "when": "today",
		"calendar_ref": calendarRef(acctOf(calFamily), calFamily.ID)}); r.Error == nil || r.Error.Class != tb.ErrInvalidArgument {
		t.Fatalf("family calendar in work profile = %+v", r.Error)
	}
	// An account grant hides the other account's calendars too.
	g := f.open(t, tb.Grant{Profiles: []string{store.GlobalProfile}, Accounts: []string{acctOf(calFamily)}, Scopes: []tb.Scope{tb.ScopeCalendar}})
	if es, r := listEvents(t, f, g, map[string]any{"when": "today"}); r.Error != nil || subjects(es) != "Holiday,Dentist,Evening run" {
		t.Fatalf("family grant = %s %v", subjects(es), r.Error)
	}
}

func TestListCalendarsPages(t *testing.T) {
	now, loc, ins := torontoDay(t)
	f := calendarFixture(t, now, loc, ins...)
	p := f.open(t, tb.Grant{Profiles: []string{store.GlobalProfile}, AllAccounts: true, Scopes: []tb.Scope{tb.ScopeCalendar}})
	r := f.call(t, p, "mux.list_calendars", map[string]any{"profile_id": store.GlobalProfile, "limit": 1})
	if r.Error != nil || len(r.Records) != 1 || r.NextCursor == "" {
		t.Fatalf("page 1 = %+v %v", r.Records, r.Error)
	}
	r2 := f.call(t, p, "mux.list_calendars", map[string]any{"profile_id": store.GlobalProfile, "limit": 1, "cursor": r.NextCursor})
	if r2.Error != nil || len(r2.Records) != 1 || r2.NextCursor != "" || r2.Records[0].ItemID == r.Records[0].ItemID {
		t.Fatalf("page 2 = %+v %v", r2.Records, r2.Error)
	}
}

func TestDatesWithoutOffsetAreReadInTheDeviceZone(t *testing.T) {
	loc := zone(t, "America/Toronto")
	since, until, err := (&timeRange{Start: "2026-12-03", End: "2026-12-04T08:00"}).millis(loc)
	if err != nil || since != time.Date(2026, 12, 3, 5, 0, 0, 0, time.UTC).UnixMilli() ||
		until != time.Date(2026, 12, 4, 13, 0, 0, 0, time.UTC).UnixMilli() {
		t.Fatalf("%d %d %v", since, until, err)
	}
	op := parseEmailOperators("after:2026/12/03", time.Date(2026, 12, 3, 13, 0, 0, 0, loc))
	if op.SinceTS != time.Date(2026, 12, 3, 5, 0, 0, 0, time.UTC).UnixMilli() {
		t.Fatalf("after = %d", op.SinceTS)
	}
}

func TestMuxAIPromptAndZoneForCalendarQuestions(t *testing.T) {
	for _, want := range []string{`call mux.list_calendar_events once without calendar_ref, e.g. with when: "today"`,
		"ask for them in the same response"} {
		for _, ins := range []string{muxAIInstructions, muxAIFollowupInstructions, muxAIRuleInstructions} {
			if !strings.Contains(ins, want) {
				t.Fatalf("instructions lack %q", want)
			}
		}
	}
	c := &Core{cfg: Config{Location: zone(t, "America/Toronto")}}
	if got := c.muxAIZone().String(); got != "America/Toronto" {
		t.Fatalf("zone %s", got)
	}
}
