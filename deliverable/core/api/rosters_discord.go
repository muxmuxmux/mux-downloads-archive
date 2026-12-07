//go:build !no_discord

package api

import (
	"context"
	"time"

	"github.com/bwmarrin/discordgo"
	discord "go.mau.fi/mautrix-discord/pkg/connector"
	"go.mau.fi/mautrix-discord/pkg/discordid"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"

	"most/core/directory"
	"most/core/localmx"
	"most/core/store"
)

// Discord's roster (directory.md "Rosters"): no request. Friends and group-DM recipients come from
// the session state the login already received; guild members are never fetched.

const rosterDiscordState = "discord.state"

func init() {
	rosterFactories["discord"] = func(c *Core, accountID string, mx *localmx.Connector, br *bridgev2.Bridge, login *bridgev2.UserLogin) rosterSource {
		d, ok := login.Client.(*discord.DiscordClient)
		if !ok {
			return nil
		}
		return &discordRoster{c: c, accountID: accountID, mx: mx, br: br, login: login, d: d}
	}
}

type discordRoster struct {
	c         *Core
	accountID string
	mx        *localmx.Connector
	br        *bridgev2.Bridge
	login     *bridgev2.UserLogin
	d         *discord.DiscordClient
}

func (r *discordRoster) jobs() []directory.RosterJob {
	return []directory.RosterJob{{Name: rosterDiscordState, Every: 24 * time.Hour, Pause: time.Minute, DayBudget: 2}}
}

// discordState is what the session state holds for the roster.
type discordState struct {
	friends []rosterUser
	groups  []discordGroupDM
}

type discordGroupDM struct {
	id, title string
	users     []rosterUser
}

func (r *discordRoster) step(ctx context.Context, job, _ string) (directory.RosterStep, error) {
	if job != rosterDiscordState {
		return directory.RosterStep{Done: true}, nil
	}
	s := r.d.Session
	if s == nil || s.State == nil {
		return directory.RosterStep{}, directory.ErrAuth
	}
	s.State.RLock()
	self := ""
	if s.State.User != nil {
		self = s.State.User.ID
	}
	st := discordRosterState(s.State.Relationships, s.State.Users, s.State.PrivateChannels, self)
	s.State.RUnlock()
	if self == "" {
		return directory.RosterStep{Done: true}, nil // no READY yet
	}
	ensure := func(relation string) func(networkid.UserID, string) (int64, error) {
		return func(u networkid.UserID, name string) (int64, error) {
			return r.mx.EnsureRosterIdentity(ctx, r.accountID, u, name, relation)
		}
	}
	isSelf := func(networkid.UserID) bool { return false }
	if _, err := rosterMembers(st.friends, isSelf, ensure("friend")); err != nil {
		return directory.RosterStep{}, err
	}
	read := store.RosterRead{AccountID: r.accountID, Full: true, Now: time.Now().UnixMilli()}
	for _, g := range st.groups {
		members, err := rosterMembers(g.users, isSelf, ensure("member"))
		if err != nil {
			return directory.RosterStep{}, err
		}
		key := discordid.MakeChannelPortalKey(g.id, r.login.ID, r.br.Config.SplitPortals)
		read.Groups = append(read.Groups, store.RosterGroup{NativeID: g.id, Kind: "group", Title: g.title,
			Size: len(g.users) + 1, Complete: true, Members: members, ConversationID: r.c.portalConversation(ctx, r.br, key)})
	}
	if err := r.c.Store.ApplyRoster(ctx, read); err != nil {
		return directory.RosterStep{}, err
	}
	return directory.RosterStep{Done: true, Changed: len(st.friends) > 0 || len(read.Groups) > 0}, nil
}

// discordRosterState picks, from the session state, the user's friends and each group DM's
// recipients, without the user, named by display name else username.
func discordRosterState(rels []*discordgo.Relationship, users []*discordgo.User, channels []*discordgo.Channel, self string) discordState {
	names := map[string]string{}
	name := func(u *discordgo.User) string {
		if u.GlobalName != "" {
			return u.GlobalName
		}
		return u.Username
	}
	for _, u := range users {
		if u != nil && u.ID != "" {
			names[u.ID] = name(u)
		}
	}
	var st discordState
	for _, ch := range channels {
		if ch == nil || ch.Type != discordgo.ChannelTypeGroupDM || ch.ID == "" {
			continue
		}
		g := discordGroupDM{id: ch.ID, title: ch.Name}
		for _, u := range ch.Recipients {
			if u == nil || u.ID == "" || u.ID == self || u.Bot {
				continue
			}
			if names[u.ID] == "" {
				names[u.ID] = name(u)
			}
			g.users = append(g.users, rosterUser{ID: discordid.MakeUserID(u.ID), Name: name(u)})
		}
		st.groups = append(st.groups, g)
	}
	for _, rel := range rels {
		if rel == nil || rel.Type != discordgo.RelationshipFriend || rel.ID == "" || rel.ID == self {
			continue
		}
		st.friends = append(st.friends, rosterUser{ID: discordid.MakeUserID(rel.ID), Name: names[rel.ID]})
	}
	return st
}
