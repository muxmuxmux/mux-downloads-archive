package store

import (
	"context"
	"database/sql"
	"errors"
)

type DiscardedSourceMessage struct {
	NativeID       string
	ConversationID int64
}

// DiscardFailedReviewedRecipient keeps the attempt ledger for throttling and removes
// the failed route and its local failed messages from view in one transaction.
func (s *Store) DiscardFailedReviewedRecipient(ctx context.Context, broadcastID, recipientID int64) ([]DiscardedSourceMessage, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE most_blast_recipient AS r
		SET status = 'discarded', error = '', text = '', updated_ts = MAX(updated_ts + 1, ?)
		WHERE r.blast_id = ? AND r.id = ?
		AND (EXISTS (SELECT 1 FROM most_person_multi_send WHERE blast_id = r.blast_id)
			OR EXISTS (SELECT 1 FROM most_blast_saved_send WHERE blast_id = r.blast_id))
		AND ((r.status = 'failed' AND r.item_native_id = '') OR (r.status = 'accepted' AND EXISTS (
			SELECT 1 FROM most_item it JOIN most_blast_route route ON route.recipient_id = r.id
			WHERE it.native_id = r.item_native_id AND it.conversation_id = r.conversation_id
				AND it.account_id = route.account_id AND it.from_me = 1 AND it.send_status = 'failed')))`,
		now(), broadcastID, recipientID)
	if err := requireDiscardedSend(res, err); err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT it.native_id, it.conversation_id FROM most_blast_attempt a
		JOIN most_item it ON it.native_id = a.item_native_id
		JOIN most_blast_route route ON route.recipient_id = a.recipient_id AND route.account_id = it.account_id
		WHERE a.recipient_id = ? AND it.from_me = 1 AND it.send_status = 'failed'`, recipientID)
	if err != nil {
		return nil, err
	}
	var items []DiscardedSourceMessage
	for rows.Next() {
		var item DiscardedSourceMessage
		if err := rows.Scan(&item.NativeID, &item.ConversationID); err != nil {
			rows.Close()
			return nil, err
		}
		items = append(items, item)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, item := range items {
		if _, err := tx.ExecContext(ctx, deleteLocalMessage, item.NativeID); err != nil {
			return nil, err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE most_person_multi_payload SET attachment_bytes = NULL
		WHERE blast_id = ? AND attachment_bytes IS NOT NULL AND NOT EXISTS (
			SELECT 1 FROM most_blast_recipient lane LEFT JOIN most_item it ON it.native_id = lane.item_native_id
			WHERE lane.blast_id = ? AND lane.status <> 'discarded'
				AND COALESCE(it.send_status, '') NOT IN ('sent', 'delivered', 'read'))`, broadcastID, broadcastID); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return items, nil
}

// DiscardFailedItem only deletes a currently failed outgoing message. Checking in the
// deletion transaction prevents a connector acknowledgement from racing the confirmation.
func (s *Store) DiscardFailedItem(ctx context.Context, conversationID int64, nativeID string) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var candidate string
	err = tx.QueryRowContext(ctx, `SELECT native_id FROM most_item WHERE native_id = ? AND conversation_id = ?
		AND from_me = 1 AND relation_type = '' AND kind = 'message' AND send_status = 'failed'`, nativeID, conversationID).Scan(&candidate)
	if errors.Is(err, sql.ErrNoRows) {
		return errors.New("this send failure is no longer current")
	}
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE most_blast_recipient AS r
		SET status = 'discarded', error = '', text = '', updated_ts = MAX(updated_ts + 1, ?)
		WHERE r.status = 'accepted' AND r.item_native_id = ? AND r.conversation_id = ?
		AND (EXISTS (SELECT 1 FROM most_blast_saved_send WHERE blast_id = r.blast_id)
			OR EXISTS (SELECT 1 FROM most_person_multi_send WHERE blast_id = r.blast_id))`,
		now(), candidate, conversationID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, deleteLocalMessage, candidate); err != nil {
		return err
	}
	return tx.Commit()
}

func requireDiscardedSend(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n != 1 {
		err = errors.New("this send failure is no longer current")
	}
	return err
}
