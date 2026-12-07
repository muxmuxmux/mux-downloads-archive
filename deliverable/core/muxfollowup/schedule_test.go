package muxfollowup

import (
	"testing"
	"time"
)

func toronto(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("America/Toronto")
	if err != nil {
		t.Skip("no tzdata for America/Toronto")
	}
	return loc
}

func wall(t time.Time, loc *time.Location) string { return t.In(loc).Format("2006-01-02T15:04 MST") }

// In 2026 Toronto springs forward on March 8 (2:00 EST becomes 3:00 EDT) and falls back on
// November 1 (2:00 EDT becomes 1:00 EST).
func TestResolveWallDaylightSaving(t *testing.T) {
	loc := toronto(t)
	cases := []struct {
		name string
		y    int
		m    time.Month
		d    int
		h    int
		min  int
		want string
	}{
		{"ordinary", 2026, time.December, 3, 9, 0, "2026-12-03T09:00 EST"},
		{"spring forward gap moves to the next valid minute", 2026, time.March, 8, 2, 30, "2026-03-08T03:00 EDT"},
		{"gap start", 2026, time.March, 8, 2, 0, "2026-03-08T03:00 EDT"},
		{"just after the gap", 2026, time.March, 8, 3, 1, "2026-03-08T03:01 EDT"},
		{"fall back takes the first occurrence", 2026, time.November, 1, 1, 30, "2026-11-01T01:30 EDT"},
		{"after fall back", 2026, time.November, 1, 2, 30, "2026-11-01T02:30 EST"},
	}
	for _, c := range cases {
		got := ResolveWall(c.y, c.m, c.d, c.h, c.min, loc)
		if wall(got, loc) != c.want {
			t.Errorf("%s: got %s, want %s", c.name, wall(got, loc), c.want)
		}
	}
	// The ambiguous 1:30 resolves to the earlier instant, an hour before the second 1:30.
	first := ResolveWall(2026, time.November, 1, 1, 30, loc)
	if second := first.Add(time.Hour); second.In(loc).Format("15:04") != "01:30" {
		t.Fatalf("the second 1:30 is not an hour later: %s", wall(second, loc))
	}
}

func TestRecurringKeepsWallTimeAcrossDaylightSaving(t *testing.T) {
	loc := toronto(t)
	daily := Repeat{Freq: FreqDaily, ByHour: []int{9}}
	daily.Normalize()
	if err := daily.Validate(); err != nil {
		t.Fatal(err)
	}
	// Every day at 9:00 stays 9:00 local on both sides of each change, so UTC moves by an hour.
	at := time.Date(2026, time.March, 6, 17, 0, 0, 0, time.UTC)
	var got []string
	for i := 0; i < 4; i++ {
		at = daily.Next(at, loc)
		got = append(got, wall(at, loc))
	}
	want := []string{"2026-03-07T09:00 EST", "2026-03-08T09:00 EDT", "2026-03-09T09:00 EDT", "2026-03-10T09:00 EDT"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("spring forward: got %v, want %v", got, want)
		}
	}

	// A recurring 2:30 skips nothing on the gap night: it runs at 3:00, then 2:30 again.
	gap := Repeat{Freq: FreqDaily, ByHour: []int{2}, ByMinute: []int{30}}
	gap.Normalize()
	at = time.Date(2026, time.March, 7, 12, 0, 0, 0, time.UTC)
	got = got[:0]
	for i := 0; i < 2; i++ {
		at = gap.Next(at, loc)
		got = append(got, wall(at, loc))
	}
	if got[0] != "2026-03-08T03:00 EDT" || got[1] != "2026-03-09T02:30 EDT" {
		t.Fatalf("gap night: %v", got)
	}

	// A recurring 1:30 runs once on the fall-back night, at the first 1:30.
	amb := Repeat{Freq: FreqDaily, ByHour: []int{1}, ByMinute: []int{30}}
	amb.Normalize()
	at = time.Date(2026, time.October, 31, 12, 0, 0, 0, time.UTC)
	first := amb.Next(at, loc)
	next := amb.Next(first, loc)
	if wall(first, loc) != "2026-11-01T01:30 EDT" || wall(next, loc) != "2026-11-02T01:30 EST" {
		t.Fatalf("fall back: %s then %s", wall(first, loc), wall(next, loc))
	}
	if next.Sub(first) != 25*time.Hour {
		t.Fatalf("fall back gap = %s, want 25h", next.Sub(first))
	}
}

func TestRecurringNextOccurrence(t *testing.T) {
	loc := toronto(t)
	// Wednesday, December 2, 2026, 10:00 local.
	now := time.Date(2026, time.December, 2, 10, 0, 0, 0, loc)
	next := func(r Repeat, from time.Time, n int) []string {
		r.Normalize()
		if err := r.Validate(); err != nil {
			t.Fatalf("%+v: %v", r, err)
		}
		var out []string
		for i := 0; i < n; i++ {
			from = r.Next(from, loc)
			if from.IsZero() {
				out = append(out, "none")
				break
			}
			out = append(out, from.In(loc).Format("Mon 01-02 15:04"))
		}
		return out
	}
	eq := func(name string, got, want []string) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("%s: got %v, want %v", name, got, want)
		}
		for i := range got {
			if got[i] != want[i] {
				t.Fatalf("%s: got %v, want %v", name, got, want)
			}
		}
	}
	eq("every weekday at 8", next(Repeat{Freq: FreqDaily, ByDay: []string{"mo", "TU", "WE", "TH", "FR"}, ByHour: []int{8}}, now, 4),
		[]string{"Thu 12-03 08:00", "Fri 12-04 08:00", "Mon 12-07 08:00", "Tue 12-08 08:00"})
	eq("every Monday at 9", next(Repeat{Freq: FreqWeekly, ByDay: []string{"MO"}, ByHour: []int{9}}, now, 2),
		[]string{"Mon 12-07 09:00", "Mon 12-14 09:00"})
	eq("every day at 18:00", next(Repeat{Freq: FreqDaily, ByHour: []int{18}}, now, 2),
		[]string{"Wed 12-02 18:00", "Thu 12-03 18:00"})
	eq("twice a day", next(Repeat{Freq: FreqDaily, ByHour: []int{18, 8}, ByMinute: []int{30}}, now, 3),
		[]string{"Wed 12-02 18:30", "Thu 12-03 08:30", "Thu 12-03 18:30"})
	eq("until is inclusive", next(Repeat{Freq: FreqDaily, ByHour: []int{9}, Until: "2026-12-04"}, now, 4),
		[]string{"Thu 12-03 09:00", "Fri 12-04 09:00", "none"})
	eq("weekly on two days", next(Repeat{Freq: FreqWeekly, ByDay: []string{"FR", "MO"}, ByHour: []int{7}, ByMinute: []int{15}}, now, 3),
		[]string{"Fri 12-04 07:15", "Mon 12-07 07:15", "Fri 12-11 07:15"})

	r := Repeat{Freq: "WEEKLY", ByDay: []string{"we", "mo"}, ByHour: []int{9}, Count: 5}
	r.Normalize()
	if got := r.RRULE(); got != "FREQ=WEEKLY;BYDAY=MO,WE;BYHOUR=9;BYMINUTE=0;COUNT=5" {
		t.Fatalf("RRULE = %s", got)
	}
	if got := DescribeRepeat(r); got != "every Monday and Wednesday at 09:00, 5 times" {
		t.Fatalf("describe = %q", got)
	}
	wd := Repeat{Freq: FreqDaily, ByDay: []string{"MO", "TU", "WE", "TH", "FR"}, ByHour: []int{8}}
	wd.Normalize()
	if got := DescribeRepeat(wd); got != "every weekday at 08:00" {
		t.Fatalf("describe = %q", got)
	}
}

func TestRepeatValidation(t *testing.T) {
	bad := []Repeat{
		{Freq: "hourly", ByHour: []int{9}},
		{Freq: FreqWeekly, ByHour: []int{9}},                               // weekly needs a day
		{Freq: FreqDaily},                                                  // no time of day
		{Freq: FreqDaily, ByHour: []int{24}},                               // not an hour
		{Freq: FreqDaily, ByHour: []int{9}, ByMinute: []int{60}},           // not a minute
		{Freq: FreqDaily, ByDay: []string{"XX"}, ByHour: []int{9}},         // not a day
		{Freq: FreqDaily, ByHour: []int{9}, Until: "2026-12-31", Count: 3}, // both
		{Freq: FreqDaily, ByHour: []int{9}, Until: "next week"},            // not a date
		{Freq: FreqDaily, ByHour: []int{9}, ByMinute: []int{0, 10}},        // 10 minutes apart
		{Freq: FreqDaily, ByHour: []int{0, 23}, ByMinute: []int{55}},       // 23:55 and 0:55 fine, but…
	}
	for i, r := range bad[:len(bad)-1] {
		r.Normalize()
		if r.Validate() == nil {
			t.Errorf("case %d accepted: %+v", i, r)
		}
	}
	// 23:55 and 00:55 are an hour apart across midnight: allowed.
	ok := bad[len(bad)-1]
	ok.Normalize()
	if err := ok.Validate(); err != nil {
		t.Fatalf("an hour apart across midnight refused: %v", err)
	}
	// 23:55 and 00:05 are 10 minutes apart across midnight.
	wrap := Repeat{Freq: FreqDaily, ByHour: []int{23, 0}, ByMinute: []int{55, 5}}
	wrap.Normalize()
	if wrap.Validate() == nil {
		t.Fatal("10 minutes apart across midnight accepted")
	}
	// Exactly 15 minutes apart is the minimum.
	edge := Repeat{Freq: FreqDaily, ByHour: []int{9}, ByMinute: []int{0, 15, 30, 45}}
	edge.Normalize()
	if err := edge.Validate(); err != nil {
		t.Fatalf("15 minutes apart refused: %v", err)
	}
}
