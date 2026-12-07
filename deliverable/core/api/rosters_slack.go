//go:build !no_slack

package api

import (
	"context"
	"errors"
	"time"

	slackgo "github.com/slack-go/slack"
	slack "go.mau.fi/mautrix-slack/pkg/connector"
	"go.mau.fi/mautrix-slack/pkg/slackid"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"

	"most/core/directory"
	"most/core/localmx"
	"most/core/store"
)

// Slack's roster (directory.md "Rosters"): the account's joined channels, private channels and
// group DMs, then the members of each one with at most 50.

const (
	rosterSlackChannels = "slack.channels"
	slackChannelPage    = 200
)

func init() {
	rosterFactories["slack"] = func(c *Core, accountID string, mx *localmx.Connector, br *bridgev2.Bridge, login *bridgev2.UserLogin) rosterSource {
		sc, ok := login.Client.(*slack.SlackClient)
		if !ok || sc.Client == nil {
			return nil
		}
		r := &slackRoster{c: c, accountID: accountID, mx: mx, br: br, login: login, sc: sc}
		r.q = &queuedRoster{c: c, accountID: accountID, job: rosterSlackChannels, full: true, batch: 1, list: r.list, read: r.read}
		return r
	}
}

type slackRoster struct {
	c         *Core
	accountID string
	mx        *localmx.Connector
	br        *bridgev2.Bridge
	login     *bridgev2.UserLogin
	sc        *slack.SlackClient
	q         *queuedRoster
}

func (r *slackRoster) jobs() []directory.RosterJob {
	return []directory.RosterJob{{Name: rosterSlackChannels, Every: directory.Weekly, Pause: 10 * time.Second, DayBudget: 100}}
}

func (r *slackRoster) step(ctx context.Context, job, cursor string) (directory.RosterStep, error) {
	if job != rosterSlackChannels {
		return directory.RosterStep{Done: true}, nil
	}
	return r.q.step(ctx, cursor)
}

func slackRosterErr(err error) error {
	var rl *slackgo.RateLimitedError
	if errors.As(err, &rl) {
		return &directory.RateLimitError{Wait: rl.RetryAfter, Err: err}
	}
	return err
}

func (r *slackRoster) list(ctx context.Context, cursor string) (rosterListPage, error) {
	if r.sc.Client == nil {
		return rosterListPage{}, directory.ErrAuth
	}
	channels, next, err := r.sc.Client.GetConversationsForUserContext(ctx, &slackgo.GetConversationsForUserParameters{
		Types: []string{"public_channel", "private_channel", "mpim"}, Limit: slackChannelPage, Cursor: cursor, ExcludeArchived: true,
	})
	if err != nil {
		return rosterListPage{}, slackRosterErr(err)
	}
	page := slackChannelGroups(channels)
	for i := range page.Groups {
		page.Groups[i].ConversationID = r.conversationOf(ctx, page.Groups[i].NativeID, page.Groups[i].Kind)
	}
	page.Next = next
	page.Done = next == "" || next == cursor
	return page, nil
}

// slackChannelGroups sorts one page of the account's conversations: channels with at most 50
// members, or an unknown count, to read; larger ones to record with their count. Direct messages
// and archived channels are skipped.
func slackChannelGroups(channels []slackgo.Channel) rosterListPage {
	var page rosterListPage
	for _, ch := range channels {
		if ch.ID == "" || ch.IsIM || ch.IsArchived {
			continue
		}
		kind := "channel"
		if ch.IsMpIM {
			kind = "group"
		}
		if ch.NumMembers > rosterSmall {
			page.Groups = append(page.Groups, store.RosterGroup{NativeID: ch.ID, Kind: kind, Title: ch.Name, Size: ch.NumMembers})
			continue
		}
		page.Read = append(page.Read, rosterPending{ID: ch.ID, Kind: kind, Title: ch.Name, Size: ch.NumMembers})
	}
	return page
}

func (r *slackRoster) read(ctx context.Context, groups []rosterPending) ([]store.RosterGroup, error) {
	if r.sc.Client == nil {
		return nil, directory.ErrAuth
	}
	var out []store.RosterGroup
	for _, p := range groups {
		ids, next, err := r.sc.Client.GetUsersInConversationContext(ctx, &slackgo.GetUsersInConversationParameters{
			ChannelID: p.ID, Limit: rosterSmall + 1,
		})
		if err != nil {
			return nil, slackRosterErr(err)
		}
		g, err := slackRosterGroup(p, ids, next != "", r.sc.TeamID, r.sc.UserID, func(u networkid.UserID, name string) (int64, error) {
			return r.mx.EnsureRosterIdentity(ctx, r.accountID, u, name, "member")
		})
		if err != nil {
			return nil, err
		}
		g.ConversationID = r.conversationOf(ctx, p.ID, p.Kind)
		out = append(out, g)
	}
	return out, nil
}

// slackRosterGroup is one channel's read: its members by workspace user ID, without the user and
// Slackbot. A channel with more than 50 members, or more pages, keeps only its count.
func slackRosterGroup(p rosterPending, ids []string, more bool, team, self string,
	ensure func(networkid.UserID, string) (int64, error)) (store.RosterGroup, error) {
	g := store.RosterGroup{NativeID: p.ID, Kind: p.Kind, Title: p.Title, Size: max(p.Size, len(ids))}
	if more || len(ids) > rosterSmall {
		g.Size = max(g.Size, rosterSmall+1)
		return g, nil
	}
	users := make([]rosterUser, 0, len(ids))
	for _, id := range ids {
		if id == "USLACKBOT" {
			continue
		}
		users = append(users, rosterUser{ID: slackid.MakeUserID(team, id)})
	}
	selfID := slackid.MakeUserID(team, self)
	ms, err := rosterMembers(users, func(u networkid.UserID) bool { return u == selfID }, ensure)
	if err != nil {
		return g, err
	}
	g.Members, g.Complete = ms, true
	return g, nil
}

// conversationOf is a channel's chat in mux, 0 when it has none.
func (r *slackRoster) conversationOf(ctx context.Context, channelID, kind string) int64 {
	key := slackid.MakePortalKey(r.sc.TeamID, channelID, r.login.ID, r.br.Config.SplitPortals || kind == "group")
	return r.c.portalConversation(ctx, r.br, key)
}
