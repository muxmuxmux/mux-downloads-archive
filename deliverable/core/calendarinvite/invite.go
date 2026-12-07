// Package calendarinvite reads iTIP meeting requests and builds their iMIP replies.
package calendarinvite

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/mail"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

type Date struct {
	Value string `json:"value,omitempty"`
	Zone  string `json:"zone,omitempty"`
	Kind  string `json:"kind,omitempty"`
	Time  int64  `json:"time,omitempty"`
}

type Event struct {
	UID         string            `json:"uid"`
	Organizer   string            `json:"organizer"`
	SentBy      string            `json:"sent_by,omitempty"`
	Attendees   []string          `json:"attendees,omitempty"`
	Attendance  map[string]string `json:"attendance,omitempty"`
	Title       string            `json:"title"`
	Location    string            `json:"location,omitempty"`
	Description string            `json:"description,omitempty"`
	Start       Date              `json:"start"`
	End         Date              `json:"end"`
	Recurrence  Date              `json:"recurrence"`
	Sequence    int               `json:"sequence"`
	Stamp       int64             `json:"stamp"`
	Method      string            `json:"method"`
	Recurring   bool              `json:"recurring,omitempty"`
	Future      bool              `json:"future,omitempty"`
	Unsupported bool              `json:"unsupported,omitempty"`
}

func Mailbox(value string) string {
	if strings.ContainsAny(value, "\r\n\x00") {
		return ""
	}
	v := strings.TrimSpace(value)
	addr, err := mail.ParseAddress(v)
	if err != nil || addr.Address != v || strings.ContainsAny(addr.Address, "\r\n,;:<>") {
		return ""
	}
	return v
}

func calendarMailbox(value string) string {
	if !strings.HasPrefix(strings.ToLower(value), "mailto:") {
		return ""
	}
	decoded, err := url.PathUnescape(value[7:])
	if err != nil {
		return ""
	}
	return Mailbox(decoded)
}

func (e Event) Key() string {
	return hash(strings.ToLower(e.Organizer), e.UID, e.Recurrence.Key())
}

func (e Event) SeriesKey() string {
	return hash(strings.ToLower(e.Organizer), e.UID, "")
}

func (e Event) Revision() string {
	data, _ := json.Marshal(e)
	return hash(string(data))
}

func (d Date) Key() string {
	if d.Kind == "zoned" || d.Kind == "utc" {
		return strconv.FormatInt(d.Time, 10)
	}
	return d.Value
}

func hash(values ...string) string {
	data, _ := json.Marshal(values)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func parseDate(value string, params map[string]string) Date {
	d := Date{Value: value, Zone: params["TZID"]}
	layout := "20060102T150405"
	loc := time.UTC
	switch {
	case params["VALUE"] == "DATE" || len(value) == 8:
		d.Kind, layout = "date", "20060102"
	case strings.HasSuffix(value, "Z"):
		d.Kind, layout = "utc", "20060102T150405Z"
	case d.Zone != "":
		d.Kind = "zoned"
		if l, err := time.LoadLocation(d.Zone); err == nil {
			loc = l
		} else {
			d.Kind = "unknown"
			return d
		}
	default:
		d.Kind = "floating"
	}
	t, err := time.ParseInLocation(layout, value, loc)
	if err == nil && d.Kind == "zoned" {
		t, err = resolveLocalDateTime(value, loc)
	}
	if err != nil {
		d.Kind = "invalid"
		return d
	}
	d.Time = t.UnixMilli()
	return d
}

func resolveLocalDateTime(value string, loc *time.Location) (time.Time, error) {
	const layout = "20060102T150405"
	wall, err := time.Parse(layout, value)
	if err != nil {
		return time.Time{}, err
	}
	_, before := wall.Add(-36 * time.Hour).In(loc).Zone()
	_, after := wall.Add(36 * time.Hour).In(loc).Zone()
	first := wall.Add(-time.Duration(before) * time.Second)
	second := wall.Add(-time.Duration(after) * time.Second)
	switch {
	case first.In(loc).Format(layout) == value && second.In(loc).Format(layout) == value:
		if second.Before(first) {
			return second, nil
		}
		return first, nil
	case second.In(loc).Format(layout) == value:
		return second, nil
	default:
		return first, nil
	}
}

type property struct {
	name, value string
	params      map[string]string
}

func readProperty(line string) property {
	name, value, found := cutUnquoted(line, ':')
	if !found {
		return property{}
	}
	prop, params, _ := cutUnquoted(name, ';')
	p := property{strings.ToUpper(prop), value, map[string]string{}}
	for params != "" {
		var part string
		part, params, _ = cutUnquoted(params, ';')
		if key, val, ok := strings.Cut(part, "="); ok {
			p.params[strings.ToUpper(key)] = strings.Trim(val, `"`)
		}
	}
	return p
}

func cutUnquoted(s string, delimiter rune) (string, string, bool) {
	quoted := false
	for i, r := range s {
		if r == '"' {
			quoted = !quoted
		}
		if r == delimiter && !quoted {
			return s[:i], s[i+1:], true
		}
	}
	return s, "", false
}

var unescape = strings.NewReplacer(`\n`, "\n", `\N`, "\n", `\,`, ",", `\;`, ";", `\\`, `\`)

const maxCalendarLine = 64 << 10

func unfold(raw []byte, max int) []string {
	if len(raw) > max || !utf8.Valid(raw) || bytes.IndexByte(raw, 0) >= 0 {
		return nil
	}
	var lines []string
	var logical []byte
	haveLine := false
	for len(raw) != 0 {
		line, rest, newline := bytes.Cut(raw, []byte{'\n'})
		raw = rest
		if newline && len(line) != 0 && line[len(line)-1] == '\r' {
			line = line[:len(line)-1]
		}
		if bytes.IndexByte(line, '\r') >= 0 {
			return nil
		}
		if len(line) != 0 && (line[0] == ' ' || line[0] == '\t') {
			if !haveLine || len(line)-1 > maxCalendarLine-len(logical) {
				return nil
			}
			logical = append(logical, line[1:]...)
			continue
		}
		if len(line) > maxCalendarLine {
			return nil
		}
		if haveLine {
			lines = append(lines, string(logical))
		}
		logical = append(logical[:0], line...)
		haveLine = len(logical) != 0
	}
	if haveLine {
		lines = append(lines, string(logical))
	}
	return lines
}

func Parse(raw []byte) []Event {
	lines := unfold(raw, 1<<20)
	var out []Event
	var stack []string
	var e *Event
	var seen map[string]bool
	method, closed := "", false
	for _, line := range lines {
		p := readProperty(line)
		switch p.name {
		case "BEGIN":
			component := strings.ToUpper(p.value)
			if len(stack) == 0 && (closed || component != "VCALENDAR") {
				return nil
			}
			stack = append(stack, component)
			if len(stack) == 2 && component == "VEVENT" {
				e, seen = &Event{}, map[string]bool{}
			}
		case "END":
			component := strings.ToUpper(p.value)
			if len(stack) == 0 || stack[len(stack)-1] != component {
				return nil
			}
			if len(stack) == 2 && e != nil && component == "VEVENT" {
				if e.UID != "" && e.Organizer != "" {
					out = append(out, *e)
				}
				e = nil
			}
			stack = stack[:len(stack)-1]
			closed = len(stack) == 0
		default:
			if len(stack) == 1 && p.name == "METHOD" {
				if method != "" {
					return nil
				}
				method = strings.ToUpper(strings.TrimSpace(p.value))
			}
			if len(stack) == 2 && e != nil {
				readEvent(e, p, seen)
			}
		}
		if len(stack) > 20 || len(out) > 128 {
			return nil
		}
	}
	if !closed || len(stack) > 0 || (method != "REQUEST" && method != "CANCEL") {
		return nil
	}
	for i := range out {
		e := &out[i]
		if e.Method != "CANCEL" {
			e.Method = method
		}
		if e.Method == "REQUEST" && (!usable(e.Start) || e.Stamp == 0) {
			e.Unsupported = true
		}
		if e.Recurrence.Kind != "" && (!usable(e.Recurrence) || e.Future && e.Method == "REQUEST") {
			e.Unsupported = true
		}
	}
	return out
}

func usable(d Date) bool { return d.Kind != "" && d.Kind != "invalid" && d.Kind != "unknown" }

func readEvent(e *Event, p property, seen map[string]bool) {
	switch p.name {
	case "UID", "ORGANIZER", "DTSTART", "DTEND", "DTSTAMP", "SEQUENCE", "RECURRENCE-ID":
		if seen[p.name] {
			e.Unsupported = true
		}
		seen[p.name] = true
	}
	switch p.name {
	case "UID":
		e.UID = unescape.Replace(p.value)
		if len(e.UID) > 1024 || strings.ContainsAny(e.UID, "\r\n") {
			e.UID = ""
		}
	case "ORGANIZER":
		e.Organizer = calendarMailbox(p.value)
		e.SentBy = calendarMailbox(p.params["SENT-BY"])
	case "ATTENDEE":
		if addr := calendarMailbox(p.value); addr != "" && len(e.Attendees) < 256 {
			e.Attendees = append(e.Attendees, addr)
			if status := strings.ToLower(p.params["PARTSTAT"]); status == "accepted" || status == "tentative" || status == "declined" {
				if e.Attendance == nil {
					e.Attendance = map[string]string{}
				}
				e.Attendance[strings.ToLower(addr)] = status
			}
		}
	case "SUMMARY":
		e.Title = shortText(p.value, 512)
	case "LOCATION":
		e.Location = shortText(p.value, 1024)
	case "DESCRIPTION":
		e.Description = shortText(p.value, 2000)
	case "DTSTART":
		e.Start = parseDate(p.value, p.params)
	case "DTEND":
		e.End = parseDate(p.value, p.params)
	case "DTSTAMP":
		if d := parseDate(p.value, p.params); d.Kind == "utc" {
			e.Stamp = d.Time
		}
	case "SEQUENCE":
		n, err := strconv.ParseInt(p.value, 10, 32)
		if err != nil || n < 0 {
			e.Unsupported = true
		} else {
			e.Sequence = int(n)
		}
	case "RECURRENCE-ID":
		e.Recurrence = parseDate(p.value, p.params)
		e.Future = strings.EqualFold(p.params["RANGE"], "THISANDFUTURE")
	case "RRULE", "RDATE":
		e.Recurring = true
	case "STATUS":
		if strings.EqualFold(p.value, "CANCELLED") {
			e.Method = "CANCEL"
		}
	}
}

func shortText(s string, limit int) string {
	s = unescape.Replace(s)
	if len(s) <= limit {
		return s
	}
	for limit > 0 && !utf8.RuneStart(s[limit]) {
		limit--
	}
	return s[:limit]
}
