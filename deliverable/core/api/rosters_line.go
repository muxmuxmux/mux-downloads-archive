//go:build !no_line

package api

import (
	"context"
	"sort"
	"strings"
	"time"

	lineconnector "github.com/beeper/line/pkg/connector"
	"github.com/beeper/line/pkg/line"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"

	"most/core/directory"
	"most/core/localmx"
	"most/core/store"
)

// LINE's roster (directory.md "Rosters"): the account's groups, then the groups with their
// members, 20 per request. Never a search.

const (
	rosterLineGroups = "line.groups"
	lineChatBatch    = 20
)

func init() {
	rosterFactories["line"] = func(c *Core, accountID string, mx *localmx.Connector, br *bridgev2.Bridge, login *bridgev2.UserLogin) rosterSource {
		lc, ok := login.Client.(*lineconnector.LineClient)
		if !ok {
			return nil
		}
		r := &lineRoster{c: c, accountID: accountID, mx: mx, br: br, login: login, lc: lc}
		r.q = &queuedRoster{c: c, accountID: accountID, job: rosterLineGroups, full: true, batch: lineChatBatch, list: r.list, read: r.read}
		return r
	}
}

type lineRoster struct {
	c         *Core
	accountID string
	mx        *localmx.Connector
	br        *bridgev2.Bridge
	login     *bridgev2.UserLogin
	lc        *lineconnector.LineClient
	q         *queuedRoster
}

func (r *lineRoster) jobs() []directory.RosterJob {
	return []directory.RosterJob{{Name: rosterLineGroups, Every: directory.Weekly, Pause: 10 * time.Second, DayBudget: 50}}
}

func (r *lineRoster) step(ctx context.Context, job, cursor string) (directory.RosterStep, error) {
	if job != rosterLineGroups {
		return directory.RosterStep{Done: true}, nil
	}
	return r.q.step(ctx, cursor)
}

// client is a LINE API client on the login's current access token, made the way the connector
// makes its own (line.NewClient).
func (r *lineRoster) client() (*line.Client, error) {
	if !r.lc.IsLoggedIn() || r.lc.AccessToken == "" {
		return nil, directory.ErrAuth
	}
	return line.NewClient(r.lc.AccessToken), nil
}

func (r *lineRoster) list(ctx context.Context, _ string) (rosterListPage, error) {
	cli, err := r.client()
	if err != nil {
		return rosterListPage{}, err
	}
	mids, err := cli.GetAllChatMids(true, false)
	if err != nil {
		return rosterListPage{}, lineRosterError(err)
	}
	page := rosterListPage{Done: true}
	for _, mid := range mids.MemberChatMids {
		// Legacy rooms ("r…") are not returned by getChats; their chats carry their members.
		if strings.HasPrefix(strings.ToLower(mid), "c") {
			page.Read = append(page.Read, rosterPending{ID: mid, Kind: "group"})
		}
	}
	return page, nil
}

func (r *lineRoster) read(ctx context.Context, groups []rosterPending) ([]store.RosterGroup, error) {
	cli, err := r.client()
	if err != nil {
		return nil, err
	}
	mids := make([]string, 0, len(groups))
	for _, p := range groups {
		mids = append(mids, p.ID)
	}
	res, err := cli.GetChats(mids, true, false)
	if err != nil {
		return nil, lineRosterError(err)
	}
	var out []store.RosterGroup
	for _, chat := range res.Chats {
		g, err := lineRosterGroup(chat, r.lc.Mid, func(u networkid.UserID, name string) (int64, error) {
			return r.mx.EnsureRosterIdentity(ctx, r.accountID, u, name, "member")
		})
		if err != nil {
			return nil, err
		}
		if g.NativeID == "" {
			continue
		}
		g.ConversationID = r.c.portalConversation(ctx, r.br, networkid.PortalKey{ID: networkid.PortalID(chat.ChatMid), Receiver: r.login.ID})
		out = append(out, g)
	}
	return out, nil
}

// LINE can report an expired session in a TalkException rather than an HTTP 401.
func lineRosterError(err error) error {
	if line.IsAuthError(err) {
		return directory.ErrAuth
	}
	return err
}

// lineRosterGroup is one LINE group's read: its members by MID, without the user; invitees are not
// members. A group of more than 50 counting the user keeps only its count.
func lineRosterGroup(chat line.Chat, self string, ensure func(networkid.UserID, string) (int64, error)) (store.RosterGroup, error) {
	if chat.ChatMid == "" || chat.Extra.GroupExtra == nil {
		return store.RosterGroup{}, nil
	}
	mids := make([]string, 0, len(chat.Extra.GroupExtra.MemberMids))
	for mid := range chat.Extra.GroupExtra.MemberMids {
		mids = append(mids, mid)
	}
	sort.Strings(mids)
	size := len(mids)
	if _, listed := chat.Extra.GroupExtra.MemberMids[self]; self != "" && !listed {
		size++ // the user is a member whether or not LINE lists them
	}
	g := store.RosterGroup{NativeID: chat.ChatMid, Kind: "group", Title: chat.ChatName, Size: size}
	if size > rosterSmall {
		return g, nil
	}
	users := make([]rosterUser, 0, len(mids))
	for _, mid := range mids {
		users = append(users, rosterUser{ID: networkid.UserID(mid)})
	}
	ms, err := rosterMembers(users, func(u networkid.UserID) bool { return string(u) == self }, ensure)
	if err != nil {
		return g, err
	}
	g.Members, g.Complete = ms, true
	return g, nil
}
