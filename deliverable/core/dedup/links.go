package dedup

import (
	"regexp"
	"strings"
)

// Meeting services a join link can open (calendar-meetings.md "Meeting links and Join").
const (
	JoinZoom  = "zoom"
	JoinMeet  = "meet"
	JoinTeams = "teams"
)

var joinPatterns = []struct {
	kind string
	re   *regexp.Regexp
}{
	{JoinZoom, regexp.MustCompile(`(?i)(?:https?://)?[a-z0-9.-]*zoom\.us/(?:j|w|s|my)/[^\s"'<>)\]]+`)},
	{JoinZoom, regexp.MustCompile(`(?i)zoommtg://[^\s"'<>)\]]+`)},
	{JoinMeet, regexp.MustCompile(`(?i)(?:https?://)?meet\.google\.com/[a-z]{3}-[a-z]{4}-[a-z]{3}\b[^\s"'<>)\]]*`)},
	{JoinTeams, regexp.MustCompile(`(?i)https?://teams\.microsoft\.com/l/meetup-join/[^\s"'<>)\]]+`)},
	{JoinTeams, regexp.MustCompile(`(?i)https?://teams\.live\.com/meet/[^\s"'<>)\]]+`)},
}

// JoinLink finds the first meeting link in each text in turn (an event's location, then its
// description) and returns it with its service; it returns empty strings when there is none.
func JoinLink(texts ...string) (url, kind string) {
	for _, text := range texts {
		best, bestKind := -1, ""
		for _, p := range joinPatterns {
			if loc := p.re.FindStringIndex(text); loc != nil && (best < 0 || loc[0] < best) {
				best, bestKind = loc[0], p.kind
				url = text[loc[0]:loc[1]]
			}
		}
		if best >= 0 {
			url = strings.TrimRight(url, ".,;:")
			if !strings.Contains(url, "://") {
				url = "https://" + url
			}
			return url, bestKind
		}
	}
	return "", ""
}

// MeetCodes finds Google Meet codes in text.
func MeetCodes(text string) []string { return meetCodes(text) }
