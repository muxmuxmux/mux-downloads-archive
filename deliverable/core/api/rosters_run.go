package api

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"

	"most/core/directory"
	"most/core/localmx"
	"most/core/store"
)

// rosterFactory makes one account's roster source for a network built into this binary.
type rosterFactory func(c *Core, accountID string, mx *localmx.Connector, br *bridgev2.Bridge, login *bridgev2.UserLogin) rosterSource

// rosterFactories are the roster sources of networks whose files register them, each behind the
// network's build tag.
var rosterFactories = map[string]rosterFactory{}

// rosterSmall is the largest group, counting the user, whose members a roster read asks for: the
// same limit as a small group chat (directory.md "Rosters").
const rosterSmall = 50

// rosterPending is a group a run listed and reads later.
type rosterPending struct {
	ID    string `json:"id"`
	Title string `json:"title,omitempty"`
	Kind  string `json:"kind,omitempty"`
	Size  int    `json:"size,omitempty"`
	// Hash is a network's access value for the group (a Telegram channel's access hash).
	Hash int64 `json:"hash,omitempty"`
}

// rosterListPage is what one list request found.
type rosterListPage struct {
	// Read are groups to read members of later.
	Read []rosterPending
	// Groups are recorded now without members: too large, or not readable.
	Groups []store.RosterGroup
	// Next is the list's next cursor; "" or Done ends the list.
	Next string
	Done bool
}

// rosterRun is one run's progress, kept in source state between steps.
type rosterRun struct {
	Started int64           `json:"started"`
	Steps   int             `json:"steps"`
	Listed  bool            `json:"listed,omitempty"`
	Cursor  string          `json:"cursor,omitempty"`
	Pending []rosterPending `json:"pending,omitempty"`
}

// queuedRoster runs one roster job in steps (directory.md "Rosters"): list requests first, then
// member reads of batch groups per request, one request per step.
type queuedRoster struct {
	c         *Core
	accountID string
	job       string
	// full says a finished list is every group the account is in, so a group it lacks was left.
	full  bool
	batch int
	list  func(ctx context.Context, cursor string) (rosterListPage, error)
	read  func(ctx context.Context, groups []rosterPending) ([]store.RosterGroup, error)
	now   func() time.Time
}

func (q *queuedRoster) key() string { return "roster/" + q.job + "/run" }

func (q *queuedRoster) clock() time.Time {
	if q.now != nil {
		return q.now()
	}
	return time.Now()
}

// stopsRun says an error stops the whole run rather than skipping one group.
func stopsRun(err error) bool {
	return errors.Is(err, directory.ErrRateLimited) || errors.Is(err, directory.ErrChallenge) ||
		errors.Is(err, directory.ErrAuth) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

func (q *queuedRoster) step(ctx context.Context, cursor string) (directory.RosterStep, error) {
	now := q.clock().UnixMilli()
	var run rosterRun
	if cursor != "" {
		if _, err := q.c.Store.SourceStateJSON(ctx, q.accountID, q.key(), &run); err != nil {
			return directory.RosterStep{}, err
		}
	}
	if cursor == "" || run.Started == 0 {
		run = rosterRun{Started: now}
	}
	changed := false
	if !run.Listed {
		page, err := q.list(ctx, run.Cursor)
		if err != nil {
			return directory.RosterStep{}, directory.Classify(err)
		}
		if len(page.Groups) > 0 {
			if err = q.c.Store.ApplyRoster(ctx, store.RosterRead{AccountID: q.accountID, Groups: page.Groups, Now: now}); err != nil {
				return directory.RosterStep{}, err
			}
			changed = true
		}
		ids := make([]string, 0, len(page.Read))
		for _, p := range page.Read {
			ids = append(ids, p.ID)
		}
		if err = q.c.Store.TouchRosterGroups(ctx, q.accountID, ids, now); err != nil {
			return directory.RosterStep{}, err
		}
		run.Pending = append(run.Pending, page.Read...)
		run.Cursor = page.Next
		if page.Done || page.Next == "" {
			run.Listed, run.Cursor = true, ""
			if q.full {
				if err = q.c.Store.LeaveRosterGroupsBefore(ctx, q.accountID, run.Started, now); err != nil {
					return directory.RosterStep{}, err
				}
			}
		}
	} else if len(run.Pending) > 0 {
		n := min(max(q.batch, 1), len(run.Pending))
		groups, err := q.read(ctx, run.Pending[:n])
		if err != nil {
			if err = directory.Classify(err); stopsRun(err) {
				return directory.RosterStep{}, err
			}
			// One unreadable group (gone, or no longer the account's) does not stop the run.
			q.c.log.Warn().Str("account", q.accountID).Str("job", q.job).Err(err).Msg("Skipped a roster group")
			groups = nil
		}
		if len(groups) > 0 {
			if err = q.c.Store.ApplyRoster(ctx, store.RosterRead{AccountID: q.accountID, Groups: groups, Now: now}); err != nil {
				return directory.RosterStep{}, err
			}
			changed = true
		}
		run.Pending = run.Pending[n:]
	}
	run.Steps++
	if run.Listed && len(run.Pending) == 0 {
		if err := q.c.Store.SetSourceStateJSON(ctx, q.accountID, q.key(), rosterRun{}); err != nil {
			return directory.RosterStep{}, err
		}
		q.c.log.Info().Str("account", q.accountID).Str("job", q.job).Int("steps", run.Steps).Msg("Finished a roster run")
		return directory.RosterStep{Done: true, Changed: changed}, nil
	}
	if err := q.c.Store.SetSourceStateJSON(ctx, q.accountID, q.key(), run); err != nil {
		return directory.RosterStep{}, err
	}
	return directory.RosterStep{Next: strconv.Itoa(run.Steps), Changed: changed}, nil
}

// rosterMembers turns a group's member user IDs into identities, without the user and without
// repeats, in the order given.
func rosterMembers(users []rosterUser, self func(networkid.UserID) bool,
	ensure func(networkid.UserID, string) (int64, error)) ([]int64, error) {
	seen := map[networkid.UserID]bool{}
	out := make([]int64, 0, len(users))
	for _, u := range users {
		if u.ID == "" || seen[u.ID] || self(u.ID) {
			continue
		}
		seen[u.ID] = true
		id, err := ensure(u.ID, u.Name)
		if err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, nil
}

// rosterUser is one member as a network named them.
type rosterUser struct {
	ID   networkid.UserID
	Name string
}

// portalConversation is the conversation of a portal in mux, 0 when it has none.
func (c *Core) portalConversation(ctx context.Context, br *bridgev2.Bridge, key networkid.PortalKey) int64 {
	portal, err := br.GetExistingPortalByKey(ctx, key)
	if err != nil || portal == nil || portal.MXID == "" {
		return 0
	}
	id, _, err := c.Store.ConversationIDByNativeID(ctx, string(portal.MXID))
	if err != nil {
		return 0
	}
	return id
}

// sortRosterUsers orders members by ID, so a read from a map is stable.
func sortRosterUsers(users []rosterUser) {
	slices.SortFunc(users, func(a, b rosterUser) int { return strings.Compare(string(a.ID), string(b.ID)) })
}
