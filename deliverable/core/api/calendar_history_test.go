package api

import (
	"encoding/json"
	"testing"
	"time"

	"most/core/sources/devicecalendar"
)

// The device calendar's history pass walks back 3 years in 90-day pages from when it started,
// ignores a stale page, stops while paused, and shows each calendar account in history.status
// (directory.md "History pass").
func TestCalendarHistoryPass(t *testing.T) {
	for _, network := range []string{devicecalendar.NetworkAndroid, devicecalendar.NetworkMac} {
		t.Run(network, func(t *testing.T) { checkCalendarHistoryPass(t, network) })
	}
}

func checkCalendarHistoryPass(t *testing.T, network string) {
	t.Helper()
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	c, _ := newBareCoreWith(t, func() time.Time { return now }, time.UTC)
	cal := devicecalendar.Calendar{ID: "1", AccountName: "me@example.com", AccountType: "test", Owner: "me@example.com", Access: 700, Visible: true}
	call(t, c, "calendar.device_sync", devicecalendar.Request{Network: network, Calendars: []devicecalendar.Calendar{cal}})

	next := func() calendarHistoryWindow {
		var w calendarHistoryWindow
		if err := json.Unmarshal(call(t, c, "calendar.history_next", map[string]any{"network": network}), &w); err != nil {
			t.Fatal(err)
		}
		return w
	}
	page := func(w calendarHistoryWindow, instances []devicecalendar.Instance, attendees map[string][]devicecalendar.Attendee) calendarHistoryWindow {
		var out calendarHistoryWindow
		raw := call(t, c, "calendar.device_history", devicecalendar.Request{Network: network,
			WindowStart: w.WindowStart, WindowEnd: w.WindowEnd, Calendars: []devicecalendar.Calendar{cal}, Instances: instances, Attendees: attendees})
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	status := func() *HistorySource {
		var st HistoryStatus
		if err := json.Unmarshal(call(t, c, "history.status", nil), &st); err != nil {
			t.Fatal(err)
		}
		for _, s := range st.Sources {
			if s.Network == network {
				return s
			}
		}
		t.Fatalf("no calendar source in %+v", st.Sources)
		return nil
	}
	if s := status(); s.State != "running" || s.Read != 0 || s.Name != "me@example.com" {
		t.Fatalf("before %+v", s)
	}

	w := next()
	page90 := (90 * 24 * time.Hour).Milliseconds()
	if w.WindowEnd != now.UnixMilli() || w.WindowStart != w.WindowEnd-page90 || w.Done {
		t.Fatalf("first window %+v", w)
	}
	// A page for another window is ignored.
	if out := page(calendarHistoryWindow{WindowStart: 1, WindowEnd: 2}, nil, nil); out.Done {
		t.Fatalf("stale %+v", out)
	}
	if again := next(); again != w {
		t.Fatalf("stale page moved the cursor: %+v", again)
	}
	page(w, []devicecalendar.Instance{{EventID: "7", CalendarID: "1", Begin: w.WindowStart + 1000, Organizer: "me@example.com"}},
		map[string][]devicecalendar.Attendee{"7": {{Email: "alice@example.com"}, {Email: "bob@example.com"}}})
	var pairs int
	if err := c.Store.DB.QueryRow(`SELECT COUNT(*) FROM most_mail_pair WHERE account_id = ?`,
		devicecalendar.AccountID(network, "test", "me@example.com")).Scan(&pairs); err != nil || pairs != 1 {
		t.Fatalf("pairs %d %v", pairs, err)
	}
	if s := status(); s.Read != 90 || s.Total < 1095 || s.Percent != int(s.Read*100/s.Total) || s.Year != 2026 {
		t.Fatalf("after one page %+v", s)
	}

	// Pausing blocks both new windows and a page still being read.
	inFlight := next()
	call(t, c, "history.set", map[string]any{"paused": true})
	page(inFlight, nil, nil)
	if w := next(); w.WindowEnd != 0 || w.Done {
		t.Fatalf("paused %+v", w)
	}
	if s := status(); s.State != "paused" {
		t.Fatalf("paused %+v", s)
	}
	call(t, c, "history.set", map[string]any{"paused": false})
	if resumed := next(); resumed != inFlight {
		t.Fatalf("paused page moved the cursor: %+v", resumed)
	}

	horizon := now.AddDate(-3, 0, 0).UnixMilli()
	for i := 0; ; i++ {
		if i > 20 {
			t.Fatal("the pass never finished")
		}
		w = next()
		if w.Done {
			break
		}
		if w.WindowStart < horizon || w.WindowEnd-w.WindowStart > page90 {
			t.Fatalf("window %+v", w)
		}
		page(w, nil, nil)
	}
	if s := status(); s.State != "done" || s.Percent != 100 || s.Year != 2023 {
		t.Fatalf("done %+v", s)
	}
}
