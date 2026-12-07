//go:build !no_discord

package networks

import (
	"context"
	"errors"

	"github.com/bwmarrin/discordgo"
	"go.mau.fi/mautrix-discord/pkg/discordid"
	"maunium.net/go/mautrix/bridgev2"
)

// Discord friend requests (requests.md): listed from the relationships the gateway sent when the
// session connected, which the session's state keeps current; accepted or ignored with the
// client's own relationship calls, only on the user's tap.

// requestFriend is store.RequestFriend; networks does not import store.
const requestFriend = "friend"

// discordRelations is the part of the session the friend requests need, so tests can fake it.
type discordRelations interface {
	incoming() []discordFriendRequest
	accept(userID string) error
	ignore(userID string) error
}

type discordFriendRequest struct {
	UserID, Name, Handle, Avatar string
}

type discordSession struct{ s *discordgo.Session }

func (d discordSession) incoming() []discordFriendRequest {
	st := d.s.State
	st.RLock()
	defer st.RUnlock()
	users := make(map[string]*discordgo.User, len(st.Users))
	for _, u := range st.Users {
		if u != nil {
			users[u.ID] = u
		}
	}
	var out []discordFriendRequest
	for _, r := range st.Relationships {
		// Discord files likely spam in its own hidden list; most leaves those there.
		if r == nil || r.Type != discordgo.RelationshipIncomingFriendRequest || r.IsSpamRequest {
			continue
		}
		fr := discordFriendRequest{UserID: r.ID}
		if u := users[r.ID]; u != nil {
			fr.Name, fr.Handle, fr.Avatar = u.DisplayName(), u.Username, u.AvatarURL("128")
		}
		out = append(out, fr)
	}
	return out
}

func (d discordSession) accept(userID string) error {
	return d.s.RelationshipFriendRequestAccept(userID)
}
func (d discordSession) ignore(userID string) error { return d.s.RelationshipDelete(userID) }

// discordRelationsOf is replaced in tests.
var discordRelationsOf = func(login *bridgev2.UserLogin) (discordRelations, error) {
	dc, err := discordClient(login)
	if err != nil {
		return nil, err
	}
	return discordSession{dc.Session}, nil
}

// DiscordRequests lists the account's incoming friend requests. A user the session has no profile
// for gets their bridged ghost's name, if any.
func DiscordRequests(ctx context.Context, login *bridgev2.UserLogin) ([]PolledRequest, error) {
	rel, err := discordRelationsOf(login)
	if err != nil {
		return nil, err
	}
	var out []PolledRequest
	for _, fr := range rel.incoming() {
		if fr.UserID == "" {
			continue
		}
		if fr.Name == "" && login != nil && login.Bridge != nil {
			if g, err := login.Bridge.GetExistingGhostByID(ctx, discordid.MakeUserID(fr.UserID)); err == nil && g != nil {
				fr.Name = g.Name
			}
		}
		if fr.Name == "" {
			fr.Name = fr.Handle
		}
		out = append(out, PolledRequest{Kind: requestFriend, NativeID: fr.UserID, Name: fr.Name, Handle: fr.Handle,
			Avatar: fr.Avatar, Context: "Friend request", URL: "https://discord.com/users/" + fr.UserID})
	}
	return out, nil
}

// DiscordAnswerRequest accepts or ignores one friend request.
func DiscordAnswerRequest(ctx context.Context, login *bridgev2.UserLogin, kind, nativeID string, accept bool) error {
	if kind != requestFriend || nativeID == "" {
		return errors.New("not a Discord friend request")
	}
	rel, err := discordRelationsOf(login)
	if err != nil {
		return err
	}
	if accept {
		return rel.accept(nativeID)
	}
	return rel.ignore(nativeID)
}
