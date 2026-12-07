package api

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"most/core/directory"
	"most/core/networks"
	"most/core/people"
	"most/core/store"
)

// Background public-handle reads (data-exports.md "File imports"): LinkedIn search and chat
// records carry only the member ID, while the user's exported connections carry the profile URL.
// Reading the slugs of the few live records that could be the user's connections lets the exact
// slug link join them without a manual merge.
const (
	// publicHandleBatchSize is how many members one request reads.
	publicHandleBatchSize = 10
	// publicHandleBatchesPerDay caps background batches per account and local day.
	publicHandleBatchesPerDay = 4
	// publicHandleBatchGap spreads batches out: at most one per account in this time.
	publicHandleBatchGap = 30 * time.Minute
	// publicHandleSettle keeps batches out of the burst after an account connects.
	publicHandleSettle = 15 * time.Minute
)

// publicHandleBatchState is an account's background batch record.
type publicHandleBatchState struct {
	Day   string `json:"day"`
	Count int    `json:"count"`
	Last  int64  `json:"last"`
}

const publicHandleBatchKey = "public-handle-batch"

// errPublicHandleDeferred reports that a background batch may not run now.
var errPublicHandleDeferred = errors.New("public handle batch deferred")

// readBackgroundPublicHandles runs one small batch per healthy, settled LinkedIn account.
func (c *Core) readBackgroundPublicHandles() {
	n, err := networks.Get("linkedin")
	if err != nil || n.PublicHandles == nil {
		return
	}
	for _, t := range c.directoryTargets() {
		bridge, ok := t.(*bridgeTarget)
		if !ok || bridge.network != "linkedin" || bridge.login == nil || bridge.login.Client == nil ||
			!bridge.login.Client.IsLoggedIn() || !c.publicHandleSettled(bridge.accountID) {
			continue
		}
		login := bridge.login
		_, _ = c.publicHandleBatch(c.ctx, bridge, false, func(ctx context.Context, ids []string) (map[string]string, error) {
			return n.PublicHandles(ctx, login, ids)
		})
	}
}

// publicHandleSettled reports a connected account past its initial sync burst and not in use.
func (c *Core) publicHandleSettled(accountID string) bool {
	c.dir.mu.Lock()
	since, ok := c.dir.connectedSince[accountID]
	c.dir.mu.Unlock()
	return ok && time.Since(since) >= publicHandleSettle && c.directoryReady(accountID)
}

// publicHandleBatch reads, in one request, the public handles of up to publicHandleBatchSize live
// LinkedIn members of the account that could be the user's connections and were never read: those
// in an open suggestion with a person holding the account's imported connection, and first-degree
// members. It respects the daily cap, the gap between batches and the account's lookup budget and
// backoff, and returns how many members it read.
//
// An import's matching step (importRun) also reads members with an imported connection's exact
// name, and is bounded by the import instead of the background cap and gap.
func (c *Core) publicHandleBatch(ctx context.Context, target directory.Target, importRun bool,
	fetch func(context.Context, []string) (map[string]string, error)) (int, error) {
	account := target.AccountID()
	candidates, err := c.publicHandleCandidates(ctx, account, importRun)
	if err != nil || len(candidates) == 0 {
		return 0, err
	}
	now := c.now()
	var st publicHandleBatchState
	if _, err = c.Store.SourceStateJSON(ctx, account, publicHandleBatchKey, &st); err != nil {
		return 0, err
	}
	day := now.Local().Format("2006-01-02")
	if st.Day != day {
		st = publicHandleBatchState{Day: day, Last: st.Last}
	}
	if !importRun && (st.Count >= publicHandleBatchesPerDay || now.Sub(time.UnixMilli(st.Last)) < publicHandleBatchGap) {
		return 0, errPublicHandleDeferred
	}
	if len(candidates) > publicHandleBatchSize {
		candidates = candidates[:publicHandleBatchSize]
	}
	ids := make([]string, len(candidates))
	for i, cand := range candidates {
		ids[i] = cand.userID
	}
	var handles map[string]string
	err = c.live().RunLookup(ctx, target, func(ctx context.Context) error {
		var err error
		handles, err = fetch(ctx, ids)
		return err
	})
	outcome := "read"
	switch {
	case errors.Is(err, directory.ErrLookupLimited):
		outcome = "limited"
	case err != nil:
		outcome = "error"
	}
	// Counts and the outcome class only: never members, handles or error text.
	c.log.Info().Str("network", target.Network()).Str("outcome", outcome).Int("members", len(ids)).
		Int("handles", len(handles)).Msg("Read a background batch of public handles")
	if errors.Is(err, directory.ErrLookupLimited) {
		return 0, errPublicHandleDeferred
	}
	if !importRun {
		st.Count++
		st.Last = now.UnixMilli()
		if serr := c.Store.SetSourceStateJSON(ctx, account, publicHandleBatchKey, st); serr != nil {
			return 0, serr
		}
	}
	if err != nil {
		return 0, err
	}
	changed := false
	for _, cand := range candidates {
		if c.Store.SetSourceStateJSON(ctx, account, publicHandleKey(cand.userID), true) != nil {
			continue
		}
		if slug := handles[cand.userID]; slug != "" && c.Store.SetIdentityHandle(ctx, cand.identityID, slug) == nil {
			changed = true
		}
	}
	if changed {
		c.markPeopleDirty()
	}
	return len(candidates), nil
}

type publicHandleCandidate struct {
	identityID int64
	userID     string
}

// publicHandleCandidates lists the account's live LinkedIn members worth a background read, in a
// stable order: suggested against a person holding the account's imported connection first, then
// first-degree members. Members already read, or with a public handle, are left out.
func (c *Core) publicHandleCandidates(ctx context.Context, account string, sameName bool) ([]publicHandleCandidate, error) {
	imports := store.FileImportAccountID(account)
	known := func(ii *people.IdentityInfo) bool {
		return slices.ContainsFunc(ii.Sources, func(s *store.IdentitySource) bool { return s.AccountID == account })
	}
	holdsConnection := func(d *people.PersonDetail) bool {
		return slices.ContainsFunc(d.Identities, func(ii *people.IdentityInfo) bool {
			return store.IsLinkedInArchiveIdentity(ii.Network, ii.NativeID) &&
				slices.ContainsFunc(ii.Sources, func(s *store.IdentitySource) bool { return s.AccountID == imports })
		})
	}
	var out []publicHandleCandidate
	seen := map[int64]bool{}
	consider := func(ii *people.IdentityInfo) error {
		if seen[ii.ID] || ii.Network != "linkedin" || store.IsLinkedInArchiveIdentity(ii.Network, ii.NativeID) || !known(ii) {
			return nil
		}
		seen[ii.ID] = true
		handle, err := c.Store.IdentityHandle(ctx, ii.ID)
		if err != nil || handle != "" && !strings.EqualFold(handle, ii.NativeID) {
			return err
		}
		var done bool
		if found, err := c.Store.SourceStateJSON(ctx, account, publicHandleKey(ii.NativeID), &done); err != nil || found {
			return err
		}
		out = append(out, publicHandleCandidate{ii.ID, ii.NativeID})
		return nil
	}
	for _, s := range c.people.Suggestions() {
		a, err := c.people.Person(ctx, s.PersonIDs[0])
		if err != nil || a == nil {
			continue
		}
		b, err := c.people.Person(ctx, s.PersonIDs[1])
		if err != nil || b == nil {
			continue
		}
		for _, pair := range [][2]*people.PersonDetail{{a, b}, {b, a}} {
			if !holdsConnection(pair[1]) {
				continue
			}
			for _, ii := range pair[0].Identities {
				if err := consider(ii); err != nil {
					return nil, err
				}
			}
		}
	}
	rows, err := c.Store.DB.QueryContext(ctx, `SELECT id, native_id FROM most_identity
		WHERE network = 'linkedin' AND native_id NOT LIKE 'owner/%'
		AND json_valid(extra) AND json_extract(extra, '$.`+store.ConnectionDegreeField+`') = 1 ORDER BY id`)
	if err != nil {
		return nil, err
	}
	var firstDegree []*people.IdentityInfo
	var ids []int64
	for rows.Next() {
		ii := &people.IdentityInfo{Network: "linkedin"}
		if err = rows.Scan(&ii.ID, &ii.NativeID); err != nil {
			rows.Close()
			return nil, err
		}
		firstDegree = append(firstDegree, ii)
		ids = append(ids, ii.ID)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if sameName {
		// Live members with the exact name of one of the account's imported connections.
		nrows, err := c.Store.DB.QueryContext(ctx, `SELECT DISTINCT i.id, i.native_id FROM most_identity i
			JOIN most_identity_source s ON s.identity_id = i.id AND s.account_id = ?
			WHERE i.network = 'linkedin' AND i.native_id NOT LIKE 'owner/%' AND lower(trim(i.display_name)) IN (
				SELECT lower(trim(e.display_name)) FROM most_identity e JOIN most_identity_source es ON es.identity_id = e.id
				WHERE e.network = 'linkedin' AND e.native_id LIKE 'owner/%' AND es.account_id = ? AND trim(e.display_name) <> '')
			ORDER BY i.id`, account, imports)
		if err != nil {
			return nil, err
		}
		for nrows.Next() {
			ii := &people.IdentityInfo{Network: "linkedin"}
			if err = nrows.Scan(&ii.ID, &ii.NativeID); err != nil {
				nrows.Close()
				return nil, err
			}
			firstDegree = append(firstDegree, ii)
			ids = append(ids, ii.ID)
		}
		nrows.Close()
		if err = nrows.Err(); err != nil {
			return nil, err
		}
	}
	sources, err := c.Store.IdentitySources(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, ii := range firstDegree {
		ii.Sources = sources[ii.ID]
		if err := consider(ii); err != nil {
			return nil, err
		}
	}
	return out, nil
}
