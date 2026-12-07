//go:build !no_slack

package api

import (
	"testing"

	slackgo "github.com/slack-go/slack"
	"maunium.net/go/mautrix/bridgev2/networkid"
)

// Slack channels with at most 50 members are read, larger ones keep their count, direct messages
// are skipped, and a read leaves out the user and Slackbot.
func TestSlackRoster(t *testing.T) {
	ch := func(id, name string, n int, im, mpim bool) slackgo.Channel {
		var c slackgo.Channel
		c.ID, c.Name, c.NumMembers, c.IsIM, c.IsMpIM = id, name, n, im, mpim
		return c
	}
	page := slackChannelGroups([]slackgo.Channel{
		ch("C1", "climbing", 8, false, false), ch("C2", "general", 900, false, false),
		ch("D1", "", 2, true, false), ch("G1", "mpdm-alice--bob", 3, false, true), ch("C3", "unknown", 0, false, false),
	})
	if len(page.Read) != 3 || page.Read[0].ID != "C1" || page.Read[1].Kind != "group" || page.Read[2].ID != "C3" {
		t.Fatalf("read %+v", page.Read)
	}
	if len(page.Groups) != 1 || page.Groups[0].NativeID != "C2" || page.Groups[0].Size != 900 || page.Groups[0].Kind != "channel" {
		t.Fatalf("recorded %+v", page.Groups)
	}
	var got []networkid.UserID
	ensure := func(u networkid.UserID, _ string) (int64, error) {
		got = append(got, u)
		return int64(len(got)), nil
	}
	g, err := slackRosterGroup(page.Read[0], []string{"U1", "U2", "USLACKBOT", "U3"}, false, "T1", "U1", ensure)
	if err != nil {
		t.Fatal(err)
	}
	if !g.Complete || len(g.Members) != 2 || got[0] != "t1-u2" || g.Size != 8 {
		t.Fatalf("group %+v members %v", g, got)
	}
	big, _ := slackRosterGroup(page.Read[2], []string{"U2"}, true, "T1", "U1", ensure)
	if big.Complete || len(big.Members) != 0 || big.Size != 51 {
		t.Fatalf("paged %+v", big)
	}
}
