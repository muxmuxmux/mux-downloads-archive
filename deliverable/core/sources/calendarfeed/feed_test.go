package calendarfeed

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func TestFeedCalendarRecurrenceAndRetractions(t *testing.T) {
	toronto, err := time.LoadLocation("America/Toronto")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 3, 1, 0, 0, 0, 0, toronto)
	raw := []byte(strings.Join([]string{
		"BEGIN:VCALENDAR", "VERSION:2.0",
		"BEGIN:VEVENT", "UID:fixture-series", "SUMMARY:Weekly review", "DTSTART;TZID=America/Toronto:20260301T090000",
		"DTEND;TZID=America/Toronto:20260301T100000", "RRULE:FREQ=WEEKLY;COUNT=4",
		"RDATE;TZID=America/Toronto:20260311T090000", "EXDATE;TZID=America/Toronto:20260315T090000", "END:VEVENT",
		"BEGIN:VEVENT", "UID:fixture-series", "RECURRENCE-ID;TZID=America/Toronto:20260308T090000",
		"DTSTART;TZID=America/Toronto:20260308T110000", "SUMMARY:Moved review", "END:VEVENT",
		"BEGIN:VEVENT", "UID:fixture-series", "RECURRENCE-ID;TZID=America/Toronto:20260322T090000", "STATUS:CANCELLED", "END:VEVENT",
		"BEGIN:VEVENT", "UID:fixture-date", "SUMMARY:All day", "DTSTART;VALUE=DATE:20260308", "END:VEVENT",
		"BEGIN:VEVENT", "UID:removed", "STATUS:CANCELLED", "END:VEVENT", "END:VCALENDAR",
	}, "\r\n"))
	found, err := Parse(context.Background(), raw, now, toronto)
	if err != nil || len(found) != 4 {
		t.Fatalf("events %+v: %v", found, err)
	}
	if found[0].Title != "Weekly review" || time.UnixMilli(found[0].Start).In(toronto).Hour() != 9 ||
		found[1].Title != "All day" || !found[1].AllDay || time.Duration(found[1].End-found[1].Start)*time.Millisecond != 23*time.Hour ||
		found[2].Title != "Moved review" || time.UnixMilli(found[2].OriginalStart).In(toronto).Hour() != 9 ||
		time.UnixMilli(found[2].End).In(toronto).Hour() != 12 ||
		time.UnixMilli(found[3].Start).In(toronto).Day() != 11 {
		t.Fatalf("unexpected recurrence, exception, or date projection: %+v", found)
	}
	broken := strings.Replace(string(raw), "END:VCALENDAR", "", 1)
	if _, err = Parse(context.Background(), []byte(broken), now, toronto); err == nil {
		t.Fatal("truncated feed was accepted")
	}
	unbounded := strings.Replace(string(raw), "WEEKLY", "SECONDLY", 1)
	if _, err = Parse(context.Background(), []byte(unbounded), now, toronto); err == nil {
		t.Fatal("unbounded sub-day recurrence was accepted")
	}
}

type fixtureTransport func(*http.Request) (*http.Response, error)

func (f fixtureTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestFeedFetchPolicyAndRedaction(t *testing.T) {
	link, err := Normalize("webcal://calendar.example.com/fixture?token=private-fixture")
	if err != nil || link.Scheme != "https" {
		t.Fatalf("normalize: %v", err)
	}
	for _, raw := range []string{"http://calendar.example.com/a", "https://127.0.0.1/a", "https://[::ffff:127.0.0.1]/a",
		"https://example.local/a", "https://user:password@calendar.example.com/a",
		"https://calendar.example.com:8443/a", "https://100.100.100.100/a"} {
		if _, err := Normalize(raw); err == nil {
			t.Fatalf("accepted unsupported link %s", raw)
		}
	}
	for _, ip := range []string{"169.254.169.254", "10.0.0.1", "64:ff9b::a00:1", "2001:db8::1", "fc00::1"} {
		if publicIP(netip.MustParseAddr(ip)) {
			t.Fatalf("accepted nonpublic address %s", ip)
		}
	}
	client := &http.Client{Transport: fixtureTransport(func(r *http.Request) (*http.Response, error) {
		return nil, errors.New(r.URL.String())
	})}
	if _, err = fetch(context.Background(), client, link); err == nil || strings.Contains(err.Error(), "private-fixture") {
		t.Fatalf("transport error leaked private URL: %v", err)
	}
	client.Transport = fixtureTransport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(strings.Repeat("x", MaxBytes+1))), Header: make(http.Header)}, nil
	})
	if _, err := fetch(context.Background(), client, link); err == nil {
		t.Fatal("oversized body was accepted")
	}
	first, _ := http.NewRequest("GET", link.String(), nil)
	next, _ := http.NewRequest("GET", "https://other.example.com/feed", nil)
	if redirect(next, []*http.Request{first}) == nil {
		t.Fatal("cross-origin redirect was accepted")
	}
	next, _ = http.NewRequest("GET", "https://calendar.example.com/feed", nil)
	next.Header.Set("Referer", link.String())
	if err := redirect(next, []*http.Request{first}); err != nil || next.Header.Get("Referer") != "" {
		t.Fatal("same-origin redirect retained a private referer")
	}
}

func TestFeedRecurrenceBudgetsEmptyPeriods(t *testing.T) {
	at := time.Date(1900, 1, 1, 9, 0, 0, 0, time.UTC)
	end := time.Date(2028, 1, 1, 0, 0, 0, 0, time.UTC)
	budget := 200
	emitted := false
	err := walkRecurrence(context.Background(), "FREQ=DAILY;BYMONTH=2;BYMONTHDAY=30", at, end, &budget, func(time.Time) error {
		emitted = true
		return nil
	})
	if !errors.Is(err, errRecurrence) || emitted || budget >= 4 {
		t.Fatalf("empty periods were not charged: budget=%d err=%v emitted=%v", budget, err, emitted)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := walkRecurrence(ctx, "FREQ=DAILY", at, end, &budget, func(time.Time) error { return nil }); !errors.Is(err, context.Canceled) {
		t.Fatalf("recurrence ignored cancellation: %v", err)
	}
}

func TestFeedRecurrenceMonthlyAndYearlyRules(t *testing.T) {
	start := time.Date(2026, 1, 30, 9, 0, 0, 0, time.UTC)
	for _, test := range []struct {
		rule string
		want string
	}{
		{"FREQ=MONTHLY;BYDAY=MO,TU,WE,TH,FR;BYSETPOS=-1;COUNT=3", "2026-01-30,2026-02-27,2026-03-31"},
		{"FREQ=YEARLY;BYMONTH=1,3;COUNT=3", "2026-01-30,2026-03-30,2027-01-30"},
		{"FREQ=YEARLY;BYMONTH=11;BYDAY=4TH;COUNT=2", "2026-11-26,2027-11-25"},
	} {
		budget := 15000
		var got []string
		err := walkRecurrence(context.Background(), test.rule, start, start.AddDate(2, 0, 0), &budget, func(at time.Time) error {
			got = append(got, at.Format(time.DateOnly))
			return nil
		})
		if err != nil || strings.Join(got, ",") != test.want {
			t.Errorf("%s yielded %v, %v; want %s", test.rule, got, err, test.want)
		}
	}
}
