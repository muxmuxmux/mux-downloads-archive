//go:build !no_discord

package networks

import (
	"context"
	"errors"
	"testing"

	"github.com/bwmarrin/discordgo"
	discord "go.mau.fi/mautrix-discord/pkg/connector"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
)

type fakeRelations struct {
	discordSession
	answered []string
}

func (f *fakeRelations) accept(userID string) error {
	f.answered = append(f.answered, "accept "+userID)
	return nil
}

func (f *fakeRelations) ignore(userID string) error {
	f.answered = append(f.answered, "ignore "+userID)
	return nil
}

// TestDiscordFriendRequests checks requests.md: incoming friend requests are read from the
// session's state (spam and other relationships left out), and answered only through the calls
// asked for.
func TestDiscordFriendRequests(t *testing.T) {
	ctx := context.Background()
	if _, err := DiscordRequests(ctx, nil); !errors.Is(err, ErrDiscordNotConnected) {
		t.Errorf("no login: %v", err)
	}
	session, err := discordgo.New("fake")
	if err != nil {
		t.Fatal(err)
	}
	session.State.Relationships = []*discordgo.Relationship{
		{ID: "11", Type: discordgo.RelationshipIncomingFriendRequest},
		{ID: "12", Type: discordgo.RelationshipIncomingFriendRequest, IsSpamRequest: true},
		{ID: "13", Type: discordgo.RelationshipFriend},
		{ID: "14", Type: discordgo.RelationshipOutgoingFriendRequest},
		nil,
	}
	session.State.Users = []*discordgo.User{{ID: "11", Username: "ada", GlobalName: "Ada"}}
	login := &bridgev2.UserLogin{UserLogin: &database.UserLogin{}}
	login.Client = &discord.DiscordClient{UserLogin: login, Session: session}
	got, err := DiscordRequests(ctx, login)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].NativeID != "11" || got[0].Name != "Ada" || got[0].Handle != "ada" || got[0].Kind != requestFriend {
		t.Fatalf("friend requests = %+v", got)
	}

	fake := &fakeRelations{discordSession: discordSession{session}}
	old := discordRelationsOf
	discordRelationsOf = func(*bridgev2.UserLogin) (discordRelations, error) { return fake, nil }
	t.Cleanup(func() { discordRelationsOf = old })
	if err = DiscordAnswerRequest(ctx, login, requestFriend, "11", true); err != nil {
		t.Fatal(err)
	}
	if err = DiscordAnswerRequest(ctx, login, requestFriend, "11", false); err != nil {
		t.Fatal(err)
	}
	if err = DiscordAnswerRequest(ctx, login, "chat", "11", true); err == nil {
		t.Fatal("a kind other than a friend request was answered")
	}
	if len(fake.answered) != 2 || fake.answered[0] != "accept 11" || fake.answered[1] != "ignore 11" {
		t.Fatalf("answered = %v", fake.answered)
	}
}
