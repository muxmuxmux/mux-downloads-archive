package store

import (
	"context"
	"database/sql"
	"errors"
)

const steamAvatarSource = `EXISTS (
	SELECT 1 FROM most_identity_source s WHERE s.identity_id = most_identity.id
	AND s.account_id = ? AND s.origin = 'directory' AND s.relation = 'friend'
)`

// SteamAvatarTarget returns a confirmed friend whose requested avatar still needs applying.
// A preexisting avatar owned by another importer is left alone.
func (s *Store) SteamAvatarTarget(ctx context.Context, account, peer, hash string) (int64, string, error) {
	var id int64
	var avatar string
	err := s.DB.QueryRowContext(ctx, `SELECT id, avatar FROM most_identity
		WHERE network = 'steam' AND native_id = ? AND `+steamAvatarSource+`
		AND json_extract(extra, '$.steam_avatar_expected') = ?
		AND COALESCE(json_extract(extra, '$.steam_avatar_applied'), '') <> ?
		AND (avatar = '' OR avatar = json_extract(extra, '$.steam_avatar_ref'))`,
		peer, account, hash, hash).Scan(&id, &avatar)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return id, avatar, err
}

// SetSteamAvatar checks membership, the requested hash and ownership again after a download.
func (s *Store) SetSteamAvatar(ctx context.Context, id int64, account, hash, previous, uri string) (bool, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `UPDATE most_identity SET avatar = ?,
		extra = json_set(extra, '$.steam_avatar_applied', ?, '$.steam_avatar_ref', ?)
		WHERE id = ? AND network = 'steam' AND avatar = ? AND `+steamAvatarSource+`
		AND json_extract(extra, '$.steam_avatar_expected') = ?
		AND (avatar = '' OR avatar = json_extract(extra, '$.steam_avatar_ref'))`, uri, hash, uri, id, previous, account, hash)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	if n > 0 {
		if err = recordSteamAvatar(ctx, tx, account, id, hash, uri); err != nil {
			return false, err
		}
	}
	if err = tx.Commit(); err != nil {
		return false, err
	}
	if n > 0 && previous != uri {
		s.identityChanged(id)
		return true, nil
	}
	return false, nil
}
