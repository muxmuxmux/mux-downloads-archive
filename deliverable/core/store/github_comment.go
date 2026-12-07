package store

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
)

const GitHubLocalCommentPrefix = "local-comment/"

// LockGitHubComments serializes comment submission and sync for one account, even if its
// connector is replaced while a submission is in flight.
func (s *Store) LockGitHubComments(accountID string) func() {
	value, _ := s.githubCommentLocks.LoadOrStore(accountID, &sync.Mutex{})
	mu := value.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

func githubCommentReceiptKey(nativeID string) string { return "gh/comment-receipt/" + nativeID }

// RecordGitHubCommentReceipt keeps the exact provider association available if local promotion fails.
func (s *Store) RecordGitHubCommentReceipt(ctx context.Context, item *Item, nativeID string) error {
	return s.SetSourceStateJSON(ctx, item.AccountID, githubCommentReceiptKey(nativeID), item.ID)
}

func (s *Store) GitHubCommentReceipt(ctx context.Context, accountID, nativeID string) (*Item, error) {
	var itemID int64
	found, err := s.SourceStateJSON(ctx, accountID, githubCommentReceiptKey(nativeID), &itemID)
	if err != nil || !found {
		return nil, err
	}
	return s.GetItem(ctx, itemID)
}

// ConfirmGitHubComment replaces the local attempt ID with the provider's exact comment ID.
// Canonical GitHub sync subsequently reads and updates the same row.
func (s *Store) ConfirmGitHubComment(ctx context.Context, item *Item, nativeID, summary string, payload json.RawMessage) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `UPDATE most_item
		SET native_id = ?, send_status = 'sent', send_error = '', ts = ?, summary = ?, payload = ?
		WHERE id = ? AND native_id = ? AND conversation_id = ? AND account_id = ?
		  AND kind = 'github' AND from_me = 1 AND send_status IN ('pending', 'uncertain', 'sent')`,
		nativeID, item.TS, summary, string(payload), item.ID, item.NativeID, item.ConversationID, item.AccountID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return errors.New("the saved GitHub comment is unavailable")
	}
	if err = bumpConversation(ctx, tx, item.ConversationID, item.TS, true, false); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM most_source_state WHERE account_id = ? AND key = ?`,
		item.AccountID, githubCommentReceiptKey(nativeID)); err != nil {
		return err
	}
	return tx.Commit()
}

// RecoverInterruptedGitHubComments keeps unresolved submissions visible after a restart.
func (s *Store) RecoverInterruptedGitHubComments(ctx context.Context) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE most_item SET send_status = 'uncertain', send_error = ''
		WHERE kind = 'github' AND from_me = 1 AND send_status = 'pending'
		  AND native_id LIKE '%/' || ? || '%'`, GitHubLocalCommentPrefix)
	return err
}
