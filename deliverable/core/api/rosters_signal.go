//go:build !no_signal

package api

import (
	"context"
	"time"

	"github.com/google/uuid"
	signal "go.mau.fi/mautrix-signal/pkg/connector"
	"go.mau.fi/mautrix-signal/pkg/signalid"
	"go.mau.fi/mautrix-signal/pkg/signalmeow"
	"go.mau.fi/mautrix-signal/pkg/signalmeow/types"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"

	"most/core/directory"
	"most/core/localmx"
	"most/core/store"
)

// Signal's roster (directory.md "Rosters"): the members of each group whose key the account's
// storage sync saved and that has no chat in mux, one group per request.

const rosterSignalGroups = "signal.groups"

func init() {
	rosterFactories["signal"] = func(c *Core, accountID string, mx *localmx.Connector, br *bridgev2.Bridge, login *bridgev2.UserLogin) rosterSource {
		sc, ok := login.Client.(*signal.SignalClient)
		if !ok || sc.Client == nil || sc.Client.Store == nil {
			return nil
		}
		r := &signalRoster{c: c, accountID: accountID, mx: mx, br: br, login: login, sc: sc}
		r.q = &queuedRoster{c: c, accountID: accountID, job: rosterSignalGroups, batch: 1, list: r.list, read: r.read}
		return r
	}
}

type signalRoster struct {
	c         *Core
	accountID string
	mx        *localmx.Connector
	br        *bridgev2.Bridge
	login     *bridgev2.UserLogin
	sc        *signal.SignalClient
	q         *queuedRoster
}

func (r *signalRoster) jobs() []directory.RosterJob {
	return []directory.RosterJob{{Name: rosterSignalGroups, Every: directory.Weekly, Pause: 30 * time.Second, DayBudget: 50}}
}

func (r *signalRoster) step(ctx context.Context, job, cursor string) (directory.RosterStep, error) {
	if job != rosterSignalGroups {
		return directory.RosterStep{Done: true}, nil
	}
	return r.q.step(ctx, cursor)
}

// list reads, on the device, the groups whose master key the account stored, and keeps those
// without a chat in mux.
func (r *signalRoster) list(ctx context.Context, _ string) (rosterListPage, error) {
	rows, err := r.br.DB.Database.Query(ctx, `SELECT group_identifier FROM signalmeow_groups WHERE account_id = $1`,
		r.sc.Client.Store.ACI.String())
	if err != nil {
		return rosterListPage{}, err
	}
	defer rows.Close()
	var page rosterListPage
	for rows.Next() {
		var gid string
		if err = rows.Scan(&gid); err != nil {
			return rosterListPage{}, err
		}
		if gid == "" || r.conversationOf(ctx, gid) != 0 {
			continue // a group with a chat has its members from its chat
		}
		page.Read = append(page.Read, rosterPending{ID: gid, Kind: "group"})
	}
	if err = rows.Err(); err != nil {
		return rosterListPage{}, err
	}
	page.Done = true
	return page, nil
}

func (r *signalRoster) read(ctx context.Context, groups []rosterPending) ([]store.RosterGroup, error) {
	names := map[uuid.UUID]string{}
	if contacts, err := r.sc.Client.Store.RecipientStore.LoadAllContacts(ctx); err == nil {
		for _, ct := range contacts {
			if n := signalRecipientName(ct); n != "" {
				names[ct.ACI] = n
			}
		}
	}
	var out []store.RosterGroup
	for _, p := range groups {
		group, _, err := r.sc.Client.RetrieveGroupByID(ctx, types.GroupIdentifier(p.ID), 0)
		if err != nil {
			return nil, err
		}
		g, ok, err := signalRosterGroup(group, r.sc.Client.Store.ACI, names, func(u networkid.UserID, name string) (int64, error) {
			return r.mx.EnsureRosterIdentity(ctx, r.accountID, u, name, "member")
		})
		if err != nil {
			return nil, err
		}
		if ok {
			g.NativeID = p.ID
			out = append(out, g)
		}
	}
	return out, nil
}

func signalRecipientName(ct *types.Recipient) string {
	if ct == nil {
		return ""
	}
	for _, n := range []string{ct.Nickname, ct.ContactName, ct.Profile.Name} {
		if n != "" {
			return n
		}
	}
	return ""
}

// signalRosterGroup is one Signal group's full member list, without the user. Pending, requesting
// and banned people are not members. A terminated group, or one the user is no longer in, is not
// recorded.
func signalRosterGroup(group *signalmeow.Group, self uuid.UUID, names map[uuid.UUID]string,
	ensure func(networkid.UserID, string) (int64, error)) (store.RosterGroup, bool, error) {
	if group == nil || group.Terminated {
		return store.RosterGroup{}, false, nil
	}
	in := false
	var users []rosterUser
	for _, m := range group.Members {
		if m == nil || m.ACI == uuid.Nil {
			continue
		}
		if m.ACI == self {
			in = true
			continue
		}
		users = append(users, rosterUser{ID: signalid.MakeUserID(m.ACI), Name: names[m.ACI]})
	}
	if !in {
		return store.RosterGroup{}, false, nil
	}
	members, err := rosterMembers(users, func(networkid.UserID) bool { return false }, ensure)
	if err != nil {
		return store.RosterGroup{}, false, err
	}
	return store.RosterGroup{NativeID: string(group.GroupIdentifier), Kind: "group", Title: group.Title,
		Size: len(users) + 1, Complete: true, Members: members}, true, nil
}

// conversationOf is a group's chat in mux, 0 when it has none.
func (r *signalRoster) conversationOf(ctx context.Context, gid string) int64 {
	key := networkid.PortalKey{ID: signalid.MakeGroupPortalID(types.GroupIdentifier(gid))}
	if r.br.Config.SplitPortals {
		key.Receiver = r.login.ID
	}
	return r.c.portalConversation(ctx, r.br, key)
}
