package dedup

import "testing"

func TestJoinLink(t *testing.T) {
	for _, c := range []struct {
		texts     []string
		url, kind string
	}{
		{[]string{"Room 4", "Join Zoom Meeting\nhttps://us02web.zoom.us/j/81234567890?pwd=abc.\nMeeting ID: 812"}, "https://us02web.zoom.us/j/81234567890?pwd=abc", JoinZoom},
		{[]string{"meet.google.com/abc-defg-hij", "https://zoom.us/j/123456789"}, "https://meet.google.com/abc-defg-hij", JoinMeet},
		{[]string{"", "Click <https://teams.microsoft.com/l/meetup-join/19%3ameeting_x%40thread.v2/0?context=%7b%7d> to join"}, "https://teams.microsoft.com/l/meetup-join/19%3ameeting_x%40thread.v2/0?context=%7b%7d", JoinTeams},
		{[]string{"https://teams.live.com/meet/9876543210"}, "https://teams.live.com/meet/9876543210", JoinTeams},
		{[]string{"zoommtg://zoom.us/join?confno=123456789&pwd=x"}, "zoommtg://zoom.us/join?confno=123456789&pwd=x", JoinZoom},
		// The earliest link in a text wins.
		{[]string{"Backup: https://meet.google.com/xyz-abcd-efg or https://zoom.us/j/123456789"}, "https://meet.google.com/xyz-abcd-efg", JoinMeet},
		{[]string{"Coffee at Nadja's", "https://example.com/zoom.us"}, "", ""},
	} {
		url, kind := JoinLink(c.texts...)
		if url != c.url || kind != c.kind {
			t.Errorf("JoinLink(%q) = %q %q, want %q %q", c.texts, url, kind, c.url, c.kind)
		}
	}
}
