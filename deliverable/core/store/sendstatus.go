package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/mattn/go-sqlite3"
)

// SetItemSendStatus records the connector's reported state. SQLite contention is retried here,
// independently of the transport send. Returns zero when nothing changed.
func (s *Store) SetItemSendStatus(ctx context.Context, nativeID, status, errMsg string) (int64, error) {
	return s.setItemSendStatus(ctx, nativeID, status, errMsg, nil)
}

// SetItemSendStatusWithPost also reports the first provider confirmation of a queued local post.
func (s *Store) SetItemSendStatusWithPost(ctx context.Context, nativeID, status, errMsg string) (int64, bool, error) {
	var post bool
	id, err := s.setItemSendStatus(ctx, nativeID, status, errMsg, &post)
	return id, post, err
}

func (s *Store) setItemSendStatus(ctx context.Context, nativeID, status, errMsg string, confirmed *bool) (int64, error) {
	id, err := s.writeSendStatus(ctx, nativeID, status, errMsg, false, confirmed)
	for _, wait := range []time.Duration{100 * time.Millisecond, 500 * time.Millisecond, 2 * time.Second} {
		var sqliteErr sqlite3.Error
		if !errors.As(err, &sqliteErr) || (sqliteErr.Code != sqlite3.ErrBusy && sqliteErr.Code != sqlite3.ErrLocked) {
			break
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return 0, ctx.Err()
		case <-timer.C:
		}
		id, err = s.writeSendStatus(ctx, nativeID, status, errMsg, true, confirmed)
	}
	return id, err
}

func (s *Store) writeSendStatus(ctx context.Context, nativeID, status, errMsg string, retry bool, confirmed *bool) (int64, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	var firstPost bool
	if confirmed != nil && (status == "sent" || status == "delivered" || status == "read") {
		err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM most_item WHERE native_id = ?
			AND from_me = 1 AND kind = 'message' AND relation_type = ''
			AND send_status IN ('pending', 'retrying', 'uncertain'))`, nativeID).Scan(&firstPost)
		if err != nil {
			return 0, err
		}
	}
	var newPersonMultiFailure bool
	if status == "failed" {
		err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM most_blast_attempt a
			JOIN most_blast_recipient r ON r.id = a.recipient_id AND r.item_native_id = a.item_native_id
			JOIN most_person_multi_send pm ON pm.blast_id = r.blast_id
			JOIN most_item it ON it.native_id = a.item_native_id AND it.send_status <> 'failed'
			WHERE a.item_native_id = ?)`, nativeID).Scan(&newPersonMultiFailure)
		if err != nil {
			return 0, err
		}
	}
	rel := Item{NativeID: nativeID, SendStatus: status}
	// Sent, delivered and read progress in order. A retry must also leave in place a success that
	// another callback could have saved during the wait.
	err = tx.QueryRowContext(ctx, `UPDATE most_item SET send_status = ?1, send_error = ?2 WHERE native_id = ?3
		AND NOT (?1 <> 'failed' AND `+statusRank("send_status")+` > `+statusRank("?1")+`
			AND NOT (?1 = 'uncertain' AND send_status = 'sent' AND account_id IN
				(SELECT id FROM most_account WHERE network = 'bitchat')))
		AND NOT (?1 = 'uncertain' AND send_status = 'failed')
		AND NOT (?1 = 'failed' AND kind = 'email' AND send_status IN ('sent', 'delivered', 'read'))
		AND NOT (?1 = 'failed' AND send_status IN ('sent', 'delivered', 'read') AND
			(?4 OR relation_type = 'redaction' OR EXISTS (SELECT 1 FROM most_blast_attempt WHERE item_native_id = most_item.native_id)
				OR EXISTS (SELECT 1 FROM most_chat_send WHERE item_id = most_item.id)))
		AND NOT (?1 IN ('pending', 'retrying') AND send_status IN ('failed', 'uncertain')
			AND EXISTS (SELECT 1 FROM most_chat_send WHERE item_id = most_item.id))
		RETURNING conversation_id, relation_type, event_type, relates_to`, status, errMsg, nativeID, retry).
		Scan(&rel.ConversationID, &rel.RelationType, &rel.EventType, &rel.RelatesTo)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if newPersonMultiFailure {
		if _, err := tx.ExecContext(ctx, `UPDATE most_blast_recipient SET updated_ts = MAX(updated_ts + 1, ?)
			WHERE id = (SELECT recipient_id FROM most_blast_attempt WHERE item_native_id = ?)`, now(), nativeID); err != nil {
			return 0, err
		}
	}
	if err = applyMessageDeletion(ctx, tx, &rel); err != nil {
		return 0, err
	}
	if err = tx.Commit(); err != nil {
		return 0, err
	}
	if confirmed != nil {
		*confirmed = firstPost
	}
	return rel.ConversationID, nil
}
