package calendarinvite

import (
	"errors"
	"strconv"
	"strings"
)

// FeedEvent adds recurrence properties to the shared VEVENT projection.
type FeedEvent struct {
	Event
	Rule             string
	Include, Exclude []Date
	Duration         string
}

var errFeed = errors.New("the calendar contains an invalid or unsupported iCalendar event")

// ParseFeed requires a complete calendar so a truncated or invalid response cannot retract events.
func ParseFeed(raw []byte) ([]FeedEvent, error) {
	lines := unfold(raw, 5<<20)
	var result []FeedEvent
	var stack []string
	var current *FeedEvent
	var seen map[string]bool
	closed, cancel := false, false
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		p := readProperty(line)
		component := strings.ToUpper(p.value)
		switch p.name {
		case "BEGIN":
			if len(stack) >= 12 || closed || len(stack) == 0 && component != "VCALENDAR" ||
				component == "VCALENDAR" && len(stack) != 0 || component == "VEVENT" && len(stack) != 1 {
				return nil, errFeed
			}
			stack = append(stack, component)
			if component == "VEVENT" {
				current, seen = &FeedEvent{}, map[string]bool{}
			}
		case "END":
			if len(stack) == 0 || stack[len(stack)-1] != component {
				return nil, errFeed
			}
			if component == "VEVENT" {
				if current.UID == "" || current.Unsupported || current.Future ||
					current.Recurrence.Kind != "" && !usable(current.Recurrence) ||
					current.Start.Kind != "" && !usable(current.Start) || current.End.Kind != "" && !usable(current.End) {
					return nil, errFeed
				}
				if len(result) >= 4096 {
					return nil, errFeed
				}
				result = append(result, *current)
				current = nil
			}
			stack = stack[:len(stack)-1]
			closed = len(stack) == 0
		default:
			if len(stack) == 0 || p.name == "" {
				return nil, errFeed
			}
			if len(stack) == 1 && p.name == "METHOD" {
				cancel = component == "CANCEL"
			}
			if len(stack) == 2 && current != nil {
				if err := readFeedProperty(current, p, seen); err != nil {
					return nil, err
				}
			}
		}
	}
	if !closed || len(stack) != 0 {
		return nil, errFeed
	}
	for i := range result {
		if cancel {
			result[i].Method = "CANCEL"
		}
		if result[i].Method != "CANCEL" && !usable(result[i].Start) {
			return nil, errFeed
		}
	}
	return result, nil
}

func readFeedProperty(e *FeedEvent, p property, seen map[string]bool) error {
	readEvent(&e.Event, p, seen)
	switch p.name {
	case "RRULE":
		if seen[p.name] || len(p.value) > 512 {
			return errFeed
		}
		e.Rule = strings.ToUpper(p.value)
	case "DURATION":
		if seen[p.name] || len(p.value) > 64 {
			return errFeed
		}
		e.Duration = p.value
	case "EXDATE", "RDATE":
		to := &e.Exclude
		if p.name == "RDATE" {
			to = &e.Include
		}
		for _, value := range strings.Split(p.value, ",") {
			date := parseDate(value, p.params)
			if len(*to) >= 4096 || !usable(date) {
				return errFeed
			}
			*to = append(*to, date)
		}
	case "RECURRENCE-ID":
		if p.params["RANGE"] != "" {
			return errFeed
		}
	case "EXRULE":
		return errFeed
	}
	seen[p.name] = true
	return nil
}

// FeedDuration accepts iCalendar's week/day and hour/minute/second duration fields.
// Days are counted separately so a local day stays a local day at daylight-saving changes.
func FeedDuration(raw string) (days int, seconds int64, err error) {
	raw = strings.TrimPrefix(raw, "+")
	rest, ok := strings.CutPrefix(raw, "P")
	if !ok || rest == "" {
		return 0, 0, errFeed
	}
	date, clock, timed := strings.Cut(rest, "T")
	if strings.HasSuffix(date, "W") && !timed {
		weeks, err := strconv.Atoi(strings.TrimSuffix(date, "W"))
		if err == nil && weeks > 0 && weeks <= 520 {
			return weeks * 7, 0, nil
		}
		return 0, 0, errFeed
	}
	if date != "" {
		n, ok := strings.CutSuffix(date, "D")
		days, err = strconv.Atoi(n)
		if !ok || err != nil || days < 0 || days > 3660 {
			return 0, 0, errFeed
		}
	}
	if timed && clock == "" {
		return 0, 0, errFeed
	}
	for _, unit := range []struct {
		suffix  string
		seconds int64
	}{{"H", 3600}, {"M", 60}, {"S", 1}} {
		if digits, remaining, found := strings.Cut(clock, unit.suffix); found {
			n, err := strconv.ParseInt(digits, 10, 32)
			if err != nil || n < 0 || n > 31622400 {
				return 0, 0, errFeed
			}
			clock = remaining
			seconds += n * unit.seconds
		}
	}
	if clock != "" || seconds > 316224000 || days == 0 && seconds == 0 {
		return 0, 0, errFeed
	}
	return days, seconds, nil
}
