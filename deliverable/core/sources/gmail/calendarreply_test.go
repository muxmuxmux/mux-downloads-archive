package gmail

import (
	"strings"
	"testing"
	"time"

	"most/core/calendarinvite"
)

const fixtureInvite = "BEGIN:VCALENDAR\r\nMETHOD:REQUEST\r\nBEGIN:VEVENT\r\n" +
	"UID:studio@example.com\r\nSEQUENCE:2\r\nDTSTAMP:20261121T090000Z\r\n" +
	"ORGANIZER:mailto:bob@example.com\r\nATTENDEE:mailto:alice@example.net\r\n" +
	"DTSTART:20261126T140000Z\r\nSUMMARY:Studio planning\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"

func TestCalendarReplyUsesAttendeeAndOrganizer(t *testing.T) {
	message := &Parsed{
		From:      []Address{{Addr: "bob@example.com"}},
		To:        []Address{{Addr: "alice@example.net"}},
		ReplyTo:   []Address{{Addr: "other@example.com"}},
		Auth:      AuthResult{DMARC: "pass", Domain: "example.com", Server: GmailAuthServID},
		Calendars: [][]byte{[]byte(fixtureInvite)},
	}
	rows := CalendarInvites(message, "alice@example.net", "gmail")
	if len(rows) != 1 || !rows[0].Authoritative {
		t.Fatalf("invitation: %+v", rows)
	}
	forwarded := *message
	forwarded.From = []Address{{Addr: "other@example.com"}}
	if CalendarInvites(&forwarded, "alice@example.net", "gmail")[0].Authoritative ||
		CalendarInvites(message, "alice+other@example.net", "gmail")[0].Authoritative {
		t.Fatal("forwarded request or different login was authorized")
	}
	out, err := CalendarReplyMessage("alice@example.net", rows[0].Event, "accepted", "reply@example.net", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := Parse(out.Raw)
	if err != nil || len(out.To) != 1 || out.To[0].Addr != "bob@example.com" || len(out.Cc) != 0 ||
		len(parsed.Calendars) != 1 || !strings.Contains(string(parsed.Calendars[0]), "PARTSTAT=ACCEPTED") ||
		parsed.MessageID != "reply@example.net" || !strings.Contains(parsed.PlainText, "Accepted: Studio planning") {
		t.Fatalf("invalid iMIP response: %+v %+v %v", out, parsed, err)
	}
}

func TestCalendarReplyOverSyntheticSMTP(t *testing.T) {
	server := newFakeSMTP(t)
	h := newHarness(t, server.addr)
	ics := strings.ReplaceAll(fixtureInvite, "alice@example.net", me)
	e := calendarinvite.Parse([]byte(ics))[0]
	id := h.acc.CalendarReplyID()
	if status, err := h.acc.SubmitCalendarReply(e, "declined", id, time.Now()); err != nil || status != "sent" {
		t.Fatalf("submission: %s %v", status, err)
	}
	server.mu.Lock()
	defer server.mu.Unlock()
	if len(server.got) != 1 || server.got[0].from != me || len(server.got[0].to) != 1 || server.got[0].to[0] != "bob@example.com" {
		t.Fatalf("unexpected SMTP envelope count or routes")
	}
	got, err := Parse([]byte(server.got[0].data))
	if err != nil || got.MessageID != id || len(got.Calendars) != 1 || !strings.Contains(string(got.Calendars[0]), "PARTSTAT=DECLINED") {
		t.Fatalf("invalid received RSVP: %v", err)
	}
}
