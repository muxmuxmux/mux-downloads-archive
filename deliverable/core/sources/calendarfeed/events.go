package calendarfeed

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"most/core/calendarinvite"
)

const MaxOccurrences = 12000

var errRecurrence = errors.New("the calendar contains an unsupported recurrence or too many occurrences")

type Occurrence struct {
	ID               string `json:"event_id"`
	CalendarID       string `json:"calendar_id"`
	Start            int64  `json:"start"`
	End              int64  `json:"end"`
	AllDay           bool   `json:"all_day"`
	Title            string `json:"title"`
	Location         string `json:"location"`
	Description      string `json:"description"`
	Organizer        string `json:"organizer"`
	Zone             string `json:"zone"`
	Cancelled        bool   `json:"cancelled"`
	UID              string `json:"uid"`
	OriginalStart    int64  `json:"original_start"`
	Recurring        bool   `json:"recurring"`
	Floating         bool   `json:"-"`
	OriginalFloating bool   `json:"-"`
	Series           string `json:"-"`
}

type series struct {
	master    *calendarinvite.FeedEvent
	overrides map[int64]calendarinvite.FeedEvent
}

func civilAt(t time.Time, loc *time.Location) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), loc)
}

func instant(d calendarinvite.Date, local *time.Location) time.Time {
	t := time.UnixMilli(d.Time).UTC()
	switch d.Kind {
	case "date", "floating":
		return civilAt(t, local)
	case "zoned":
		if loc, err := time.LoadLocation(d.Zone); err == nil {
			return t.In(loc)
		}
	}
	return t
}

func Parse(ctx context.Context, raw []byte, now time.Time, loc *time.Location) ([]Occurrence, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	events, err := calendarinvite.ParseFeed(raw)
	if err != nil {
		return nil, err
	}
	groups := map[string]*series{}
	for i := range events {
		event := &events[i]
		group := groups[event.UID]
		if group == nil {
			group = &series{overrides: map[int64]calendarinvite.FeedEvent{}}
			groups[event.UID] = group
		}
		if event.Recurrence.Kind == "" {
			if group.master == nil || newer(*event, *group.master) {
				group.master = event
			}
		} else {
			key := instant(event.Recurrence, loc).UnixMilli()
			if prior, ok := group.overrides[key]; !ok || newer(*event, prior) {
				group.overrides[key] = *event
			}
		}
	}
	from, to := now.AddDate(-1, 0, 0), now.AddDate(2, 0, 0)
	out := []Occurrence{}
	budget := 600000
	for uid, group := range groups {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if group.master != nil && group.master.Method == "CANCEL" {
			continue
		}
		if err := group.appendOccurrences(ctx, uid, loc, from, to, &budget, &out); err != nil {
			return nil, err
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Start != out[j].Start {
			return out[i].Start < out[j].Start
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

func newer(a, b calendarinvite.FeedEvent) bool {
	if a.Sequence != b.Sequence {
		return a.Sequence > b.Sequence
	}
	if a.Stamp != b.Stamp {
		return a.Stamp > b.Stamp
	}
	return a.Method == "CANCEL"
}

func (g *series) appendOccurrences(ctx context.Context, uid string, loc *time.Location, from, to time.Time, budget *int, out *[]Occurrence) error {
	seriesKey := digest(uid)
	add := func(e calendarinvite.FeedEvent, start time.Time, original int64, repeats bool) error {
		if e.Method == "CANCEL" {
			return nil
		}
		end, err := occurrenceEnd(e, start, loc)
		if err != nil {
			return err
		}
		if repeats && (!start.Before(to) || !end.After(from) && start.Before(from)) {
			return nil
		}
		if len(*out) >= MaxOccurrences {
			return errRecurrence
		}
		title := strings.TrimSpace(e.Title)
		if title == "" {
			title = "Untitled event"
		}
		key := seriesKey
		originalKind := e.Recurrence.Kind
		if originalKind == "" {
			originalKind = e.Start.Kind
		}
		originalFloating := originalKind == "date" || originalKind == "floating"
		if repeats {
			identityTime := original
			if originalFloating {
				identityTime = civilAt(time.UnixMilli(original).In(loc), time.UTC).UnixMilli()
			}
			key = digest(uid + "\x00" + strconv.FormatInt(identityTime, 10))
		}
		*out = append(*out, Occurrence{ID: key, Series: seriesKey, UID: seriesKey, OriginalStart: original,
			Start: start.UnixMilli(), End: end.UnixMilli(), Title: title, AllDay: e.Start.Kind == "date",
			Location: e.Location, Description: e.Description, Organizer: e.Organizer, Zone: start.Location().String(), Recurring: repeats, Floating: e.Start.Kind == "floating",
			OriginalFloating: originalFloating})
		return nil
	}
	if g.master != nil {
		m := *g.master
		start := instant(m.Start, loc)
		repeats := m.Recurring || len(g.overrides) > 0
		if !repeats {
			return add(m, start, 0, false)
		}
		if start.Year() < 1900 || start.Year() > 2300 {
			return errRecurrence
		}
		excluded := map[int64]bool{}
		for _, d := range m.Exclude {
			if (d.Kind == "date") != (m.Start.Kind == "date") {
				return errRecurrence
			}
			excluded[instant(d, loc).UnixMilli()] = true
		}
		seen := map[int64]bool{}
		addMaster := func(at time.Time) error {
			original := at.UnixMilli()
			if seen[original] || excluded[original] {
				return nil
			}
			if _, edited := g.overrides[original]; edited {
				return nil
			}
			// Dates outside the materialized window are still checked for a valid duration.
			if err := add(m, at, original, true); err != nil {
				return err
			}
			if at.After(from.AddDate(-10, 0, 0)) {
				seen[original] = true
			}
			return nil
		}
		if err := addMaster(start); err != nil {
			return err
		}
		for _, d := range m.Include {
			if (d.Kind == "date") != (m.Start.Kind == "date") {
				return errRecurrence
			}
			if err := addMaster(instant(d, loc).In(start.Location())); err != nil {
				return err
			}
		}
		if m.Rule != "" {
			if err := walkRecurrence(ctx, m.Rule, start, to, budget, func(at time.Time) error {
				if at.Equal(start) {
					return nil
				}
				return addMaster(at)
			}); err != nil {
				return err
			}
		}
	}
	for original, e := range g.overrides {
		if e.Rule != "" || len(e.Include) > 0 || len(e.Exclude) > 0 {
			return errRecurrence
		}
		if e.Method == "CANCEL" {
			continue
		}
		if g.master != nil {
			if (e.Recurrence.Kind == "date") != (g.master.Start.Kind == "date") || (e.Start.Kind == "date") != (g.master.Start.Kind == "date") {
				return errRecurrence
			}
			if e.Title == "" {
				e.Title = g.master.Title
			}
			if e.Location == "" {
				e.Location = g.master.Location
			}
			if e.Description == "" {
				e.Description = g.master.Description
			}
			if e.Organizer == "" {
				e.Organizer = g.master.Organizer
			}
			if e.End.Kind == "" && e.Duration == "" {
				parentStart := instant(g.master.Start, loc)
				parentEnd, err := occurrenceEnd(*g.master, parentStart, loc)
				if err != nil {
					return err
				}
				if parentEnd.After(parentStart) {
					if e.Start.Kind == "date" {
						days := int(civilAt(parentEnd, time.UTC).Sub(civilAt(parentStart, time.UTC)) / (24 * time.Hour))
						e.Duration = fmt.Sprintf("P%dD", days)
					} else {
						e.Duration = fmt.Sprintf("PT%dS", int64(parentEnd.Sub(parentStart)/time.Second))
					}
				}
			}
		}
		if err := add(e, instant(e.Start, loc), original, true); err != nil {
			return err
		}
	}
	return nil
}

func occurrenceEnd(e calendarinvite.FeedEvent, at time.Time, loc *time.Location) (time.Time, error) {
	start := instant(e.Start, loc)
	if e.End.Kind != "" {
		end := instant(e.End, loc)
		if (e.End.Kind == "date") != (e.Start.Kind == "date") || !end.After(start) || e.Duration != "" || end.Sub(start) > 3660*24*time.Hour {
			return time.Time{}, errRecurrence
		}
		if e.Start.Kind == "date" {
			days := int(civilAt(end, time.UTC).Sub(civilAt(start, time.UTC)) / (24 * time.Hour))
			return at.AddDate(0, 0, days), nil
		}
		return at.Add(end.Sub(start)), nil
	}
	if e.Duration != "" {
		days, seconds, err := calendarinvite.FeedDuration(e.Duration)
		if err != nil || e.Start.Kind == "date" && seconds != 0 {
			return time.Time{}, errRecurrence
		}
		return at.AddDate(0, 0, days).Add(time.Duration(seconds) * time.Second), nil
	}
	if e.Start.Kind == "date" {
		return at.AddDate(0, 0, 1), nil
	}
	return at, nil
}

func digest(s string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(s)))
}
