package store

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
)

// UnreadFromScope keeps the user's unread start separately from provider counters.
const UnreadFromScope = "unread_from"

// unreadStartExists guards provider updates which must leave an explicit unread mark in place.
const unreadStartExists = `EXISTS (SELECT 1 FROM most_pref p WHERE p.scope = 'unread_from'
	AND p.key = CAST(most_conversation.id AS TEXT)
	AND (p.value = ' ' OR EXISTS (SELECT 1 FROM most_item i WHERE i.native_id = p.value AND i.conversation_id = most_conversation.id)))`

// RecordUnreadStart sets the unread divider and count together. An empty chat has no anchor yet.
func (s *Store) RecordUnreadStart(ctx context.Context, id int64, anchor string, count int) error {
	if anchor == "" {
		anchor = " "
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `INSERT INTO most_pref (scope, key, value, updated_ts)
		VALUES (?, ?, ?, ?) ON CONFLICT (scope, key) DO UPDATE SET value = excluded.value, updated_ts = excluded.updated_ts`,
		UnreadFromScope, strconv.FormatInt(id, 10), anchor, now()); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `UPDATE most_conversation SET unread_count = ? WHERE id = ?`, max(count, 1), id)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return sql.ErrNoRows
	}
	return tx.Commit()
}

// UnreadStart returns the marked message. An empty or nonexistent anchor is blank.
func (s *Store) UnreadStart(ctx context.Context, id int64) (string, error) {
	var value string
	err := s.DB.QueryRowContext(ctx, `SELECT value FROM most_pref WHERE scope = ? AND key = ?`, UnreadFromScope, strconv.FormatInt(id, 10)).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) || value == " " {
		return "", nil
	}
	return value, err
}

// ClearUnreadStart consumes the mark on a later open or an explicit read action.
func (s *Store) ClearUnreadStart(ctx context.Context, id int64) error {
	return s.SetPref(ctx, UnreadFromScope, strconv.FormatInt(id, 10), "")
}

// ReadConversation clears both the user's mark and the counter for an active read.
func (s *Store) ReadConversation(ctx context.Context, id int64) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = readConversation(ctx, tx, id); err != nil {
		return err
	}
	return tx.Commit()
}

func readConversation(ctx context.Context, tx *sql.Tx, id int64) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM most_pref WHERE scope = ? AND key = CAST(? AS TEXT)`, UnreadFromScope, id); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE most_conversation SET unread_count = 0 WHERE id = ?`, id)
	return err
}

// ReadConversationThrough applies a read acknowledgement from the user's other client. Incoming
// messages after upToMS stay unread, and a mark the user set in mux keeps the chat unread.
func (s *Store) ReadConversationThrough(ctx context.Context, id, upToMS int64) (bool, error) {
	res, err := s.DB.ExecContext(ctx, `WITH later AS (SELECT COUNT(*) AS n FROM most_item
			WHERE conversation_id = ? AND from_me = 0 AND kind = 'message' AND relation_type = '' AND ts > ?)
		UPDATE most_conversation SET unread_count = (SELECT n FROM later)
		WHERE id = ? AND unread_count > (SELECT n FROM later) AND NOT `+unreadStartExists, id, upToMS, id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}
