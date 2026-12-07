// Package muxfollowup keeps the mux assistant's scheduled follow-ups (mux-ai.md "Scheduled
// follow-ups"): when each runs, in which time zone, how it recurs, and the user's own words it
// runs with. Core's timer fires them as background turns.
package muxfollowup

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// WallLayout is a local wall time without a zone, as stored and shown: 2026-12-03T09:00.
const WallLayout = "2006-01-02T15:04"

// Anchor says what a follow-up keeps fixed: an absolute instant ("in 2 hours") or a local wall
// time in its zone ("tomorrow at 9:00", every recurring follow-up).
type Anchor string

const (
	AnchorInstant Anchor = "instant"
	AnchorWall    Anchor = "wall"
)

// Freq is a recurrence frequency: only daily and weekly rules exist.
type Freq string

const (
	FreqDaily  Freq = "daily"
	FreqWeekly Freq = "weekly"
)

// weekdays are RRULE's day codes in time.Weekday order.
var weekdays = []string{"SU", "MO", "TU", "WE", "TH", "FR", "SA"}

// weekOrder is the display and storage order of days: Monday first.
var weekOrder = []string{"MO", "TU", "WE", "TH", "FR", "SA", "SU"}

// Repeat is the structured subset of an iCalendar RRULE that follow-ups support: FREQ=DAILY or
// WEEKLY with BYDAY, BYHOUR and BYMINUTE, and an optional UNTIL (a local date, inclusive) or COUNT.
type Repeat struct {
	Freq     Freq     `json:"freq"`
	ByDay    []string `json:"by_day,omitempty"`
	ByHour   []int    `json:"by_hour,omitempty"`
	ByMinute []int    `json:"by_minute,omitempty"`
	Until    string   `json:"until,omitempty"`
	Count    int      `json:"count,omitempty"`
}

// MinInterval is the shortest gap allowed between two occurrences of a recurring follow-up.
const MinInterval = 15 * time.Minute

// maxCount bounds COUNT.
const maxCount = 1000

// Normalize lowercases the frequency, uppercases, orders and dedupes the days, and orders and
// dedupes the hours and minutes. BYHOUR without BYMINUTE is on the hour.
func (r *Repeat) Normalize() {
	r.Freq = Freq(strings.ToLower(strings.TrimSpace(string(r.Freq))))
	var days []string
	for _, d := range r.ByDay {
		d = strings.ToUpper(strings.TrimSpace(d))
		if !slices.Contains(days, d) {
			days = append(days, d)
		}
	}
	slices.SortStableFunc(days, func(a, b string) int { return slices.Index(weekOrder, a) - slices.Index(weekOrder, b) })
	r.ByDay = days
	r.ByHour = sortedUnique(r.ByHour)
	r.ByMinute = sortedUnique(r.ByMinute)
	if len(r.ByHour) > 0 && len(r.ByMinute) == 0 {
		r.ByMinute = []int{0}
	}
	r.Until = strings.TrimSpace(r.Until)
}

func sortedUnique(in []int) []int {
	out := slices.Clone(in)
	slices.Sort(out)
	return slices.Compact(out)
}

// Validate checks a normalized rule.
func (r Repeat) Validate() error {
	switch r.Freq {
	case FreqDaily, FreqWeekly:
	default:
		return invalid("repeat.freq must be daily or weekly")
	}
	for _, d := range r.ByDay {
		if !slices.Contains(weekOrder, d) {
			return invalid("repeat.by_day: %q is not a weekday code (MO to SU)", d)
		}
	}
	if r.Freq == FreqWeekly && len(r.ByDay) == 0 {
		return invalid("repeat.by_day: a weekly follow-up needs at least one day")
	}
	if len(r.ByHour) == 0 {
		return invalid("repeat: give a time of day (time, or by_hour and by_minute)")
	}
	for _, h := range r.ByHour {
		if h < 0 || h > 23 {
			return invalid("repeat.by_hour: %d is not an hour (0 to 23)", h)
		}
	}
	for _, m := range r.ByMinute {
		if m < 0 || m > 59 {
			return invalid("repeat.by_minute: %d is not a minute (0 to 59)", m)
		}
	}
	if r.Until != "" && r.Count != 0 {
		return invalid("repeat: give until or count, not both")
	}
	if r.Count < 0 || r.Count > maxCount {
		return invalid("repeat.count must be 1 to %d", maxCount)
	}
	if r.Until != "" {
		if _, err := time.Parse(time.DateOnly, r.Until); err != nil {
			return invalid("repeat.until must be a date, YYYY-MM-DD")
		}
	}
	if gap := r.minGap(); gap < MinInterval {
		return invalid("repeat: times must be at least %d minutes apart", int(MinInterval.Minutes()))
	}
	return nil
}

// times are the rule's times of day in minutes after midnight, in order.
func (r Repeat) times() []int {
	var out []int
	for _, h := range r.ByHour {
		for _, m := range r.ByMinute {
			out = append(out, h*60+m)
		}
	}
	slices.Sort(out)
	return out
}

// minGap is the shortest gap between two times of day, across midnight too. One time a day is a
// day apart.
func (r Repeat) minGap() time.Duration {
	ts := r.times()
	if len(ts) < 2 {
		return 24 * time.Hour
	}
	gap := ts[0] + 24*60 - ts[len(ts)-1]
	for i := 1; i < len(ts); i++ {
		gap = min(gap, ts[i]-ts[i-1])
	}
	return time.Duration(gap) * time.Minute
}

// RRULE is the rule in iCalendar form, for logs and the tool result.
func (r Repeat) RRULE() string {
	parts := []string{"FREQ=" + strings.ToUpper(string(r.Freq))}
	if len(r.ByDay) > 0 {
		parts = append(parts, "BYDAY="+strings.Join(r.ByDay, ","))
	}
	ints := func(xs []int) string {
		s := make([]string, len(xs))
		for i, x := range xs {
			s[i] = strconv.Itoa(x)
		}
		return strings.Join(s, ",")
	}
	if len(r.ByHour) > 0 {
		parts = append(parts, "BYHOUR="+ints(r.ByHour))
	}
	if len(r.ByMinute) > 0 {
		parts = append(parts, "BYMINUTE="+ints(r.ByMinute))
	}
	if r.Until != "" {
		parts = append(parts, "UNTIL="+strings.ReplaceAll(r.Until, "-", ""))
	}
	if r.Count > 0 {
		parts = append(parts, "COUNT="+strconv.Itoa(r.Count))
	}
	return strings.Join(parts, ";")
}

// onDay reports whether the rule runs on a weekday.
func (r Repeat) onDay(d time.Weekday) bool {
	return len(r.ByDay) == 0 || slices.Contains(r.ByDay, weekdays[d])
}

// Next is the rule's first occurrence strictly after `after`, resolved in loc, or the zero time
// when UNTIL has passed. COUNT is the caller's: it knows how many runs were made. Each occurrence's
// wall time is resolved on its own day (ResolveWall), so a daylight saving change never shifts
// later occurrences.
func (r Repeat) Next(after time.Time, loc *time.Location) time.Time {
	var until time.Time
	if r.Until != "" {
		u, err := time.Parse(time.DateOnly, r.Until)
		if err != nil {
			return time.Time{}
		}
		until = u
	}
	times := r.times()
	if len(times) == 0 {
		return time.Time{}
	}
	local := after.In(loc)
	// Start a day early: a time moved forward out of a daylight saving gap can cross midnight.
	day := time.Date(local.Year(), local.Month(), local.Day()-1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 9; i++ {
		d := day.AddDate(0, 0, i)
		if !until.IsZero() && d.After(until) {
			return time.Time{}
		}
		if !r.onDay(d.Weekday()) {
			continue
		}
		for _, t := range times {
			at := ResolveWall(d.Year(), d.Month(), d.Day(), t/60, t%60, loc)
			if at.After(after) {
				return at
			}
		}
	}
	return time.Time{}
}

// ResolveWall is the instant of a local wall time in loc (mux-ai.md "Times, time zones and
// daylight saving"):
//   - a wall time that exists once is that instant;
//   - an ambiguous one, which happens twice when the clocks fall back, is its first occurrence;
//   - one that does not exist, skipped when the clocks spring forward, moves to the next valid
//     minute of wall time.
//
// time.Date leaves the zone of a skipped or doubled wall time unspecified, so the offsets in
// effect around it are tried one by one.
func ResolveWall(year int, month time.Month, day, hour, minute int, loc *time.Location) time.Time {
	// A gap is at most a few hours (a day for a zone that skipped a date): walk the wall clock
	// forward minute by minute until it exists.
	for step := 0; step <= 26*60; step++ {
		if at, ok := exactWall(year, month, day, hour, minute+step, loc); ok {
			return at
		}
	}
	return time.Date(year, month, day, hour, minute, 0, 0, loc)
}

// exactWall returns the earliest instant whose wall clock in loc reads exactly that minute.
func exactWall(year int, month time.Month, day, hour, minute int, loc *time.Location) (time.Time, bool) {
	naive := time.Date(year, month, day, hour, minute, 0, 0, time.UTC)
	want := naive.Format(WallLayout)
	var best time.Time
	for _, probe := range []time.Duration{-26 * time.Hour, -2 * time.Hour, 0, 2 * time.Hour, 26 * time.Hour} {
		_, off := naive.Add(probe).In(loc).Zone()
		at := naive.Add(-time.Duration(off) * time.Second)
		if at.In(loc).Format(WallLayout) != want {
			continue
		}
		if best.IsZero() || at.Before(best) {
			best = at
		}
	}
	return best, !best.IsZero()
}

// ParseClock reads HH:MM (24-hour).
func ParseClock(s string) (hour, minute int, err error) {
	t, perr := time.Parse("15:04", strings.TrimSpace(s))
	if perr != nil {
		return 0, 0, invalid("time must be HH:MM, 24-hour")
	}
	return t.Hour(), t.Minute(), nil
}

// Describe is a host-written description of when a follow-up runs, for cards and tool results:
// "Thu, Dec 3 at 09:00 (America/Toronto)", "every weekday at 08:00 (America/Toronto)".
func Describe(f Followup) string {
	loc, err := time.LoadLocation(f.Zone)
	if err != nil {
		loc = time.UTC
	}
	next := time.UnixMilli(f.DueTS).In(loc)
	at := next.Format("Mon, Jan 2 at 15:04")
	if f.Repeat == nil {
		return fmt.Sprintf("%s (%s)", at, f.Zone)
	}
	return fmt.Sprintf("%s, next %s (%s)", DescribeRepeat(*f.Repeat), at, f.Zone)
}

// DescribeRepeat says a rule in words: "every weekday at 08:00", "every Monday at 09:00 and 17:30".
func DescribeRepeat(r Repeat) string {
	var clocks []string
	for _, t := range r.times() {
		clocks = append(clocks, fmt.Sprintf("%02d:%02d", t/60, t%60))
	}
	days := "every day"
	names := map[string]string{"MO": "Monday", "TU": "Tuesday", "WE": "Wednesday", "TH": "Thursday",
		"FR": "Friday", "SA": "Saturday", "SU": "Sunday"}
	switch strings.Join(r.ByDay, ",") {
	case "", "MO,TU,WE,TH,FR,SA,SU":
	case "MO,TU,WE,TH,FR":
		days = "every weekday"
	case "SA,SU":
		days = "every weekend day"
	default:
		var ns []string
		for _, d := range r.ByDay {
			ns = append(ns, names[d])
		}
		days = "every " + joinAnd(ns)
	}
	out := days + " at " + joinAnd(clocks)
	if r.Until != "" {
		out += " until " + r.Until
	}
	if r.Count > 0 {
		out += fmt.Sprintf(", %d times", r.Count)
	}
	return out
}

func joinAnd(xs []string) string {
	switch len(xs) {
	case 0:
		return ""
	case 1:
		return xs[0]
	}
	return strings.Join(xs[:len(xs)-1], ", ") + " and " + xs[len(xs)-1]
}
