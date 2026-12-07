package api

import (
	"context"
	"time"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"

	"most/core/directory"
	"most/core/localmx"
	"most/core/store"
)

// Matrix's roster (directory.md "Rosters"): the joined members of each group room, through
// /joined_members, when the members the client already knows are at most 50. The Matrix client is
// mux's own (networks/matrix), linked in only with the goolm tag, so it is reached by its method.

const rosterMatrixRooms = "matrix.rooms"

// matrixRosterClient is the Matrix client's member read.
type matrixRosterClient interface {
	RosterMembers(ctx context.Context, roomID string, limit int) (map[string]string, int, error)
}

func init() {
	rosterFactories["matrix"] = func(c *Core, accountID string, mx *localmx.Connector, br *bridgev2.Bridge, login *bridgev2.UserLogin) rosterSource {
		mc, ok := login.Client.(matrixRosterClient)
		if !ok {
			return nil
		}
		r := &matrixRoster{c: c, accountID: accountID, mx: mx, br: br, login: login, mc: mc}
		r.q = &queuedRoster{c: c, accountID: accountID, job: rosterMatrixRooms, batch: 1, list: r.list, read: r.read}
		return r
	}
}

type matrixRoster struct {
	c         *Core
	accountID string
	mx        *localmx.Connector
	br        *bridgev2.Bridge
	login     *bridgev2.UserLogin
	mc        matrixRosterClient
	q         *queuedRoster
}

func (r *matrixRoster) jobs() []directory.RosterJob {
	return []directory.RosterJob{{Name: rosterMatrixRooms, Every: directory.Weekly, Pause: 5 * time.Second, DayBudget: 200}}
}

func (r *matrixRoster) step(ctx context.Context, job, cursor string) (directory.RosterStep, error) {
	if job != rosterMatrixRooms {
		return directory.RosterStep{Done: true}, nil
	}
	return r.q.step(ctx, cursor)
}

// list reads, on the device, the account's group rooms: its portals that are neither direct chats
// nor spaces.
func (r *matrixRoster) list(ctx context.Context, _ string) (rosterListPage, error) {
	portals, err := r.br.GetAllPortalsWithMXID(ctx)
	if err != nil {
		return rosterListPage{}, err
	}
	var page rosterListPage
	for _, p := range portals {
		if p == nil || p.Portal == nil || p.Receiver != r.login.ID || p.RoomType == database.RoomTypeDM || p.RoomType == database.RoomTypeSpace {
			continue
		}
		page.Read = append(page.Read, rosterPending{ID: string(p.ID), Kind: "group", Title: p.Name})
	}
	page.Done = true
	return page, nil
}

func (r *matrixRoster) read(ctx context.Context, groups []rosterPending) ([]store.RosterGroup, error) {
	var out []store.RosterGroup
	for _, p := range groups {
		members, count, err := r.mc.RosterMembers(ctx, p.ID, rosterSmall)
		if err != nil {
			return nil, err
		}
		g, err := matrixRosterGroup(p, members, count, string(r.login.ID), func(u networkid.UserID, name string) (int64, error) {
			return r.mx.EnsureRosterIdentity(ctx, r.accountID, u, name, "member")
		})
		if err != nil {
			return nil, err
		}
		g.ConversationID = r.c.portalConversation(ctx, r.br, networkid.PortalKey{ID: networkid.PortalID(p.ID), Receiver: r.login.ID})
		out = append(out, g)
	}
	return out, nil
}

// matrixRosterGroup is one room's read: its joined members by Matrix user ID, without the user. A
// room of more than 50, or one the client did not read, keeps only its count.
func matrixRosterGroup(p rosterPending, members map[string]string, count int, self string,
	ensure func(networkid.UserID, string) (int64, error)) (store.RosterGroup, error) {
	g := store.RosterGroup{NativeID: p.ID, Kind: "group", Title: p.Title, Size: max(count, len(members))}
	if members == nil || g.Size > rosterSmall {
		return g, nil
	}
	users := make([]rosterUser, 0, len(members))
	for u, name := range members {
		users = append(users, rosterUser{ID: networkid.UserID(u), Name: name})
	}
	sortRosterUsers(users)
	ms, err := rosterMembers(users, func(u networkid.UserID) bool { return string(u) == self }, ensure)
	if err != nil {
		return g, err
	}
	g.Members, g.Complete = ms, true
	return g, nil
}
