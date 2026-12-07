package store

import (
	"context"
	"encoding/json"
	"sort"
	"time"
)

// HeldCounts counts other people's messages, emails and qualifying reactions per conversation,
// after their category's cutoff and within [from, to).
func (s *Store) HeldCounts(ctx context.Context, from, to, chatStart, emailStart int64) (map[int64]int, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT activity.conversation_id, COUNT(*) FROM most_item activity
		WHERE activity.ts >= ? AND activity.ts < ? AND activity.from_me = 0
		AND ((activity.relates_to = '' AND activity.kind IN ('message', 'email')) OR (`+visibleReactionActivity+`))
		AND activity.ts >= CASE activity.kind WHEN 'email' THEN ? ELSE ? END
		GROUP BY activity.conversation_id`, from, to, emailStart, chatStart)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]int{}
	for rows.Next() {
		var id int64
		var n int
		if err = rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		out[id] = n
	}
	return out, rows.Err()
}

// Notification levels and schedules of profiles (chat-networks.md "Profiles and notifications").

// Level is how a message is delivered, from least to most permissive.
type Level int

const (
	LevelOff Level = iota
	LevelSummary
	LevelSilent
	LevelLoud
)

func (l Level) String() string {
	switch l {
	case LevelLoud:
		return "loud"
	case LevelSilent:
		return "silent"
	case LevelSummary:
		return "held"
	}
	return "none"
}

func levelOfMode(mode string) Level {
	switch mode {
	case "silent":
		return LevelSilent
	case "summary":
		return LevelSummary
	}
	return LevelOff
}

// Interval is one occurrence of a schedule window.
type Interval struct {
	Start, End time.Time
}

// scheduleSpan is how far around a time the windows are unrolled: more than a week each way, so
// every weekly window has an occurrence on both sides.
const scheduleSpan = 9 * 24 * time.Hour

// Intervals unrolls weekly windows into merged, sorted occurrences around t in loc.
func Intervals(ws []Window, t time.Time, loc *time.Location) []Interval {
	if loc == nil {
		loc = time.Local
	}
	t = t.In(loc)
	var out []Interval
	first := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, loc).Add(-scheduleSpan)
	for day := first; day.Before(t.Add(scheduleSpan)); day = day.AddDate(0, 0, 1) {
		wd := int(day.Weekday())
		if wd == 0 {
			wd = 7
		}
		for _, w := range ws {
			if !containsInt(w.Days, wd) {
				continue
			}
			s, err1 := ParseClock(w.Start)
			e, err2 := ParseClock(w.End)
			if err1 != nil || err2 != nil {
				continue
			}
			start := time.Date(day.Year(), day.Month(), day.Day(), s/60, s%60, 0, 0, loc)
			end := time.Date(day.Year(), day.Month(), day.Day(), e/60, e%60, 0, 0, loc)
			if e <= s {
				end = time.Date(day.Year(), day.Month(), day.Day()+1, e/60, e%60, 0, 0, loc)
			}
			out = append(out, Interval{start, end})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Start.Before(out[j].Start) })
	merged := out[:0]
	for _, iv := range out {
		if n := len(merged); n > 0 && !iv.Start.After(merged[n-1].End) {
			if iv.End.After(merged[n-1].End) {
				merged[n-1].End = iv.End
			}
			continue
		}
		merged = append(merged, iv)
	}
	return merged
}

// Containing returns the occurrence that contains t.
func Containing(ivs []Interval, t time.Time) (Interval, bool) {
	for _, iv := range ivs {
		if !t.Before(iv.Start) && t.Before(iv.End) {
			return iv, true
		}
	}
	return Interval{}, false
}

// NextStart is the first occurrence start after t; NextEnd the first end after t.
func NextStart(ivs []Interval, t time.Time) (time.Time, bool) {
	for _, iv := range ivs {
		if iv.Start.After(t) {
			return iv.Start, true
		}
	}
	return time.Time{}, false
}

func NextEnd(ivs []Interval, t time.Time) (time.Time, bool) {
	for _, iv := range ivs {
		if iv.End.After(t) { // merged occurrences do not overlap, so their ends are sorted too
			return iv.End, true
		}
	}
	return time.Time{}, false
}

// LastEnded returns the latest occurrence that ended at or before t.
func LastEnded(ivs []Interval, t time.Time) (Interval, bool) {
	var out Interval
	ok := false
	for _, iv := range ivs {
		if !iv.End.After(t) {
			out, ok = iv, true
		}
	}
	return out, ok
}

func containsInt(list []int, v int) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// LevelAt is the profile's own level at t: its setting, its timed mute and its schedule. A call
// ignores the schedule except that outside it the call is at most silent.
func (p *Profile) LevelAt(t time.Time, loc *time.Location, call bool) Level {
	if p.Notify == "off" || p.MutedUntil == -1 || p.MutedUntil > t.UnixMilli() {
		return LevelOff
	}
	level := LevelLoud
	if p.Notify == "silent" {
		level = LevelSilent
	}
	if len(p.Schedule) == 0 {
		return level
	}
	if _, in := Containing(Intervals(p.Schedule, t, loc), t); in {
		return level
	}
	if call {
		return min(level, LevelSilent)
	}
	return min(level, levelOfMode(p.Outside))
}

// Quiet is the quiet-hours preference (data-model.md "Profiles").
type Quiet struct {
	Windows   []Window `json:"windows"`
	Mode      string   `json:"mode"`
	SummaryTS int64    `json:"summary_ts"`
}

// ParseQuiet reads the notify.quiet preference; an empty value is no quiet hours.
func ParseQuiet(v string) *Quiet {
	q := &Quiet{Windows: []Window{}, Mode: "silent"}
	if v != "" {
		_ = json.Unmarshal([]byte(v), q)
	}
	if q.Windows == nil {
		q.Windows = []Window{}
	}
	if !oneOf(q.Mode, "silent", "summary", "mute") {
		q.Mode = "silent"
	}
	return q
}

// Encode writes the preference value.
func (q *Quiet) Encode() string {
	b, _ := json.Marshal(q)
	return string(b)
}

// Ceiling is the highest level allowed at t: loud outside quiet hours.
func (q *Quiet) Ceiling(t time.Time, loc *time.Location) (Level, bool) {
	if q == nil || len(q.Windows) == 0 {
		return LevelLoud, false
	}
	if _, in := Containing(Intervals(q.Windows, t, loc), t); in {
		return levelOfMode(q.Mode), true
	}
	return LevelLoud, false
}

// Delivery is the outcome for one message (chat-networks.md "Profiles and notifications").
type Delivery struct {
	Level Level
	// ProfileID is the profile that owns the notification: the one whose level won.
	ProfileID string
	// Profiles are every profile the conversation is in.
	Profiles []string
	// Quiet is set when quiet hours lowered the level.
	Quiet bool
}

// Decide applies the profiles' levels to a conversation at t: the most permissive wins (the
// earliest profile on a tie), and quiet hours cap the result. Calls ignore quiet hours.
func (m *Membership) Decide(c *Conversation, t time.Time, loc *time.Location, quiet *Quiet, call bool) Delivery {
	ids := m.Of(c)
	d := Delivery{Level: LevelOff, Profiles: ids}
	first := true
	for _, id := range ids {
		p := m.Profile(id)
		if p == nil {
			continue
		}
		l := p.LevelAt(t, loc, call)
		if first || l > d.Level {
			d.Level, d.ProfileID = l, id
			first = false
		}
	}
	if !call {
		if ceiling, in := quiet.Ceiling(t, loc); in && ceiling < d.Level {
			d.Level, d.Quiet = ceiling, true
		}
	}
	return d
}
