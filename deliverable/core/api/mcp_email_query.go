package api

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

// emailOperators are the Gmail-style operators a model or person may type into an email query
// (from:alice, newer_than:7d, subject:"invoice"). They become search filters instead of words
// that would never match.
type emailOperators struct {
	Words, From, To, Subject string
	SinceTS, UntilTS         int64
	Folders                  []string
}

var emailOpRe = regexp.MustCompile(`(?i)\b(from|to|cc|subject|newer_than|older_than|after|before|in|label|is|has|newer|older):("[^"]*"|\S+)`)

func parseEmailOperators(q string, now time.Time) emailOperators {
	var op emailOperators
	rest := emailOpRe.ReplaceAllStringFunc(q, func(m string) string {
		sub := emailOpRe.FindStringSubmatch(m)
		key, val := strings.ToLower(sub[1]), strings.Trim(sub[2], `"`)
		switch key {
		case "from":
			op.From = joinWords(op.From, val)
		case "to", "cc":
			op.To = joinWords(op.To, val)
		case "subject":
			op.Subject = joinWords(op.Subject, val)
		case "newer_than", "newer":
			if d, ok := relativeAge(val); ok {
				op.SinceTS = now.Add(-d).UnixMilli()
			}
		case "older_than", "older":
			if d, ok := relativeAge(val); ok {
				op.UntilTS = now.Add(-d).UnixMilli()
			}
		case "after":
			if t, ok := operatorDate(val, now.Location()); ok {
				op.SinceTS = t.UnixMilli()
			}
		case "before":
			if t, ok := operatorDate(val, now.Location()); ok {
				op.UntilTS = t.UnixMilli()
			}
		case "in", "label":
			if l := strings.ToLower(val); l != "anywhere" && l != "all" && l != "inbox" {
				op.Folders = append(op.Folders, val)
			}
		}
		// is:unread, has:attachment and the rest narrow nothing here; they are dropped rather
		// than searched as text.
		return " "
	})
	op.Words = strings.Join(strings.Fields(rest), " ")
	return op
}

func joinWords(a, b string) string {
	if a == "" {
		return b
	}
	return a + " " + b
}

var ageRe = regexp.MustCompile(`^(\d+)([hdwmy])$`)

func relativeAge(v string) (time.Duration, bool) {
	m := ageRe.FindStringSubmatch(strings.ToLower(v))
	if m == nil {
		return 0, false
	}
	n, _ := strconv.Atoi(m[1])
	unit := map[string]time.Duration{"h": time.Hour, "d": 24 * time.Hour, "w": 7 * 24 * time.Hour,
		"m": 30 * 24 * time.Hour, "y": 365 * 24 * time.Hour}[m[2]]
	return time.Duration(n) * unit, true
}

// operatorDate reads a date at local midnight in loc.
func operatorDate(v string, loc *time.Location) (time.Time, bool) {
	for _, layout := range []string{"2006/01/02", "2006-01-02", "2006/1/2", "2006-1-2"} {
		if t, err := time.ParseInLocation(layout, v, loc); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}
