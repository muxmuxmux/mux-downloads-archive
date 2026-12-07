package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

type ChatSendRoute struct {
	ProfileID string
	NativeID  string
	Network   string
	TargetKey string
}

type chatSendRouteKey struct{}

// WithChatSend binds an explicitly submitted message to its existing chat in the insert transaction.
func WithChatSend(ctx context.Context, route ChatSendRoute) context.Context {
	return context.WithValue(ctx, chatSendRouteKey{}, route)
}

func bindChatSend(ctx context.Context, tx *sql.Tx, it *Item, route ChatSendRoute) error {
	if !it.FromMe || it.Kind != "message" || it.RelationType != "" || route.NativeID == "" || route.Network == "" || route.ProfileID == "" {
		return errors.New("invalid chat send")
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO most_chat_send (item_id, profile_id, route_native, network, target_key, attempt_ts)
		VALUES (?, ?, ?, ?, ?, ?)`, it.ID, route.ProfileID, route.NativeID, route.Network, route.TargetKey, it.TS)
	if err == nil {
		it.CanRetrySend = it.SendStatus == "failed"
		it.ChatSendProfileID = route.ProfileID
	}
	return err
}

func (s *Store) ChatSendRoute(ctx context.Context, itemID int64) (*ChatSendRoute, error) {
	var r ChatSendRoute
	err := s.queryer().QueryRowContext(ctx, `SELECT profile_id, route_native, network, target_key FROM most_chat_send WHERE item_id = ?`, itemID).
		Scan(&r.ProfileID, &r.NativeID, &r.Network, &r.TargetKey)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &r, err
}

func (s *Store) IsChatSend(ctx context.Context, nativeID string) bool {
	var exists bool
	_ = s.queryer().QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM most_chat_send cs
		JOIN most_item it ON it.id = cs.item_id WHERE it.native_id = ?)`, nativeID).Scan(&exists)
	return exists
}

// ClaimChatSendRetry keeps the visible row and replaces its attempt ID. A late result for the
// previous attempt cannot update the new attempt.
func (s *Store) ClaimChatSendRetry(ctx context.Context, it *Item, nextNativeID string) (bool, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `UPDATE most_item SET native_id = ?, send_status = 'retrying', send_error = ''
		WHERE id = ? AND native_id = ? AND conversation_id = ? AND account_id = ? AND send_status = 'failed'
		AND EXISTS (SELECT 1 FROM most_chat_send WHERE item_id = most_item.id)`,
		nextNativeID, it.ID, it.NativeID, it.ConversationID, it.AccountID)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil || n == 0 {
		return false, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE most_chat_send SET attempt_ts = ? WHERE item_id = ?`, now(), it.ID); err != nil {
		return false, err
	}
	if err = tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// CompleteChatSendWithEchoID binds the returned native identifier for a synchronous network
// that generates its own message ID when it dispatches.
func (s *Store) CompleteChatSendWithEchoID(ctx context.Context, attemptID, echoID string) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE most_item SET native_id = ?, send_status = 'sent', send_error = ''
		WHERE native_id = ? AND send_status IN ('pending', 'retrying') AND from_me = 1
		AND EXISTS (SELECT 1 FROM most_chat_send WHERE item_id = most_item.id)`, echoID, attemptID)
	return err
}

type InterruptedChatSend struct {
	ConversationID int64
	NativeID       string
}

// RecoverInterruptedChatSends marks only prior-process local attempts whose outcome was lost.
func (s *Store) RecoverInterruptedChatSends(ctx context.Context, startedAt time.Time) ([]InterruptedChatSend, error) {
	rows, err := s.DB.QueryContext(ctx, `UPDATE most_item SET send_status = 'uncertain', send_error = ''
		WHERE EXISTS (SELECT 1 FROM most_chat_send cs WHERE cs.item_id = most_item.id AND cs.attempt_ts < ?1
			AND CASE WHEN cs.network = 'bitchat' AND cs.route_native NOT LIKE '%/mesh'
				THEN cs.attempt_ts <= ?2 AND most_item.send_status IN ('pending', 'retrying', 'sent')
				ELSE most_item.send_status IN ('pending', 'retrying') END)
		RETURNING conversation_id, native_id`, startedAt.UnixMilli(), startedAt.Add(-24*time.Hour).UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var changes []InterruptedChatSend
	for rows.Next() {
		var item InterruptedChatSend
		if err = rows.Scan(&item.ConversationID, &item.NativeID); err != nil {
			return nil, err
		}
		changes = append(changes, item)
	}
	return changes, rows.Err()
}
