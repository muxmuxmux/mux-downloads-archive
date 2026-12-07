package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

type nativeSendProfileKey struct{}
type nativeSendSnapshotKey struct{}

func WithNativeSendProfile(ctx context.Context, profileID string) context.Context {
	return context.WithValue(ctx, nativeSendProfileKey{}, profileID)
}

// WithNativeSendSnapshot binds a private submission to the same transaction as the timeline item.
// Only interactive sends carry a profile. Other dispatch workflows retain their own retry controls.
func WithNativeSendSnapshot(ctx context.Context, snapshot any) (context.Context, error) {
	if profile, _ := ctx.Value(nativeSendProfileKey{}).(string); profile == "" {
		return ctx, nil
	}
	raw, err := json.Marshal(snapshot)
	if err != nil {
		return ctx, err
	}
	return context.WithValue(ctx, nativeSendSnapshotKey{}, raw), nil
}

func bindNativeSend(ctx context.Context, tx *sql.Tx, item *Item) error {
	raw, ok := ctx.Value(nativeSendSnapshotKey{}).([]byte)
	if !ok {
		return nil
	}
	profile := ctx.Value(nativeSendProfileKey{}).(string)
	_, err := tx.ExecContext(ctx, `INSERT INTO most_native_send (item_id, profile_id, snapshot) VALUES (?, ?, ?)`, item.ID, profile, raw)
	if err == nil {
		item.ChatSendProfileID = profile
		item.NativeSendAttempt = 1
		item.CanRetrySend = item.SendStatus == "failed"
	}
	return err
}

func (s *Store) NativeSendSnapshot(ctx context.Context, itemID int64, profileID string, target any) error {
	var raw []byte
	err := s.DB.QueryRowContext(ctx, `SELECT snapshot FROM most_native_send WHERE item_id = ? AND profile_id = ?`, itemID, profileID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return errors.New("the original submission is unavailable in this profile")
	}
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, target)
}

func (s *Store) ClaimNativeSendRetry(ctx context.Context, item *Item, profileID string) (bool, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	result, err := tx.ExecContext(ctx, `UPDATE most_item SET send_status = 'pending', send_error = ''
		WHERE id = ? AND conversation_id = ? AND account_id = ? AND native_id = ? AND from_me = 1
		  AND send_status = 'failed'
		  AND EXISTS (SELECT 1 FROM most_native_send WHERE item_id = most_item.id AND profile_id = ? AND attempt = ?)`,
		item.ID, item.ConversationID, item.AccountID, item.NativeID, profileID, item.NativeSendAttempt)
	if err != nil {
		return false, err
	}
	changed, err := result.RowsAffected()
	if err != nil || changed != 1 {
		return false, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE most_native_send SET attempt = attempt + 1 WHERE item_id = ?`, item.ID); err != nil {
		return false, err
	}
	return true, tx.Commit()
}
