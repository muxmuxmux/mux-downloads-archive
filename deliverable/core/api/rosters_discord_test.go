//go:build !no_discord

package api

import (
	"testing"

	"github.com/bwmarrin/discordgo"
)

// Discord's roster comes from session state only: friends (not blocked or pending users) and the
// recipients of group DMs, without the user or bots; one-to-one DMs are not groups.
func TestDiscordRosterState(t *testing.T) {
	rels := []*discordgo.Relationship{
		{ID: "201", Type: discordgo.RelationshipFriend},
		{ID: "202", Type: discordgo.RelationshipBlocked},
		{ID: "203", Type: discordgo.RelationshipFriend, Nickname: "B"},
	}
	users := []*discordgo.User{{ID: "201", Username: "alice", GlobalName: "Alice Example"}}
	channels := []*discordgo.Channel{
		{ID: "301", Type: discordgo.ChannelTypeDM, Recipients: []*discordgo.User{{ID: "201"}}},
		{ID: "302", Type: discordgo.ChannelTypeGroupDM, Name: "Trip", Recipients: []*discordgo.User{
			{ID: "100", Username: "me"}, {ID: "203", Username: "bob"}, {ID: "204", Username: "helper", Bot: true},
		}},
	}
	st := discordRosterState(rels, users, channels, "100")
	if len(st.friends) != 2 || st.friends[0].Name != "Alice Example" || st.friends[1].Name != "bob" {
		t.Fatalf("friends %+v", st.friends)
	}
	if len(st.groups) != 1 || st.groups[0].id != "302" || st.groups[0].title != "Trip" ||
		len(st.groups[0].users) != 1 || st.groups[0].users[0].ID != "203" {
		t.Fatalf("groups %+v", st.groups)
	}
}
