package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
)

// EnsureChatPhoneRecipient records an explicitly selected address. The identity has no matching
// key, so typing a number cannot merge contacts or silently resolve an ambiguous name.
func (s *Store) EnsureChatPhoneRecipient(ctx context.Context, profileID, phone string) (int64, error) {
	if profileID != EverythingProfile && profileID != GlobalProfile {
		if err := s.profileExists(ctx, profileID); err != nil {
			return 0, err
		}
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	var identityID int64
	err = tx.QueryRowContext(ctx, `SELECT identity_id FROM most_chat_phone_recipient WHERE profile_id = ? AND phone = ?`, profileID, phone).Scan(&identityID)
	if errors.Is(err, sql.ErrNoRows) {
		key := sha256.Sum256([]byte(profileID + "\x00" + phone))
		if err = tx.QueryRowContext(ctx, `INSERT INTO most_identity (network, native_id, display_name)
			VALUES ('localaddress', ?, ?) RETURNING id`, fmt.Sprintf("%x", key), phone).Scan(&identityID); err != nil {
			return 0, err
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO most_chat_phone_recipient
			(profile_id, phone, identity_id) VALUES (?, ?, ?)`, profileID, phone, identityID); err != nil {
			return 0, err
		}
	} else if err != nil {
		return 0, err
	}
	var personID int64
	err = tx.QueryRowContext(ctx, `SELECT person_id FROM most_person_identity WHERE identity_id = ?`, identityID).Scan(&personID)
	if errors.Is(err, sql.ErrNoRows) {
		if err = tx.QueryRowContext(ctx, `INSERT INTO most_person (display_name, tier)
			VALUES (?, 'card') RETURNING id`, phone).Scan(&personID); err != nil {
			return 0, err
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO most_person_identity (person_id, identity_id, source)
			VALUES (?, ?, 'manual')`, personID, identityID); err != nil {
			return 0, err
		}
	} else if err != nil {
		return 0, err
	}
	return personID, tx.Commit()
}

func (s *Store) ChatPhoneRecipients(ctx context.Context, profileID string, personID int64) ([]string, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT r.phone FROM most_chat_phone_recipient r
		JOIN most_person_identity pi ON pi.identity_id = r.identity_id
		WHERE r.profile_id = ? AND pi.person_id = ? ORDER BY r.phone`, profileID, personID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var phone string
		if err = rows.Scan(&phone); err != nil {
			return nil, err
		}
		out = append(out, phone)
	}
	return out, rows.Err()
}
