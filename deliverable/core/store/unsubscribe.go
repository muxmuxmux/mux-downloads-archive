package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// Unsubscribed senders (email.md "Unsubscribe", data-model.md "Unsubscribed senders"): user-curated
// state keyed by the sender's lowercased address. No unsubscribe URI is ever stored.

// Unsubscribed is one sender the user unsubscribed from.
type Unsubscribed struct {
	Address   string `json:"address"`
	AccountID string `json:"account_id"`
	Method    string `json:"method"`
	TS        int64  `json:"ts"`
	Muted     bool   `json:"muted"`
}

// SetUnsubscribed records an unsubscribe. The sender's mute stays as it was unless mute is set.
func (s *Store) SetUnsubscribed(ctx context.Context, address, accountID, method string, ts int64, mute bool) error {
	address = strings.ToLower(strings.TrimSpace(address))
	if address == "" || method == "" {
		return errors.New("an unsubscribe needs a sender and a method")
	}
	_, err := s.DB.ExecContext(ctx, `
		INSERT INTO most_unsubscribe (address, account_id, method, ts, muted) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (address) DO UPDATE SET account_id = excluded.account_id, method = excluded.method,
			ts = excluded.ts, muted = MAX(most_unsubscribe.muted, excluded.muted)`, address, accountID, method, ts, mute)
	return err
}

// SetUnsubscribedMuted mutes or unmutes an unsubscribed sender; it reports whether there was one.
func (s *Store) SetUnsubscribedMuted(ctx context.Context, address string, muted bool) (bool, error) {
	res, err := s.DB.ExecContext(ctx, `UPDATE most_unsubscribe SET muted = ? WHERE address = ?`, muted, strings.ToLower(strings.TrimSpace(address)))
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// UnsubscribedSender returns the sender's unsubscribe, or nil.
func (s *Store) UnsubscribedSender(ctx context.Context, address string) (*Unsubscribed, error) {
	u := &Unsubscribed{}
	err := s.DB.QueryRowContext(ctx, `SELECT address, account_id, method, ts, muted FROM most_unsubscribe WHERE address = ?`,
		strings.ToLower(strings.TrimSpace(address))).Scan(&u.Address, &u.AccountID, &u.Method, &u.TS, &u.Muted)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return u, err
}

// EmailSenderMuted reports whether an email item's sender is an unsubscribed sender the user muted.
func (s *Store) EmailSenderMuted(ctx context.Context, it *Item) (bool, error) {
	if it == nil || it.Kind != "email" || it.FromMe || it.SenderIdentityID == nil {
		return false, nil
	}
	var n int
	err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM most_identity i JOIN most_unsubscribe u ON u.address = i.native_id
		WHERE i.id = ? AND u.muted = 1`, *it.SenderIdentityID).Scan(&n)
	return n > 0, err
}

// LatestEmailFrom returns the latest stored email from someone else whose sender identity is the
// address, on any email network and account, or nil.
func (s *Store) LatestEmailFrom(ctx context.Context, address string) (*Item, error) {
	address = strings.ToLower(strings.TrimSpace(address))
	if address == "" {
		return nil, nil
	}
	it, err := scanItem(s.DB.QueryRowContext(ctx, `SELECT `+itemCols+itemFrom+`
		WHERE it.sender_identity_id IN (SELECT id FROM most_identity WHERE network IN ('gmail', 'outlook', 'imap', 'pop3') AND native_id = ?)
			AND it.kind = 'email' AND it.from_me = 0
		ORDER BY it.ts DESC, it.id DESC LIMIT 1`, address))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return it, err
}

// LatestEmailFromOthers returns a conversation's latest email from someone else, or nil.
func (s *Store) LatestEmailFromOthers(ctx context.Context, convID int64) (*Item, error) {
	it, err := scanItem(s.DB.QueryRowContext(ctx, `SELECT `+itemCols+itemFrom+`
		WHERE it.conversation_id = ? AND it.kind = 'email' AND it.from_me = 0
		ORDER BY it.ts DESC, it.id DESC LIMIT 1`, convID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return it, err
}

// ConversationsOnlyFrom lists the email conversations of an account whose emails from others all
// come from the address (and that have at least one).
func (s *Store) ConversationsOnlyFrom(ctx context.Context, accountID, address string) ([]int64, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT it.conversation_id FROM most_item it LEFT JOIN most_identity si ON si.id = it.sender_identity_id
		WHERE it.account_id = ? AND it.kind = 'email' AND it.from_me = 0
		GROUP BY it.conversation_id
		HAVING SUM(CASE WHEN si.native_id = ? THEN 0 ELSE 1 END) = 0`, accountID, strings.ToLower(strings.TrimSpace(address)))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}
