package store

import "context"

type InterruptedEmailSend struct {
	ConversationID int64
	NativeID       string
}

// RecoverInterruptedEmailSends clears a pending indication from the previous Core process.
// A later provider Sent copy can confirm the same item.
func (s *Store) RecoverInterruptedEmailSends(ctx context.Context, startedAt int64) ([]InterruptedEmailSend, error) {
	rows, err := s.DB.QueryContext(ctx, `UPDATE most_item SET send_status = 'uncertain', send_error = ''
		WHERE kind = 'email' AND from_me = 1 AND send_status = 'pending' AND ts < ?
			AND account_id IN (SELECT id FROM most_account WHERE kind = 'email' AND network IN ('gmail', 'outlook', 'imap', 'pop3'))
			AND native_id = account_id || '/msg/' || json_extract(CASE WHEN json_valid(payload) THEN payload ELSE '{}' END, '$.message_id')
		RETURNING conversation_id, native_id`, startedAt)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var changes []InterruptedEmailSend
	for rows.Next() {
		var item InterruptedEmailSend
		if err = rows.Scan(&item.ConversationID, &item.NativeID); err != nil {
			return nil, err
		}
		changes = append(changes, item)
	}
	return changes, rows.Err()
}
