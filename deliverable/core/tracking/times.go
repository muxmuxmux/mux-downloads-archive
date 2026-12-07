package tracking

import (
	"regexp"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // airport zones on phones without zoneinfo
)

// localLayout is how local wall-clock times are kept: no zone, minutes only.
const localLayout = "2006-01-02T15:04"

// parseISO reads a schema.org date or date-time. With an offset, the time is local at that offset
// and its instant is known. Without one, it is local at zone (the place's zone when known); with no
// zone at all the instant is a guess in fallback, and ZoneKnown stays false.
func parseISO(s string, zone, fallback *time.Location) Times {
	s = strings.TrimSpace(s)
	if s == "" {
		return Times{}
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04Z07:00", "2006-01-02T15:04:05.999999999Z07:00"} {
		if t, err := time.Parse(layout, s); err == nil {
			if zone != nil {
				t = t.In(zone)
			}
			return Times{Local: t.Format(localLayout), TS: t.UnixMilli(), ZoneKnown: true}
		}
	}
	for _, layout := range []string{"2006-01-02T15:04:05", "2006-01-02T15:04", "2006-01-02 15:04:05", "2006-01-02 15:04", "2006-01-02"} {
		loc := zone
		known := zone != nil
		if loc == nil {
			loc = fallback
		}
		if loc == nil {
			loc = time.Local
		}
		if t, err := time.ParseInLocation(layout, s, loc); err == nil {
			local := t.Format(localLayout)
			if layout == "2006-01-02" {
				local = t.Format("2006-01-02")
			}
			return Times{Local: local, TS: t.UnixMilli(), ZoneKnown: known}
		}
	}
	return Times{}
}

// atLocal makes Times from a local wall-clock time at a zone.
func atLocal(t time.Time, zone, fallback *time.Location) Times {
	loc, known := zone, zone != nil
	if loc == nil {
		loc = fallback
	}
	if loc == nil {
		loc = time.Local
	}
	w := time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), 0, 0, loc)
	return Times{Local: w.Format(localLayout), TS: w.UnixMilli(), ZoneKnown: known}
}

var months = map[string]time.Month{
	"jan": 1, "january": 1, "feb": 2, "february": 2, "mar": 3, "march": 3, "apr": 4, "april": 4, "may": 5,
	"jun": 6, "june": 6, "jul": 7, "july": 7, "aug": 8, "august": 8, "sep": 9, "sept": 9, "september": 9,
	"oct": 10, "october": 10, "nov": 11, "november": 11, "dec": 12, "december": 12,
}

const monthAlt = `jan(?:uary)?|feb(?:ruary)?|mar(?:ch)?|apr(?:il)?|may|june?|july?|aug(?:ust)?|sep(?:t(?:ember)?)?|oct(?:ober)?|nov(?:ember)?|dec(?:ember)?`

var (
	// "12 Dec 2026", "Fri, 12 December", "12-Dec-26"
	dayMonthRe = regexp.MustCompile(`(?i)\b(\d{1,2})(?:st|nd|rd|th)?[ \-]+(` + monthAlt + `)\.?(?:[ \-,]+(\d{4}|\d{2}))?\b`)
	// "Dec 12, 2026", "December 12"
	monthDayRe = regexp.MustCompile(`(?i)\b(` + monthAlt + `)\.?[ ]+(\d{1,2})(?:st|nd|rd|th)?(?:,?[ ]+(\d{4}))?\b`)
	isoDateRe  = regexp.MustCompile(`\b(20\d{2})-(\d{2})-(\d{2})\b`)
	// "12.12.2026", day first, as European airlines write it.
	dotDateRe = regexp.MustCompile(`\b(\d{1,2})\.(\d{1,2})\.(20\d{2})\b`)
	// "18:30", "6:30 PM", "6:30pm", "6 PM"
	clockRe = regexp.MustCompile(`(?i)\b([01]?\d|2[0-3])(?::|h)([0-5]\d)\s*([ap]\.?m\.?)?|\b(1[0-2]|0?[1-9])\s*([ap]\.?m\.?)`)
)

// dateHit is a date found in text, with its position.
type dateHit struct {
	pos  int
	end  int
	date time.Time // midnight, in UTC as a plain date
}

// findDates finds the dates in text. A date without a year is the next one on or after ref.
func findDates(text string, ref time.Time) []dateHit {
	var out []dateHit
	add := func(pos, end int, y int, m time.Month, d int) {
		if d < 1 || d > 31 || m < 1 || m > 12 {
			return
		}
		if y == 0 {
			y = ref.Year()
			cand := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
			refDay := time.Date(ref.Year(), ref.Month(), ref.Day(), 0, 0, 0, 0, time.UTC)
			// A date well before the message is next year's (a December email about January).
			if cand.Before(refDay.AddDate(0, 0, -31)) {
				y++
			}
		} else if y < 100 {
			y += 2000
		}
		t := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
		if t.Day() != d {
			return
		}
		for _, o := range out {
			if o.pos <= pos && pos < o.end || pos <= o.pos && o.pos < end {
				return
			}
		}
		out = append(out, dateHit{pos, end, t})
	}
	for _, m := range isoDateRe.FindAllStringSubmatchIndex(text, -1) {
		y, _ := strconv.Atoi(text[m[2]:m[3]])
		mo, _ := strconv.Atoi(text[m[4]:m[5]])
		d, _ := strconv.Atoi(text[m[6]:m[7]])
		add(m[0], m[1], y, time.Month(mo), d)
	}
	for _, m := range dotDateRe.FindAllStringSubmatchIndex(text, -1) {
		d, _ := strconv.Atoi(text[m[2]:m[3]])
		mo, _ := strconv.Atoi(text[m[4]:m[5]])
		y, _ := strconv.Atoi(text[m[6]:m[7]])
		add(m[0], m[1], y, time.Month(mo), d)
	}
	for _, m := range dayMonthRe.FindAllStringSubmatchIndex(text, -1) {
		d, _ := strconv.Atoi(text[m[2]:m[3]])
		mo := months[strings.ToLower(text[m[4]:m[5]])]
		y := 0
		if m[6] >= 0 {
			y, _ = strconv.Atoi(text[m[6]:m[7]])
		}
		add(m[0], m[1], y, mo, d)
	}
	for _, m := range monthDayRe.FindAllStringSubmatchIndex(text, -1) {
		mo := months[strings.ToLower(text[m[2]:m[3]])]
		d, _ := strconv.Atoi(text[m[4]:m[5]])
		y := 0
		if m[6] >= 0 {
			y, _ = strconv.Atoi(text[m[6]:m[7]])
		}
		add(m[0], m[1], y, mo, d)
	}
	sortHits(out)
	return out
}

func sortHits(h []dateHit) {
	for i := 1; i < len(h); i++ {
		for j := i; j > 0 && h[j].pos < h[j-1].pos; j-- {
			h[j], h[j-1] = h[j-1], h[j]
		}
	}
}

// DatesIn lists the dates a text names, in order, a date without a year placed on or after ref.
func DatesIn(text string, ref time.Time) []time.Time {
	var out []time.Time
	for _, h := range findDates(text, ref) {
		out = append(out, h.date)
	}
	return out
}

// DateHit is a date found in text and where.
type DateHit struct {
	Pos  int
	Date time.Time
}

// DateHitsIn lists the dates a text names with their positions.
func DateHitsIn(text string, ref time.Time) []DateHit {
	var out []DateHit
	for _, h := range findDates(text, ref) {
		out = append(out, DateHit{h.pos, h.date})
	}
	return out
}

// clockHit is a time of day found in text.
type clockHit struct {
	pos, end int
	h, m     int
}

func findClocks(text string) []clockHit {
	var out []clockHit
	for _, m := range clockRe.FindAllStringSubmatchIndex(text, -1) {
		var h, mi int
		var ampm string
		if m[2] >= 0 {
			h, _ = strconv.Atoi(text[m[2]:m[3]])
			mi, _ = strconv.Atoi(text[m[4]:m[5]])
			if m[6] >= 0 {
				ampm = text[m[6]:m[7]]
			}
		} else {
			h, _ = strconv.Atoi(text[m[8]:m[9]])
			ampm = text[m[10]:m[11]]
		}
		ampm = strings.ToLower(strings.ReplaceAll(ampm, ".", ""))
		if ampm != "" {
			if h > 12 {
				continue
			}
			if ampm == "pm" && h < 12 {
				h += 12
			} else if ampm == "am" && h == 12 {
				h = 0
			}
		}
		out = append(out, clockHit{m[0], m[1], h, mi})
	}
	return out
}

// Labels for dates and times on cards and titles.

// DayLabel is "Fri 12 Dec" for a local time or date.
func DayLabel(local string) string {
	t, ok := parseLocal(local)
	if !ok {
		return ""
	}
	return t.Format("Mon 2 Jan")
}

// TimeLabel is "Fri 12 Dec 18:30", or the day alone for a date.
func TimeLabel(local string) string {
	t, ok := parseLocal(local)
	if !ok {
		return ""
	}
	if len(local) <= 10 {
		return t.Format("Mon 2 Jan")
	}
	return t.Format("Mon 2 Jan 15:04")
}

// ClockLabel is "18:30".
func ClockLabel(local string) string {
	t, ok := parseLocal(local)
	if !ok || len(local) <= 10 {
		return ""
	}
	return t.Format("15:04")
}

// LocalTime reads a local wall-clock time or date as kept on a card.
func LocalTime(local string) (time.Time, bool) { return parseLocal(local) }

func parseLocal(local string) (time.Time, bool) {
	for _, layout := range []string{localLayout, "2006-01-02"} {
		if t, err := time.Parse(layout, local); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// RangeLabel is "12–15 Dec", or "30 Dec – 2 Jan".
func RangeLabel(a, b string) string {
	ta, ok1 := parseLocal(a)
	tb, ok2 := parseLocal(b)
	switch {
	case !ok1:
		return ""
	case !ok2 || ta.Format("2006-01-02") == tb.Format("2006-01-02"):
		return ta.Format("2 Jan")
	case ta.Month() == tb.Month() && ta.Year() == tb.Year():
		return ta.Format("2") + "–" + tb.Format("2 Jan")
	}
	return ta.Format("2 Jan") + " – " + tb.Format("2 Jan")
}
