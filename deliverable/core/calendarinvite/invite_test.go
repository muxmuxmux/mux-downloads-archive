package calendarinvite

import (
	"strings"
	"testing"
	"time"
)

const single = "BEGIN:VCALENDAR\r\nMETHOD:REQUEST\r\nBEGIN:VEVENT\r\n" +
	"UID:occurrence@example.com\r\nSEQUENCE:3\r\nDTSTAMP:20261122T080000Z\r\n" +
	"ORGANIZER;CN=\"Bob: Studio\":mailto:bob@example.com\r\n" +
	"ATTENDEE;CN=Alice:mailto:alice+studio@example.com\r\n" +
	"RECURRENCE-ID;TZID=America/Toronto:20261101T110000\r\n" +
	"DTSTART;TZID=America/Toronto:20261101T110000\r\nDTEND;TZID=America/Toronto:20261101T120000\r\n" +
	"SUMMARY:Studio planning\r\nLOCATION:Room A\\, North building\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"

func TestCalendarInviteOccurrenceAndReply(t *testing.T) {
	events := Parse([]byte(single))
	if len(events) != 1 || events[0].Unsupported || events[0].Location != "Room A, North building" {
		t.Fatalf("invitation: %+v", events)
	}
	e := events[0]
	raw, err := Reply(e, "alice+studio@example.com", "tentative", time.Unix(1770000000, 0))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"PRODID:-//mux//Calendar//EN", "UID:occurrence@example.com", "METHOD:REPLY", "SEQUENCE:3", "ATTENDEE;PARTSTAT=TENTATIVE:mailto:alice+studio@example.com",
		"ORGANIZER:mailto:bob@example.com", "RECURRENCE-ID;TZID=America/Toronto:20261101T110000", "BEGIN:VTIMEZONE", "TZOFFSETTO:-0500"} {
		if !strings.Contains(raw, want+"\r\n") {
			t.Errorf("missing %s in %q", want, raw)
		}
	}
	if _, err := Reply(e, "alice@example.com", "accepted", time.Now()); err == nil {
		t.Fatal("different mailbox may not respond")
	}
}

func TestCalendarInviteRefusesIncompleteComponentAndUnsupportedZone(t *testing.T) {
	if rows := Parse([]byte(strings.Replace(single, "END:VCALENDAR", "", 1))); len(rows) != 0 {
		t.Fatal("accepted truncated invite")
	}
	unknown := Parse([]byte(strings.ReplaceAll(single, "America/Toronto", "Missing/Zone")))
	if len(unknown) != 1 || !unknown[0].Unsupported {
		t.Fatalf("unsupported zone: %+v", unknown)
	}
	allDay := single
	allDay = strings.ReplaceAll(allDay, "TZID=America/Toronto:20261101T110000", "VALUE=DATE:20261101")
	allDay = strings.ReplaceAll(allDay, "TZID=America/Toronto:20261101T120000", "VALUE=DATE:20261102")
	e := Parse([]byte(allDay))
	if len(e) != 1 || e[0].Start.Kind != "date" {
		t.Fatalf("all-day: %+v", e)
	}
	reply, err := Reply(e[0], "alice+studio@example.com", "declined", time.Now())
	if err != nil || !strings.Contains(reply, "RECURRENCE-ID;VALUE=DATE:20261101\r\n") {
		t.Fatalf("all-day reply: %q %v", reply, err)
	}
}

func TestCalendarInviteDSTResolvesFirstRepeatedHour(t *testing.T) {
	date := parseDate("20261101T013000", map[string]string{"TZID": "America/Toronto"})
	if got := time.UnixMilli(date.Time).UTC().Format(time.RFC3339); got != "2026-11-01T05:30:00Z" {
		t.Fatal(got)
	}
}

func TestCalendarInviteUnfoldBoundsLogicalLines(t *testing.T) {
	prefix := "BEGIN:VCALENDAR\r\nBEGIN:VEVENT\r\nUID:fixture\r\nDESCRIPTION:"
	tail := "\r\nDTSTART:20260301T090000Z\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"
	bad := []byte(prefix + strings.Repeat("\r\n x", maxCalendarLine) + tail)
	if _, err := ParseFeed(bad); err == nil || unfold(bad, 1<<20) != nil {
		t.Fatal("oversized logical line was accepted")
	}
	ok := []byte(prefix + "long\r\n\t description" + tail)
	events, err := ParseFeed(ok)
	if err != nil || len(events) != 1 || events[0].Description != "long description" {
		t.Fatalf("ordinary folding failed: %+v, %v", events, err)
	}
}
