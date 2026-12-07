package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"most/core/knowledge"
)

// Identity provenance and directory imports (directory.md "Provenance", data-model.md "Identity
// sources").

// Provenance origins.
const (
	OriginChat      = "chat"
	OriginDirectory = "directory"
	OriginEmail     = "email"
	OriginSearch    = "search"
	OriginLookup    = "lookup"
	OriginCard      = "card"
)

// IdentitySource is one way an account knows an identity.
type IdentitySource struct {
	AccountID string `json:"account_id"`
	Origin    string `json:"origin"`
	Relation  string `json:"relation,omitempty"`
	FirstSeen int64  `json:"first_seen"`
	LastSeen  int64  `json:"last_seen"`
	Uses      int    `json:"uses,omitempty"`
}

// AddIdentitySource records that an account knows an identity through origin, refreshing last_seen,
// the relation (when given) and the directory generation.
func (s *Store) AddIdentitySource(ctx context.Context, identityID int64, accountID, origin, relation string, gen int64) error {
	return addIdentitySource(ctx, s.DB, identityID, accountID, origin, relation, gen)
}

type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func addIdentitySource(ctx context.Context, db execer, identityID int64, accountID, origin, relation string, gen int64) error {
	ts := now()
	_, err := db.ExecContext(ctx, `
		INSERT INTO most_identity_source (identity_id, account_id, origin, relation, first_seen, last_seen, sync_gen)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (identity_id, account_id, origin) DO UPDATE SET
			last_seen = excluded.last_seen,
			relation = CASE WHEN excluded.relation <> '' THEN excluded.relation ELSE relation END,
			sync_gen = MAX(sync_gen, excluded.sync_gen)`,
		identityID, accountID, origin, relation, ts, ts, gen)
	return err
}

// UseIdentity counts a use of an identity (a tap, a merge or a message), which keeps a search
// result from expiring, and promotes it to a lookup of that account.
func (s *Store) UseIdentity(ctx context.Context, identityID int64, accountID string) error {
	if _, err := s.DB.ExecContext(ctx, `UPDATE most_identity_source SET uses = uses + 1 WHERE identity_id = ?`, identityID); err != nil {
		return err
	}
	if accountID == "" {
		return nil
	}
	return s.AddIdentitySource(ctx, identityID, accountID, OriginLookup, "", 0)
}

// IdentitySources lists how each account knows the given identities, by identity.
func (s *Store) IdentitySources(ctx context.Context, ids []int64) (map[int64][]*IdentitySource, error) {
	out := map[int64][]*IdentitySource{}
	if len(ids) == 0 {
		return out, nil
	}
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT identity_id, account_id, origin, relation, first_seen, last_seen, uses
		FROM most_identity_source WHERE identity_id IN (`+placeholders(len(ids))+`) ORDER BY identity_id, account_id, origin`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		src := &IdentitySource{}
		if err = rows.Scan(&id, &src.AccountID, &src.Origin, &src.Relation, &src.FirstSeen, &src.LastSeen, &src.Uses); err != nil {
			return nil, err
		}
		out[id] = append(out[id], src)
	}
	return out, rows.Err()
}

// SearchAvatar is the saved avatar of an exact provider identity.
type SearchAvatar struct {
	NativeID string
	URI      string
}

// SearchAvatars finds pictures of identities the searching account already knows.
func (s *Store) SearchAvatars(ctx context.Context, accountID, network string, ids []int64) (map[int64]SearchAvatar, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	args := []any{accountID, network}
	for _, id := range ids {
		args = append(args, id)
	}
	rows, err := s.DB.QueryContext(ctx, `
		SELECT i.id, i.native_id, i.avatar
		FROM most_identity i JOIN most_account a ON a.network = i.network
		WHERE a.id = ? AND i.network = ? AND i.id IN (`+placeholders(len(ids))+`) AND i.avatar <> ''
		AND (EXISTS (SELECT 1 FROM most_identity_source src
			WHERE src.identity_id = i.id AND src.account_id = a.id AND src.origin IN ('chat', 'directory'))
		OR EXISTS (SELECT 1 FROM most_conversation_identity ci JOIN most_conversation c ON c.id = ci.conversation_id
			WHERE ci.identity_id = i.id AND c.account_id = a.id AND c.kind <> 'story_feed'))`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]SearchAvatar{}
	for rows.Next() {
		var id int64
		var avatar SearchAvatar
		if err := rows.Scan(&id, &avatar.NativeID, &avatar.URI); err != nil {
			return nil, err
		}
		out[id] = avatar
	}
	return out, rows.Err()
}

// DirectoryEntry is one person a directory, search or lookup returned.
type DirectoryEntry struct {
	Network  string
	NativeID string
	// MXID is the ghost's Matrix ID for bridge networks, so the identity matches the one localmx
	// writes for the same ghost.
	MXID   string
	Name   string
	Avatar string
	// Keys are normalized (type, value) pairs.
	Keys     [][2]string
	Extra    map[string]string
	Relation string
	// ProfileFacts are display-only observations from this account's directory response.
	ProfileFacts []knowledge.Fact
}

// ImportIdentities writes a page of directory entries in one transaction: the identities, their
// names (a new name only fills an empty one, so a chat name is not overwritten), keys and extras,
// and the account's provenance with the generation. It reports the identity IDs in entry order and
// fires one identity change for the whole page.
func (s *Store) ImportIdentities(ctx context.Context, accountID, origin string, gen int64, entries []DirectoryEntry) ([]int64, error) {
	if len(entries) == 0 {
		return nil, nil
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	ids, changed, err := importIdentities(ctx, tx, accountID, origin, gen, entries, false)
	if err != nil {
		return nil, err
	}
	if origin == OriginDirectory {
		if err = applyDirectoryProfiles(ctx, tx, accountID, entries, ids); err != nil {
			return nil, err
		}
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	if changed {
		s.identityChanged(ids[0])
	}
	return ids, nil
}

func importIdentities(ctx context.Context, tx *sql.Tx, accountID, origin string, gen int64, entries []DirectoryEntry, replace bool) ([]int64, bool, error) {
	ids := make([]int64, len(entries))
	// changed is true when anything grouping reads changed: a new identity, name, avatar, key or
	// provenance row. Only then is people grouping recomputed, once for the page.
	var err error
	changed := false
	affected := func(res sql.Result, err error) error {
		if err == nil {
			if n, _ := res.RowsAffected(); n > 0 {
				changed = true
			}
		}
		return err
	}
	for i, e := range entries {
		var mx any
		if e.MXID != "" {
			mx = e.MXID
		}
		// "dir" marks an identity a directory created, which CollectOrphanIdentities may remove.
		if err = affected(tx.ExecContext(ctx, `INSERT INTO most_identity (network, native_id, mxid, extra) VALUES (?, ?, ?, '{"dir":"1"}') ON CONFLICT DO NOTHING`, e.Network, e.NativeID, mx)); err != nil {
			return nil, false, err
		}
		var id int64
		var curName, curExtra string
		if err = tx.QueryRowContext(ctx, `SELECT id, display_name, extra FROM most_identity WHERE network = ? AND native_id = ?`, e.Network, e.NativeID).Scan(&id, &curName, &curExtra); err != nil {
			return nil, false, err
		}
		ids[i] = id
		if e.Name != "" && (curName == "" || replace && curName != e.Name) {
			if err = affected(tx.ExecContext(ctx, `UPDATE most_identity SET display_name = ? WHERE id = ?`, e.Name, id)); err != nil {
				return nil, false, err
			}
		}
		if e.Avatar != "" {
			if err = affected(tx.ExecContext(ctx, `UPDATE most_identity SET avatar = ? WHERE id = ? AND avatar = ''`, e.Avatar, id)); err != nil {
				return nil, false, err
			}
		}
		if replace {
			extra := map[string]string{"dir": "1"}
			for k, v := range e.Extra {
				extra[k] = v
			}
			raw, _ := json.Marshal(extra)
			if curExtra != string(raw) {
				if err = affected(tx.ExecContext(ctx, `UPDATE most_identity SET extra = ? WHERE id = ?`, string(raw), id)); err != nil {
					return nil, false, err
				}
			}
			if err = affected(tx.ExecContext(ctx, `DELETE FROM most_identity_key WHERE identity_id = ?`, id)); err != nil {
				return nil, false, err
			}
		} else if len(e.Extra) > 0 {
			merged := map[string]string{}
			_ = json.Unmarshal([]byte(curExtra), &merged)
			changed := false
			for k, v := range e.Extra {
				if v != "" && merged[k] != v {
					merged[k], changed = v, true
				}
			}
			if changed {
				raw, _ := json.Marshal(merged)
				if _, err = tx.ExecContext(ctx, `UPDATE most_identity SET extra = ? WHERE id = ?`, string(raw), id); err != nil {
					return nil, false, err
				}
			}
		}
		for _, k := range e.Keys {
			if err = affected(tx.ExecContext(ctx, `INSERT INTO most_identity_key (identity_id, type, value) VALUES (?, ?, ?) ON CONFLICT DO NOTHING`, id, k[0], k[1])); err != nil {
				return nil, false, err
			}
		}
		var known int
		if err = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM most_identity_source WHERE identity_id = ? AND account_id = ? AND origin = ? AND (relation = ? OR ? = '')`,
			id, accountID, origin, e.Relation, e.Relation).Scan(&known); err != nil {
			return nil, false, err
		}
		if known == 0 {
			changed = true
		}
		if err = addIdentitySource(ctx, tx, id, accountID, origin, e.Relation, gen); err != nil {
			return nil, false, err
		}
	}
	return ids, changed, nil
}

// ReplaceDirectorySnapshot applies a complete pushed roster atomically. Names can be refreshed
// without replacing other identity metadata or any chat provenance.
func (s *Store) ReplaceDirectorySnapshot(ctx context.Context, accountID string, entries []DirectoryEntry) (bool, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	var gen int64
	if err = tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(sync_gen), 0) + 1 FROM most_identity_source
		WHERE account_id = ? AND origin = 'directory'`, accountID).Scan(&gen); err != nil {
		return false, err
	}
	ids, changed, err := importIdentities(ctx, tx, accountID, OriginDirectory, gen, entries, false)
	if err != nil {
		return false, err
	}
	for i, entry := range entries {
		if entry.Name == "" {
			continue
		}
		res, err := tx.ExecContext(ctx, `UPDATE most_identity SET display_name = ?
			WHERE id = ? AND display_name <> ?`, entry.Name, ids[i], entry.Name)
		if err != nil {
			return false, err
		}
		n, _ := res.RowsAffected()
		changed = changed || n > 0
	}
	removed, err := deleteUnseenDirectory(ctx, tx, accountID, gen)
	if err != nil {
		return false, err
	}
	if isSteamAccount(accountID) {
		if err = recordSteamRoster(ctx, tx, accountID, entries, ids, changed || removed > 0); err != nil {
			return false, err
		}
	}
	if err = tx.Commit(); err != nil {
		return false, err
	}
	changed = changed || removed > 0
	if changed {
		s.identityChanged(0)
	}
	if removed > 0 {
		_, err = s.CollectOrphanIdentities(ctx)
	}
	return changed, err
}

func deleteUnseenDirectory(ctx context.Context, db execer, accountID string, gen int64) (int, error) {
	res, err := db.ExecContext(ctx, `DELETE FROM most_identity_source WHERE account_id = ? AND origin = 'directory' AND sync_gen < ?`, accountID, gen)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	return int(n), err
}

// FinishDirectoryPass removes the account's directory rows that the finished pass gen did not see,
// then deletes identities left with no provenance, conversation or item. It reports how many
// directory rows were removed.
func (s *Store) FinishDirectoryPass(ctx context.Context, accountID string, gen int64) (int, error) {
	return s.finishDirectoryPass(ctx, accountID, gen, "", "", "")
}

// CommitDirectoryPass commits the completed pass's checkpoint and roster removals together.
func (s *Store) CommitDirectoryPass(ctx context.Context, accountID string, gen int64, key, before, after string) error {
	_, err := s.finishDirectoryPass(ctx, accountID, gen, key, before, after)
	return err
}

func (s *Store) finishDirectoryPass(ctx context.Context, accountID string, gen int64, key, before, after string) (int, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	if key != "" {
		res, err := tx.ExecContext(ctx, `UPDATE most_source_state SET value = ? WHERE account_id = ? AND key = ? AND value = ?`, after, accountID, key, before)
		if err != nil {
			return 0, err
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return 0, errors.New("directory checkpoint changed before finalization")
		}
	}
	n, err := deleteUnseenDirectory(ctx, tx, accountID, gen)
	if err != nil {
		return 0, err
	}
	if n > 0 {
		if err := removeUnseenDirectoryProfiles(ctx, tx, accountID); err != nil {
			return 0, err
		}
		if _, err := collectOrphanIdentities(ctx, tx); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	if n > 0 {
		s.identityChanged(0)
	}
	return n, nil
}

// RemoveAccountSources drops an account's provenance of the given origins (Remove synced
// contacts), then collects orphaned identities.
func (s *Store) RemoveAccountSources(ctx context.Context, accountID string, origins ...string) (int, error) {
	if len(origins) == 0 {
		return 0, errors.New("no origins")
	}
	args := []any{accountID}
	for _, o := range origins {
		args = append(args, o)
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `DELETE FROM most_identity_source WHERE account_id = ? AND origin IN (`+placeholders(len(origins))+`)`, args...)
	if err != nil {
		return 0, err
	}
	if slices.Contains(origins, OriginDirectory) {
		if _, err = tx.ExecContext(ctx, `DELETE FROM most_provider_stream WHERE account_id=? AND scope='directory'
			AND collection=(SELECT network||'.profile' FROM most_account WHERE id=?)`, accountID, accountID); err != nil {
			return 0, err
		}
		if isSteamAccount(accountID) {
			if _, err = tx.ExecContext(ctx, `DELETE FROM most_provider_stream WHERE account_id=? AND collection IN (?,?)`,
				accountID, SteamRosterCollection, SteamNicknamesCollection); err != nil {
				return 0, err
			}
		}
	}
	removed, err := collectOrphanIdentities(ctx, tx)
	if err != nil {
		return 0, err
	}
	if err = tx.Commit(); err != nil {
		return 0, err
	}
	if removed > 0 {
		s.identityChanged(0)
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

// ExpireSearchSources deletes search rows last seen before cutoff that were never used.
func (s *Store) ExpireSearchSources(ctx context.Context, cutoff int64) (int, error) {
	res, err := s.DB.ExecContext(ctx, `DELETE FROM most_identity_source WHERE origin = 'search' AND uses = 0 AND last_seen < ?`, cutoff)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	if n > 0 {
		_, err = s.CollectOrphanIdentities(ctx)
	}
	return int(n), err
}

// CollectOrphanIdentities deletes identities that only provenance kept: they had provenance once,
// have none now, and take part in no conversation and no item. Identities that never had any
// provenance row are older than provenance and are left alone; so are contact cards, whose sources
// manage them.
func (s *Store) CollectOrphanIdentities(ctx context.Context) (int, error) {
	n, err := collectOrphanIdentities(ctx, s.DB)
	if n > 0 {
		s.identityChanged(0)
	}
	return n, err
}

func collectOrphanIdentities(ctx context.Context, db execer) (int, error) {
	res, err := db.ExecContext(ctx, `
		DELETE FROM most_identity WHERE id IN (
			SELECT i.id FROM most_identity i
			WHERE json_extract(i.extra, '$.dir') = '1'
			AND NOT EXISTS (SELECT 1 FROM most_identity_source src WHERE src.identity_id = i.id)
			AND NOT EXISTS (SELECT 1 FROM most_conversation_identity ci WHERE ci.identity_id = i.id)
			AND NOT EXISTS (SELECT 1 FROM most_item_identity ii WHERE ii.identity_id = i.id)
			AND NOT EXISTS (SELECT 1 FROM most_item it WHERE it.sender_identity_id = i.id))`)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

// SearchIdentityIDs returns the IDs of identities whose name or handle matches the typed words, and
// of identities with a phone key containing the query's digits (at least 3), up to limit.
func (s *Store) SearchIdentityIDs(ctx context.Context, query string, limit int) ([]int64, error) {
	if limit <= 0 {
		limit = 200
	}
	var ids []int64
	seen := map[int64]bool{}
	add := func(rows *sql.Rows, err error) error {
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id int64
			if err = rows.Scan(&id); err != nil {
				return err
			}
			if !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
		return rows.Err()
	}
	if m := s.ftsMatch(query); m != "" {
		if err := add(s.DB.QueryContext(ctx, `SELECT rowid FROM most_identity_fts WHERE most_identity_fts MATCH ? LIMIT ?`, m, limit)); err != nil {
			return nil, err
		}
	}
	digits := digitsOnly(query)
	if len(digits) >= 3 && len(digits)*2 >= len(strings.TrimSpace(query)) {
		if err := add(s.DB.QueryContext(ctx, `SELECT DISTINCT identity_id FROM most_identity_key WHERE type = 'phone' AND value LIKE ? LIMIT ?`, "%"+digits+"%", limit)); err != nil {
			return nil, err
		}
	}
	if strings.Contains(query, "@") {
		if err := add(s.DB.QueryContext(ctx, `SELECT DISTINCT identity_id FROM most_identity_key WHERE type = 'email' AND value LIKE ? LIMIT ?`, "%"+strings.ToLower(strings.TrimSpace(query))+"%", limit)); err != nil {
			return nil, err
		}
	}
	return ids, nil
}

func digitsOnly(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// RecordCorrespondents writes, for every email account, the addresses the user sent email to as
// email provenance with the relation "correspondent"; uses holds how many emails were sent to each
// (directory.md "Directory sources"). It reports how many rows were new.
func (s *Store) RecordCorrespondents(ctx context.Context) (int, error) {
	var before int
	_ = s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM most_identity_source WHERE origin = 'email'`).Scan(&before)
	ts := now()
	_, err := s.DB.ExecContext(ctx, `
		INSERT INTO most_identity_source (identity_id, account_id, origin, relation, first_seen, last_seen, uses)
		SELECT ii.identity_id, it.account_id, 'email', 'correspondent', MIN(it.ts), MAX(it.ts), COUNT(DISTINCT it.id)
		FROM most_item it
		JOIN most_account a ON a.id = it.account_id AND a.kind = 'email'
		JOIN most_item_identity ii ON ii.item_id = it.id AND ii.role IN ('to', 'cc')
		WHERE it.from_me = 1 AND NOT `+BulkMailItem+`
		GROUP BY ii.identity_id, it.account_id
		ON CONFLICT (identity_id, account_id, origin) DO UPDATE SET
			last_seen = MAX(last_seen, excluded.last_seen), uses = excluded.uses, relation = 'correspondent'`, ts)
	if err != nil {
		return 0, err
	}
	var after int
	_ = s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM most_identity_source WHERE origin = 'email'`).Scan(&after)
	return after - before, nil
}
