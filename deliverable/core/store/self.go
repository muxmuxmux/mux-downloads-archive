package store

import (
	"context"
	"database/sql"
	"errors"
)

// The user's marks on their own identities (people.md "Marking yourself"); the people engine owns
// them, and the email source reads them as it stores mail.

// SelfMarked reports whether the user marked the identity (network, normalised native ID) as
// their own.
func (s *Store) SelfMarked(ctx context.Context, network, nativeID string) (bool, error) {
	var one int
	err := s.DB.QueryRowContext(ctx, `SELECT 1 FROM most_self_identity WHERE network = ? AND native_id = ? AND state = 'mine'`,
		network, nativeID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// AddSelfMail records an email item that counts as sent by the user only because of a mark, so
// unmarking restores it (data-model.md "Person").
func (s *Store) AddSelfMail(ctx context.Context, itemNativeID string) error {
	_, err := s.DB.ExecContext(ctx, `INSERT OR IGNORE INTO most_self_mail (item_native_id) VALUES (?)`, itemNativeID)
	return err
}
