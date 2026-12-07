package otp

import (
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"most/core/tracking"
)

// Messages that never hold a one-time code (views.md "One-time codes"): calendar mail, meeting
// invitations and dial-ins. Numbers that are never codes: what Tracking finds in the same message.

// IsEmail reports an email: an email network, or a message with a subject.
func IsEmail(in Input) bool {
	switch in.Network {
	case "gmail", "outlook", "email", "imap", "pop3":
		return true
	}
	return in.Subject != ""
}

// firstRunes is s cut to its first n characters, at a word end when one is near.
func firstRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	rs := []rune(s)[:n]
	for i := len(rs) - 1; i > n-24 && i > 0; i-- {
		if unicode.IsSpace(rs[i]) {
			return string(rs[:i])
		}
	}
	return string(rs)
}

// calendarSubjects start the (folded) subject of an invitation, a reply to one or an update.
var calendarSubjects = []string{
	"invitation:", "updated invitation", "invitation updated", "new invitation", "invitation from",
	"accepted:", "declined:", "tentatively accepted:", "tentative:", "canceled:", "cancelled:",
	"canceled event", "cancelled event", "event canceled", "event cancelled", "updated event",
	"new event:", "event invitation", "meeting invitation", "meeting request", "meeting canceled",
	"meeting cancelled", "meeting updated", "proposed new time", "new time proposed",
	"pozvanka:", "pozvanka na", "aktualizovana pozvanka", "nova pozvanka", "prijate:", "odmietnute:",
	"predbezne prijate:", "zrusena udalost", "zrusene:", "zrusena schodzka", "zrusena:",
	"pozvanka - ", "aktualizovana udalost", "einladung:", "aktualisierte einladung", "angenommen:",
	"abgelehnt:", "abgesagt:",
}

// calendarBodies are phrases of Google Calendar's and Outlook's invitation templates (folded).
var calendarBodies = []string{
	"invitation from google calendar", "you are receiving this email because you are an attendee",
	"forwarding this invitation could allow", "view all guest info", "reply for ", "more options: https://calendar.google.com",
	"https://calendar.google.com/calendar/event", "invitation.ics", "invite.ics",
	"google kalendar pozvanka", "pozvanka z kalendara google", "toto e-mailove upozornenie je zasielane",
	"accept tentative decline", "prijat predbezne odmietnut",
}

// CalendarMail reports calendar mail: an email with a text/calendar part or an .ics attachment, an
// invitation subject, or an invitation template.
func CalendarMail(in Input) bool {
	if in.Calendar {
		return true
	}
	for _, a := range in.Attachments {
		l := strings.ToLower(strings.TrimSpace(a))
		if strings.HasSuffix(l, ".ics") || strings.HasSuffix(l, ".vcs") || strings.HasPrefix(l, "text/calendar") || l == "application/ics" {
			return true
		}
	}
	if !IsEmail(in) {
		return false
	}
	sub := stripReplyPrefixes(fold(normalize(in.Subject)))
	for _, p := range calendarSubjects {
		if strings.HasPrefix(sub, p) {
			return true
		}
	}
	body := fold(firstRunes(normalize(in.Text), 4*emailReach))
	for _, p := range calendarBodies {
		if strings.Contains(body, p) {
			return true
		}
	}
	return false
}

// meetingMarks are links and phrases of a Zoom, Google Meet, Teams or Webex meeting (folded). A
// message with one holds meeting IDs, dial-in PINs and passcodes, never a sign-in code.
var meetingMarks = []string{
	"zoom.us/j/", "zoom.us/w/", "zoom.us/my/", "zoom.us/s/", "zoomgov.com/j/", "meet.google.com/",
	"teams.microsoft.com/l/meetup-join", "teams.live.com/meet", "teams.microsoft.com/meet", ".webex.com/meet",
	".webex.com/join", "webex.com/wbxmjs", "meeting id", "meeting-id", "meeting number", "conference id",
	"webinar id", "join zoom meeting", "join the zoom meeting", "join by phone", "join with google meet",
	"microsoft teams meeting", "join the meeting now", "dial-in", "dial in by", "dial in:", "one tap mobile",
	"find your local number", "id schodzky", "id stretnutia", "pripojit sa k schodzke", "pripojit sa ku schodzke",
	"meeting passcode", "meeting password", "access code (participant)",
}

func meeting(fs string) bool {
	for _, m := range meetingMarks {
		if strings.Contains(fs, m) {
			return true
		}
	}
	return false
}

// weakKeyword reports a keyword span that is a weak keyword, with or without an inflection.
func weakKeyword(folded []rune, k span) bool {
	w := string(folded[k.start:k.end])
	for weak := range weakKeywords {
		if w == weak {
			return true
		}
		if strings.HasPrefix(w, weak) {
			for _, suf := range inflections[weak] {
				if w == weak+suf {
					return true
				}
			}
		}
	}
	return false
}

// qualifiers before a keyword belong to its name in the why line: "verification code".
var qualifiers = map[string]bool{
	"verification": true, "security": true, "login": true, "sign-in": true, "signin": true, "one-time": true,
	"authentication": true, "access": true, "otp": true, "2fa": true, "sms": true, "overovaci": true,
	"prihlasovaci": true, "bezpecnostny": true, "jednorazovy": true, "autorizacny": true, "potvrdzovaci": true,
	"overovaciho": true, "prihlasovacieho": true,
}

// keywordText is the keyword as the message writes it, with a qualifier before it.
func keywordText(orig, folded []rune, k span) string {
	start := k.start
	e := start
	for e > 0 && orig[e-1] == ' ' {
		e--
	}
	st := e
	for st > 0 && (isWordRune(folded[st-1]) || folded[st-1] == '-') {
		st--
	}
	if st < e && qualifiers[string(folded[st:e])] {
		start = st
	}
	return string(orig[start:k.end])
}

// trackingNumbers runs Tracking's detectors on the message: the order, parcel, booking and flight
// numbers it finds are never codes, and a message with a finding is an order, delivery or booking
// message.
func trackingNumbers(in Input, text string) (map[string]bool, bool) {
	if !tracking.Candidate(in.Subject, text, in.Sender) {
		return nil, false
	}
	fs := tracking.Detect(tracking.Input{Network: in.Network, From: in.Sender, FromName: in.SenderName,
		Subject: in.Subject, Text: text, Zone: time.UTC})
	if len(fs) == 0 {
		return nil, orderWords(fold(text))
	}
	out := map[string]bool{}
	add := func(v string) {
		var b strings.Builder
		for _, r := range v {
			if unicode.IsLetter(r) || unicode.IsDigit(r) {
				b.WriteRune(unicode.ToUpper(r))
			}
		}
		if s := b.String(); s != "" {
			out[s] = true
			// A grouped number's parts: "123-4567890-1234567" also rules out its pieces.
			for _, part := range strings.FieldsFunc(v, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
				out[strings.ToUpper(part)] = true
			}
		}
	}
	for _, f := range fs {
		add(f.Order)
		add(f.PNR)
		add(f.Confirmation)
		add(f.Number)
		for _, p := range f.Parcels {
			add(p.Number)
		}
	}
	return out, true
}

// orderStems mark an order, delivery or booking message that Tracking found nothing in (an unknown
// shop, an unauthenticated sender). Matched on word starts.
var orderStems = []string{
	"order", "objednav", "objednáv", "bestellung", "commande", "pedido", "zamowien", "shipment", "shipped",
	"parcel", "package", "zasielk", "zasilk", "balik", "delivery", "dorucen", "doruč", "booking",
	"reservation", "rezervac", "invoice", "faktur", "receipt", "tracking",
}

func orderWords(fs string) bool {
	f := []rune(fs)
	for _, w := range orderStems {
		if hasWordPrefix(f, fold(w)) {
			return true
		}
	}
	return false
}

// replyPrefixes are the reply and forward markers a subject may start with (folded).
var replyPrefixes = []string{"re:", "fw:", "fwd:", "aw:", "wg:", "odp:", "re :", "tr:", "sv:", "vs:"}

func stripReplyPrefixes(s string) string {
	s = strings.TrimSpace(s)
	for changed := true; changed; {
		changed = false
		for _, p := range replyPrefixes {
			if strings.HasPrefix(s, p) {
				s = strings.TrimSpace(s[len(p):])
				changed = true
			}
		}
		if strings.HasPrefix(s, "[") {
			if i := strings.Index(s, "]"); i > 0 && i < 40 {
				s = strings.TrimSpace(s[i+1:])
				changed = true
			}
		}
	}
	return s
}

// SubjectPattern is a subject's normalised start, which a "This subject" rule stores and matches
// (data-model.md "One-time codes"): folded, without Re:/Fwd:, cut before the first ":", "@", " - ",
// "|" or digit. "Updated invitation: Weekly sync @ Wed 25 Nov" → "updated invitation".
func SubjectPattern(subject string) string {
	s := stripReplyPrefixes(fold(normalize(subject)))
	cut := len(s)
	for _, sep := range []string{":", "@", " - ", "|", "(", "#"} {
		if i := strings.Index(s, sep); i >= 0 && i < cut {
			cut = i
		}
	}
	if i := strings.IndexFunc(s, unicode.IsDigit); i >= 0 && i < cut {
		cut = i
	}
	s = strings.Join(strings.Fields(s[:cut]), " ")
	return strings.TrimRight(s, " .,;-–")
}

// SenderDomain is an email address's registrable domain ("accounts.example.com" → "example.com"),
// or "" for a sender that is not an email address.
func SenderDomain(sender string) string {
	_, host, ok := strings.Cut(strings.ToLower(strings.TrimSpace(sender)), "@")
	if !ok || !strings.Contains(host, ".") {
		return ""
	}
	return tracking.RegistrableDomain(host)
}

// Mask hides all but a code's last two characters: "482913" → "•••• 13".
func Mask(code string) string {
	rs := []rune(code)
	if len(rs) <= 2 {
		return strings.Repeat("•", len(rs))
	}
	return strings.Repeat("•", len(rs)-2) + " " + string(rs[len(rs)-2:])
}
