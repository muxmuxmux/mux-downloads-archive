package calendarinvite

import (
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Reply builds the VEVENT response and preserves the value type of a recurrence identifier.
func Reply(e Event, attendee, choice string, now time.Time) (string, error) {
	partstat := map[string]string{"accepted": "ACCEPTED", "tentative": "TENTATIVE", "declined": "DECLINED"}[choice]
	if e.Method != "REQUEST" || e.Unsupported || partstat == "" || Mailbox(attendee) != attendee ||
		Mailbox(e.Organizer) != e.Organizer || e.Organizer == "" || attendee == "" || e.UID == "" {
		return "", errors.New("invalid invitation response")
	}
	listed := false
	for _, addr := range e.Attendees {
		listed = listed || strings.EqualFold(addr, attendee)
	}
	if !listed {
		return "", errors.New("the account is not an attendee")
	}
	lines := []string{"BEGIN:VCALENDAR", "PRODID:-//mux//Calendar//EN", "VERSION:2.0", "METHOD:REPLY"}
	if e.Recurrence.Kind == "zoned" {
		zoneLines, err := occurrenceTimezone(e.Recurrence)
		if err != nil {
			return "", err
		}
		lines = append(lines, zoneLines...)
	}
	lines = append(lines,
		"BEGIN:VEVENT",
		"UID:"+strings.NewReplacer(`\`, `\\`, ";", `\;`, ",", `\,`).Replace(e.UID),
		"DTSTAMP:"+now.UTC().Format("20060102T150405Z"),
		"SEQUENCE:"+strconv.Itoa(e.Sequence),
		"ORGANIZER:mailto:"+url.PathEscape(e.Organizer),
		"ATTENDEE;PARTSTAT="+partstat+":mailto:"+url.PathEscape(attendee),
	)
	switch e.Recurrence.Kind {
	case "date":
		lines = append(lines, "RECURRENCE-ID;VALUE=DATE:"+e.Recurrence.Value)
	case "zoned":
		lines = append(lines, "RECURRENCE-ID;TZID="+e.Recurrence.Zone+":"+e.Recurrence.Value)
	case "utc":
		lines = append(lines, "RECURRENCE-ID:"+e.Recurrence.Value)
	case "floating":
		lines = append(lines, "RECURRENCE-ID:"+e.Recurrence.Value)
	}
	lines = append(lines, "END:VEVENT", "END:VCALENDAR")
	var out strings.Builder
	for _, line := range lines {
		for len(line) > 75 {
			index := 75
			for !utf8.RuneStart(line[index]) {
				index--
			}
			out.WriteString(line[:index])
			out.WriteString("\r\n")
			line = " " + line[index:]
		}
		out.WriteString(line)
		out.WriteString("\r\n")
	}
	return out.String(), nil
}

// A reply names one occurrence. Its VTIMEZONE describes the offset of that occurrence,
// while the original local time and TZID remain in RECURRENCE-ID.
func occurrenceTimezone(d Date) ([]string, error) {
	if strings.ContainsAny(d.Zone, "\r\n\";:") {
		return nil, errors.New("invalid occurrence time zone")
	}
	z, err := time.LoadLocation(d.Zone)
	if err != nil {
		return nil, err
	}
	t := time.UnixMilli(d.Time).In(z)
	wall, err := time.Parse("20060102T150405", d.Value)
	if err != nil {
		return nil, err
	}
	offset := int(wall.Unix() - t.Unix())
	kind := "STANDARD"
	if t.IsDST() {
		kind = "DAYLIGHT"
	}
	sign := "+"
	if offset < 0 {
		sign = "-"
		offset = -offset
	}
	offsetText := fmt.Sprintf("%s%02d%02d", sign, offset/3600, offset%3600/60)
	if seconds := offset % 60; seconds != 0 {
		offsetText += fmt.Sprintf("%02d", seconds)
	}
	start := wall.AddDate(0, 0, -1).Format("20060102T000000")
	return []string{"BEGIN:VTIMEZONE", "TZID:" + d.Zone, "BEGIN:" + kind, "DTSTART:" + start,
		"TZOFFSETFROM:" + offsetText, "TZOFFSETTO:" + offsetText, "END:" + kind, "END:VTIMEZONE"}, nil
}
