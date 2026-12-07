package api

import (
	"context"
	"time"

	"most/core/networks"
	"most/core/store"
)

// importSlugBatches bounds an import's LinkedIn slug reads (data-exports.md "Matching after an
// import"); the background reads catch up on the rest.
const importSlugBatches = 5

// matchImport is the standard last step of every import (data-exports.md "Matching after an
// import"): it reads missing live identifiers where the network has a cheap lookup, regroups
// people so strong identifiers join, and records how the import's records matched.
func (c *Core) matchImport(owner string) (store.ImportMatch, error) {
	ctx, cancel := context.WithTimeout(c.ctx, 3*time.Minute)
	defer cancel()
	if bridge, ok := c.directoryTarget(owner).(*bridgeTarget); ok && bridge.network == "linkedin" &&
		bridge.login != nil && bridge.login.Client != nil && bridge.login.Client.IsLoggedIn() {
		if n, err := networks.Get("linkedin"); err == nil && n.PublicHandles != nil {
			login := bridge.login
			fetch := func(ctx context.Context, ids []string) (map[string]string, error) {
				return n.PublicHandles(ctx, login, ids)
			}
			c.readImportHandles(ctx, bridge, fetch)
		}
	}
	return c.countImportMatch(ctx, owner)
}

// readImportHandles runs an import's bounded slug batches.
func (c *Core) readImportHandles(ctx context.Context, target *bridgeTarget, fetch func(context.Context, []string) (map[string]string, error)) {
	for range importSlugBatches {
		if n, err := c.publicHandleBatch(ctx, target, true, fetch); err != nil || n == 0 {
			return
		}
	}
}

// countImportMatch regroups people and counts the owner's imported records: joined with a record
// from another source, in an open suggestion, or unmatched. It saves the counts on the import.
func (c *Core) countImportMatch(ctx context.Context, owner string) (store.ImportMatch, error) {
	var match store.ImportMatch
	change, err := c.people.Recompute(ctx)
	if err != nil {
		return match, err
	}
	c.publishPeopleChange(change)
	suggested := map[int64]bool{}
	for _, s := range c.people.Suggestions() {
		suggested[s.PersonIDs[0]], suggested[s.PersonIDs[1]] = true, true
	}
	rows, err := c.Store.DB.QueryContext(ctx, `
		SELECT pi.person_id, EXISTS (
			SELECT 1 FROM most_person_identity o JOIN most_identity oi ON oi.id = o.identity_id
			WHERE o.person_id = pi.person_id AND NOT EXISTS (
				SELECT 1 FROM most_identity_source os WHERE os.identity_id = oi.id AND os.account_id LIKE 'file-import/%'))
		FROM most_identity i
		JOIN most_identity_source s ON s.identity_id = i.id AND s.account_id = ? AND s.origin = 'directory'
		JOIN most_person_identity pi ON pi.identity_id = i.id`, store.FileImportAccountID(owner))
	if err != nil {
		return match, err
	}
	defer rows.Close()
	for rows.Next() {
		var person int64
		var joined bool
		if err = rows.Scan(&person, &joined); err != nil {
			return match, err
		}
		switch {
		case joined:
			match.Joined++
		case suggested[person]:
			match.Suggested++
		default:
			match.Unmatched++
		}
	}
	if err = rows.Err(); err != nil {
		return match, err
	}
	c.log.Info().Int("joined", match.Joined).Int("suggested", match.Suggested).Int("unmatched", match.Unmatched).
		Msg("Matched an import's records")
	return match, c.Store.SetFileImportMatch(ctx, owner, match)
}
