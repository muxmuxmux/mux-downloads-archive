package autoreply

import (
	"testing"
	"time"
)

type header map[string]string

func (h header) Get(key string) string { return h[key] }
func (h header) Has(key string) bool   { _, ok := h[key]; return ok }

func TestIsAutoReplyHeaders(t *testing.T) {
	cases := []struct {
		name     string
		h        header
		subject  string
		replying bool
		want     bool
	}{
		{"auto-replied", header{"Auto-Submitted": "auto-replied"}, "Hello", false, true},
		{"auto-replied with parameters", header{"Auto-Submitted": "Auto-Replied; owner-email=alice@example.com"}, "Hello", false, true},
		{"auto-generated answering a message", header{"Auto-Submitted": "auto-generated"}, "Re: Lunch", true, true},
		{"auto-generated with an auto-reply subject", header{"Auto-Submitted": "auto-generated"}, "Automatic reply: Lunch", false, true},
		{"auto-generated stand-alone notice", header{"Auto-Submitted": "auto-generated"}, "Your code is 123456", false, false},
		{"auto-submitted no", header{"Auto-Submitted": "no"}, "Re: Lunch", true, false},
		{"x-autoreply yes", header{"X-Autoreply": "yes"}, "Hello", false, true},
		{"x-autoreply empty", header{"X-Autoreply": ""}, "Hello", false, true},
		{"x-autoreply no", header{"X-Autoreply": "no"}, "Hello", false, false},
		{"x-autorespond", header{"X-Autorespond": "Out of office"}, "Hello", false, true},
		{"precedence auto_reply", header{"Precedence": "auto_reply"}, "Hello", false, true},
		{"precedence bulk", header{"Precedence": "bulk"}, "Hello", false, false},
		{"x-auto-response-suppress is not a signal", header{"X-Auto-Response-Suppress": "All"}, "Re: Lunch", true, false},
		{"no headers", header{}, "Re: Lunch", true, false},
		{"subject prefix answering a message", header{}, "Automatic reply: Lunch", true, true},
		{"slovak subject prefix answering", header{}, "Automatická odpoveď: Obed", true, true},
		{"czech subject prefix answering", header{}, "Automatická odpověď: Oběd", true, true},
		{"german subject prefix answering", header{}, "Abwesend: Mittagessen", true, true},
		{"french subject prefix answering", header{}, "Réponse automatique : Déjeuner", true, true},
		{"auto-reply subject answering", header{}, "Auto-Reply: Lunch", true, true},
	}
	for _, c := range cases {
		if got := IsAutoReply(c.h, c.subject, c.replying); got != c.want {
			t.Errorf("%s: IsAutoReply = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestSubjectAloneIsNotAnAutoReply(t *testing.T) {
	for _, subject := range []string{"Out of office plans", "Out of Office party on Friday", "Automatic reply: test", "Abwesend nächste Woche", "Auto-Reply rules for the team"} {
		if IsAutoReply(header{}, subject, false) {
			t.Errorf("a new human email %q was flagged as an auto-reply", subject)
		}
	}
	if IsAutoReply(nil, "Out of office plans", false) {
		t.Error("nil header with a new email was flagged")
	}
}

func TestIsOutOfOffice(t *testing.T) {
	cases := []struct {
		subject, text string
		want          bool
	}{
		{"Automatic reply: Lunch", "Thanks for your email.", true},
		{"Re: Lunch", "I am out of the office with limited access to email.", true},
		{"Re: Lunch", "I'm on vacation until December 12.", true},
		{"Re: Lunch", "Ich bin abwesend.", true},
		{"Re: Lunch", "Som mimo kancelárie.", true},
		{"Re: Lunch", "Momentálne som na dovolenke.", true},
		{"Re: Ticket 4411", "We received your request and will answer within 2 business days.", false},
	}
	for _, c := range cases {
		if got := IsOutOfOffice(c.subject, c.text); got != c.want {
			t.Errorf("IsOutOfOffice(%q, %q) = %v, want %v", c.subject, c.text, got, c.want)
		}
	}
}

func TestReturnDate(t *testing.T) {
	// Tuesday, December 1, 2026, 09:30 in UTC-5.
	loc := time.FixedZone("UTC-5", -5*3600)
	ref := time.Date(2026, time.December, 1, 9, 30, 0, 0, loc)
	day := func(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, loc) }
	cases := []struct {
		text string
		want time.Time
		back bool
		past bool
		ok   bool
	}{
		{"I am out of the office until December 12.", day(2026, 12, 12), false, false, true},
		{"Away till Dec 12th with no access to email", day(2026, 12, 12), false, false, true},
		{"Out of office through 12/12.", day(2026, 12, 12), false, false, true},
		{"I will be back on 12/15/2026.", day(2026, 12, 15), true, false, true},
		{"Returning Monday, Jan 5.", day(2027, 1, 5), true, false, true},
		{"I return on 15 December.", day(2026, 12, 15), true, false, true},
		{"Back in the office on the 3rd of January 2027.", day(2027, 1, 3), true, false, true},
		{"Out until 2026-12-18.", day(2026, 12, 18), false, false, true},
		{"Back on 15/12/2026.", day(2026, 12, 15), true, false, true},
		{"Back Monday.", day(2026, 12, 7), true, false, true},
		{"Out until Tuesday.", day(2026, 12, 1), false, false, true},
		{"Away until Dec 1.", day(2026, 12, 1), false, false, true},
		{"Away until Nov 20.", day(2027, 11, 20), false, false, true},
		{"Away until November 20, 2026.", day(2026, 11, 20), false, true, true},
		{"Away until Dec 12, 2028.", day(2028, 12, 12), false, true, true},
		{"I'll get back to you soon. Out until Dec 9.", day(2026, 12, 9), false, false, true},
		{"Out until February 30.", time.Time{}, false, false, false},
		{"I am out of the office with limited access.", time.Time{}, false, false, false},
	}
	for _, c := range cases {
		r, past, ok := ReturnDate(c.text, ref)
		if ok != c.ok || past != c.past || (ok && (!r.Day.Equal(c.want) || r.Back != c.back)) {
			t.Errorf("ReturnDate(%q) = %v back=%v past=%v ok=%v; want %v back=%v past=%v ok=%v",
				c.text, r.Day, r.Back, past, ok, c.want, c.back, c.past, c.ok)
		}
	}
}

func TestOutOfOfficeStatus(t *testing.T) {
	loc := time.FixedZone("UTC+1", 3600)
	sent := time.Date(2026, time.December, 1, 9, 30, 0, 0, loc)
	cases := []struct {
		subject, text string
		want          string
		expires       time.Time
		ok            bool
	}{
		{"Automatic reply: Lunch", "I am out of the office until December 12.", "Out of office until Dec 12",
			time.Date(2026, 12, 13, 0, 0, 0, 0, loc), true},
		{"Automatic reply: Lunch", "Back on 12/15/2026.", "Out of office, back Dec 15",
			time.Date(2026, 12, 16, 0, 0, 0, 0, loc), true},
		{"Automatic reply: Lunch", "Returning Monday, Jan 5.", "Out of office, back Jan 5, 2027",
			time.Date(2027, 1, 6, 0, 0, 0, 0, loc), true},
		{"Automatic reply: Lunch", "Thanks for your message.", "Out of office", sent.Add(DefaultAway), true},
		{"Automatic reply: Lunch", "I was away until November 20, 2026.", "", time.Time{}, false},
		{"Re: Ticket 4411", "We will answer by Dec 3.", "", time.Time{}, false},
	}
	for _, c := range cases {
		got, ok := OutOfOffice(c.subject, c.text, sent)
		if ok != c.ok || (ok && (got.Text != c.want || !got.Expires.Equal(c.expires))) {
			t.Errorf("OutOfOffice(%q) = %v ok=%v; want %q until %v ok=%v", c.text, got, ok, c.want, c.expires, c.ok)
		}
	}
}
