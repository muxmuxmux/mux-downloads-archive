// Package people groups identities into persons (see people.md).
//
// Grouping is recomputed as a whole by Engine.Recompute: identities that share a normalized phone or
// email key (contact cards included) form one person, the append-only merge-op log applies the
// user's manual merges and splits on top, and splits are never re-merged automatically. The result
// is a deterministic function of the identities, their keys and the log. Local person row IDs are
// kept stable across recomputations by giving each group the ID of the old person that held most of
// its identities.
package people

import (
	"context"
	"database/sql"
	"errors"

	"most/core/store"
)

// Resolve returns the person of an identity, creating one when the identity has none yet. It is the
// fast path for a new identity: it joins a person that shares an exact key, otherwise it gets a
// person of its own. Engine.Recompute is the authority and corrects this on its next run.
func Resolve(ctx context.Context, s *store.Store, identityID int64) (int64, error) {
	var personID int64
	err := s.DB.QueryRowContext(ctx, `SELECT person_id FROM most_person_identity WHERE identity_id = ? LIMIT 1`, identityID).Scan(&personID)
	if err == nil {
		return personID, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	// A KDE pin authenticates a device. Even a legacy row that contains multiple pins
	// supplies no evidence for merging its person with another device identity.
	err = s.DB.QueryRowContext(ctx, `
		SELECT pi.person_id FROM most_identity_key k
		JOIN most_identity_key other ON other.type = k.type AND other.value = k.value AND other.identity_id <> k.identity_id
		JOIN most_person_identity pi ON pi.identity_id = other.identity_id
		WHERE k.identity_id = ? AND k.type <> 'kdeconnect' ORDER BY pi.person_id LIMIT 1`, identityID).Scan(&personID)
	if errors.Is(err, sql.ErrNoRows) {
		ident, err := s.GetIdentity(ctx, identityID)
		if err != nil || ident == nil {
			return 0, err
		}
		res, err := s.DB.ExecContext(ctx, `INSERT INTO most_person (display_name, avatar) VALUES (?, ?)`, ident.DisplayName, ident.Avatar)
		if err != nil {
			return 0, err
		}
		personID, _ = res.LastInsertId()
	} else if err != nil {
		return 0, err
	}
	_, err = s.DB.ExecContext(ctx, `INSERT INTO most_person_identity (person_id, identity_id, source) VALUES (?, ?, 'auto') ON CONFLICT DO NOTHING`, personID, identityID)
	return personID, err
}

// RefreshName gives a person the identity's name when the person has none yet. Engine.Recompute
// later picks the final name by the rules of people.md.
func RefreshName(ctx context.Context, s *store.Store, identityID int64, name string) error {
	if name == "" {
		return nil
	}
	_, err := s.DB.ExecContext(ctx, `
		UPDATE most_person SET display_name = ?
		WHERE display_name = '' AND id IN (SELECT person_id FROM most_person_identity WHERE identity_id = ?)`, name, identityID)
	return err
}
