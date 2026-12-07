// Package autoreply recognises automatic email replies and out-of-office notices on the device
// (email.md "Auto-replies and out of office"). It reads only the message already received and
// never answers it.
package autoreply

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Header is the part of a parsed mail header the detector reads.
type Header interface {
	Get(key string) string
	Has(key string) bool
}

// DefaultAway is how long an out-of-office status lasts when the reply names no date.
const DefaultAway = 7 * 24 * time.Hour

// maxAway bounds a parsed return date; a later one is not a plausible absence.
const maxAway = 366 * 24 * time.Hour

// replySubjectRe matches the subject prefixes auto-responders use. Alone they only count on a
// message that answers another one.
var replySubjectRe = regexp.MustCompile(`(?i)^\s*(?:automatic reply|auto[- ]?reply|out of (?:the )?office|abwesend|réponse automatique|automatická odpoveď|automatická odpověď)(?:[^\p{L}\p{N}]|$)`)

// oooSubjectRe matches subject prefixes that mean out of office by themselves. Outlook's
// "Automatic reply:" is its out-of-office assistant.
var oooSubjectRe = regexp.MustCompile(`(?i)^\s*(?:automatic reply|out of (?:the )?office|abwesend|réponse automatique|automatická odpoveď|automatická odpověď)(?:[^\p{L}\p{N}]|$)`)

var oooTextRe = regexp.MustCompile(`(?i)(?:\bout of (?:the )?office\b|\bOOO\b|\bon (?:vacation|holidays?|leave|annual leave|parental leave|maternity leave|paternity leave|sick leave)\b|\baway from (?:the |my )?(?:office|desk|e-?mail)\b|\babwesenheit|\babwesend\b|\babsent\b|\bmimo kancel[áa]ri[ei]\b|\bdovolen[kc])`)

// IsAutoReply reports whether a received message is an automatic reply. replying is true when
// the message has In-Reply-To or References. X-Auto-Response-Suppress is deliberately ignored:
// it asks others not to answer automatically and says nothing about this message.
func IsAutoReply(h Header, subject string, replying bool) bool {
	prefixed := replySubjectRe.MatchString(subject)
	if h != nil {
		if v := headerValue(h, "Auto-Submitted"); v != "" && v != "no" {
			if strings.HasPrefix(v, "auto-replied") || replying || prefixed {
				return true
			}
		}
		for _, key := range []string{"X-Autoreply", "X-Autorespond"} {
			if h.Has(key) {
				if v := headerValue(h, key); v != "no" && v != "false" {
					return true
				}
			}
		}
		if headerValue(h, "Precedence") == "auto_reply" {
			return true
		}
	}
	return prefixed && replying
}

func headerValue(h Header, key string) string {
	v := strings.ToLower(strings.TrimSpace(h.Get(key)))
	// Drop RFC 3834 parameters and comments: "auto-replied; owner-email=..." or "(comment)".
	if i := strings.IndexAny(v, ";("); i >= 0 {
		v = strings.TrimSpace(v[:i])
	}
	return v
}

// IsOutOfOffice reports whether an auto-reply says the sender is away.
func IsOutOfOffice(subject, text string) bool {
	return oooSubjectRe.MatchString(subject) || oooTextRe.MatchString(subject) || oooTextRe.MatchString(opening(text))
}

func opening(text string) string {
	const limit = 2000
	if len(text) > limit {
		return text[:limit]
	}
	return text
}

// Return is a date an out-of-office reply names, as the start of that day.
type Return struct {
	Day time.Time
	// Back is true for "back on" or "returning" phrasings and false for "until" phrasings.
	Back bool
}

const (
	monthRe   = `(january|february|march|april|may|june|july|august|september|october|november|december|jan|feb|mar|apr|jun|jul|aug|sept|sep|oct|nov|dec)`
	weekdayRe = `(monday|tuesday|wednesday|thursday|friday|saturday|sunday|tues|thurs|thur|mon|tue|wed|thu|fri|sat|sun)`
)

var (
	triggerRe = regexp.MustCompile(`(?i)\b(?:(until|till|til|through|thru)|(be back|back in (?:the )?office|back|return(?:ing)? to (?:the )?office|returning|return))\b`)
	fillerRe  = regexp.MustCompile(`(?i)^[\s,:]*(?:(?:on|by|at|in|to|the|work|office)\b[\s,]*)*`)
	// Date shapes read after a trigger, each anchored at the start.
	monthDayRe  = regexp.MustCompile(`(?i)^(?:` + weekdayRe + `\.?,?\s+)?(?:the\s+)?` + monthRe + `\.?\s+(\d{1,2})(?:st|nd|rd|th)?\b(?:,?\s+(\d{4})\b)?`)
	dayMonthRe  = regexp.MustCompile(`(?i)^(?:` + weekdayRe + `\.?,?\s+)?(?:the\s+)?(\d{1,2})(?:st|nd|rd|th)?\s+(?:of\s+)?` + monthRe + `\b\.?(?:,?\s+(\d{4})\b)?`)
	numericRe   = regexp.MustCompile(`(?i)^(?:` + weekdayRe + `\.?,?\s+)?(\d{1,2})/(\d{1,2})(?:/(\d{4}|\d{2}))?\b`)
	isoRe       = regexp.MustCompile(`^(\d{4})-(\d{2})-(\d{2})\b`)
	weekdayOnly = regexp.MustCompile(`(?i)^(?:next\s+)?` + weekdayRe + `\b`)
)

// ReturnDate finds the first date an out-of-office text names after "until", "back" or
// "returning", relative to the message's time ref. A date without a year is its next occurrence on
// or after ref's day. A day before ref's day, or more than a year ahead, is reported as past=true
// so the caller can ignore a stale notice.
func ReturnDate(text string, ref time.Time) (r Return, past, ok bool) {
	for _, loc := range triggerRe.FindAllStringSubmatchIndex(text, -1) {
		back := loc[4] >= 0
		rest := text[loc[1]:]
		rest = rest[len(fillerRe.FindString(rest)):]
		day, explicit, found := parseDay(rest, ref, back)
		if !found {
			continue
		}
		start := startOfDay(ref)
		if day.Before(start) || day.Sub(start) > maxAway {
			if explicit {
				return Return{Day: day, Back: back}, true, true
			}
			continue
		}
		return Return{Day: day, Back: back}, false, true
	}
	return Return{}, false, false
}

func startOfDay(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, t.Location())
}

// parseDay reads a date at the start of s. explicit is true when the text names the year.
func parseDay(s string, ref time.Time, back bool) (day time.Time, explicit, ok bool) {
	if m := isoRe.FindStringSubmatch(s); m != nil {
		y, _ := strconv.Atoi(m[1])
		mo, _ := strconv.Atoi(m[2])
		d, _ := strconv.Atoi(m[3])
		return makeDay(y, mo, d, true, ref)
	}
	if m := monthDayRe.FindStringSubmatch(s); m != nil {
		d, _ := strconv.Atoi(m[3])
		return withYear(m[4], monthNumber(m[2]), d, ref)
	}
	if m := dayMonthRe.FindStringSubmatch(s); m != nil {
		d, _ := strconv.Atoi(m[2])
		return withYear(m[4], monthNumber(m[3]), d, ref)
	}
	if m := numericRe.FindStringSubmatch(s); m != nil {
		a, _ := strconv.Atoi(m[2])
		b, _ := strconv.Atoi(m[3])
		mo, d := a, b
		if a > 12 {
			mo, d = b, a
		}
		year := m[4]
		if len(year) == 2 {
			year = "20" + year
		}
		return withYear(year, mo, d, ref)
	}
	if m := weekdayOnly.FindStringSubmatch(s); m != nil {
		want := weekdayNumber(m[1])
		start := startOfDay(ref)
		ahead := (int(want) - int(start.Weekday()) + 7) % 7
		if ahead == 0 && back {
			ahead = 7
		}
		return start.AddDate(0, 0, ahead), false, true
	}
	return time.Time{}, false, false
}

func withYear(year string, month, day int, ref time.Time) (time.Time, bool, bool) {
	if year != "" {
		y, _ := strconv.Atoi(year)
		return makeDay(y, month, day, true, ref)
	}
	t, _, ok := makeDay(ref.Year(), month, day, false, ref)
	if ok && t.Before(startOfDay(ref)) {
		t, _, ok = makeDay(ref.Year()+1, month, day, false, ref)
	}
	return t, false, ok
}

func makeDay(y, month, day int, explicit bool, ref time.Time) (time.Time, bool, bool) {
	if month < 1 || month > 12 || day < 1 || day > 31 {
		return time.Time{}, false, false
	}
	t := time.Date(y, time.Month(month), day, 0, 0, 0, 0, ref.Location())
	if t.Day() != day {
		return time.Time{}, false, false // February 30 and the like
	}
	return t, explicit, true
}

func monthNumber(s string) int {
	s = strings.ToLower(s)
	for i, name := range []string{"jan", "feb", "mar", "apr", "may", "jun", "jul", "aug", "sep", "oct", "nov", "dec"} {
		if strings.HasPrefix(s, name) {
			return i + 1
		}
	}
	return 0
}

func weekdayNumber(s string) time.Weekday {
	s = strings.ToLower(s)
	for i, name := range []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"} {
		if strings.HasPrefix(s, name) {
			return time.Weekday(i)
		}
	}
	return time.Sunday
}

// Status is the About text an out-of-office reply sets and when it lapses.
type Status struct {
	Text    string
	Expires time.Time
}

// OutOfOffice returns the status for an out-of-office reply sent at sent. ok is false when the
// reply is not out of office or names a return date already past when it was sent.
func OutOfOffice(subject, text string, sent time.Time) (Status, bool) {
	if !IsOutOfOffice(subject, text) {
		return Status{}, false
	}
	r, past, found := ReturnDate(opening(text)+"\n"+subject, sent)
	if past {
		return Status{}, false
	}
	if !found {
		return Status{Text: "Out of office", Expires: sent.Add(DefaultAway)}, true
	}
	label := r.Day.Format("Jan 2")
	if r.Day.Year() != sent.Year() {
		label += r.Day.Format(", 2006")
	}
	text = "Out of office until " + label
	if r.Back {
		text = "Out of office, back " + label
	}
	return Status{Text: text, Expires: r.Day.AddDate(0, 0, 1)}, true
}

// String renders a status for logs and tests.
func (s Status) String() string {
	return fmt.Sprintf("%s (until %s)", s.Text, s.Expires.Format(time.RFC3339))
}
