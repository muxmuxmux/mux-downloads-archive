package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// ScheduledSend is one send-later message (outbound.md, data-model.md).
type ScheduledSend struct {
	ID             int64  `json:"id"`
	ConversationID int64  `json:"conversation_id"`
	Text           string `json:"text"`
	ReplyTo        string `json:"reply_to,omitempty"`
	DueTS          int64  `json:"due_ts"`
	Status         string `json:"status"` // pending, sending, sent, sent_late, cancelled, failed
	Error          string `json:"error,omitempty"`
	ItemID         *int64 `json:"item_id,omitempty"`
	SentTS         *int64 `json:"sent_ts,omitempty"`
	CreatedTS      int64  `json:"created_ts"`
	UpdatedTS      int64  `json:"updated_ts"`
	// Original is the draft a translated message was translated from; empty when not translated.
	Original string `json:"original,omitempty"`
}

// ErrNotPending is returned when a scheduled message is no longer pending.
var ErrNotPending = errors.New("this message is no longer scheduled")

const interruptedSendMessage = "mux stopped while sending; check the conversation before sending it again"

const scheduledCols = `id, conversation_id, text, reply_to, due_ts, status, error, item_id, sent_ts, created_ts, updated_ts,
	COALESCE((SELECT o.original FROM most_scheduled_original o WHERE o.scheduled_id = most_scheduled_send.id), '')`

func scanScheduled(row interface{ Scan(...any) error }) (*ScheduledSend, error) {
	var s ScheduledSend
	var itemID, sentTS sql.NullInt64
	if err := row.Scan(&s.ID, &s.ConversationID, &s.Text, &s.ReplyTo, &s.DueTS, &s.Status, &s.Error, &itemID, &sentTS, &s.CreatedTS, &s.UpdatedTS, &s.Original); err != nil {
		return nil, err
	}
	if itemID.Valid {
		s.ItemID = &itemID.Int64
	}
	if sentTS.Valid {
		s.SentTS = &sentTS.Int64
	}
	if s.Error == "most stopped while sending; check the conversation before sending it again" {
		s.Error = interruptedSendMessage
	}
	return &s, nil
}

// AddScheduled queues a message for dueTS; original is the draft a translated text came from.
func (s *Store) AddScheduled(ctx context.Context, convID int64, text, replyTo, original string, dueTS int64) (*ScheduledSend, error) {
	ts := now()
	res, err := s.DB.ExecContext(ctx, `INSERT INTO most_scheduled_send (conversation_id, text, reply_to, due_ts, status, created_ts, updated_ts)
		VALUES (?, ?, ?, ?, 'pending', ?, ?)`, convID, text, replyTo, dueTS, ts, ts)
	if err != nil {
		return nil, err
	}
	id, _ := res.LastInsertId()
	if original != "" {
		if _, err = s.DB.ExecContext(ctx, `INSERT OR REPLACE INTO most_scheduled_original (scheduled_id, original) VALUES (?, ?)`, id, original); err != nil {
			return nil, err
		}
	}
	return s.GetScheduled(ctx, id)
}

func (s *Store) GetScheduled(ctx context.Context, id int64) (*ScheduledSend, error) {
	m, err := scanScheduled(s.DB.QueryRowContext(ctx, `SELECT `+scheduledCols+` FROM most_scheduled_send WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return m, err
}

// ListScheduled returns pending messages, soonest first, then the others changed since sinceTS,
// newest first.
func (s *Store) ListScheduled(ctx context.Context, sinceTS int64) ([]*ScheduledSend, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+scheduledCols+` FROM most_scheduled_send
		WHERE status IN ('pending', 'sending') OR updated_ts >= ?
		ORDER BY CASE WHEN status IN ('pending', 'sending') THEN 0 ELSE 1 END,
			CASE WHEN status IN ('pending', 'sending') THEN due_ts ELSE -updated_ts END`, sinceTS)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*ScheduledSend{}
	for rows.Next() {
		m, err := scanScheduled(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// PendingScheduledOf returns the pending and sending messages of the given conversations, soonest
// first: the pending bubbles of a chat (views.md "Pending scheduled messages").
func (s *Store) PendingScheduledOf(ctx context.Context, convIDs []int64) ([]*ScheduledSend, error) {
	out := []*ScheduledSend{}
	if len(convIDs) == 0 {
		return out, nil
	}
	args := make([]any, len(convIDs))
	marks := make([]string, len(convIDs))
	for i, id := range convIDs {
		args[i], marks[i] = id, "?"
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT `+scheduledCols+` FROM most_scheduled_send
		WHERE status IN ('pending', 'sending') AND conversation_id IN (`+strings.Join(marks, ",")+`)
		ORDER BY due_ts, id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		m, err := scanScheduled(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// PendingScheduledCounts counts the pending and sending messages per conversation, for the hub
// row's clock mark.
func (s *Store) PendingScheduledCounts(ctx context.Context) (map[int64]int, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT conversation_id, COUNT(*) FROM most_scheduled_send
		WHERE status IN ('pending', 'sending') GROUP BY conversation_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]int{}
	for rows.Next() {
		var id int64
		var n int
		if err = rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		out[id] = n
	}
	return out, rows.Err()
}

// UpdateScheduled changes a pending message's text and due time.
func (s *Store) UpdateScheduled(ctx context.Context, id int64, text string, dueTS int64) error {
	return s.pendingExec(ctx, `UPDATE most_scheduled_send SET text = ?, due_ts = ?, error = '', updated_ts = ? WHERE id = ? AND status = 'pending'`,
		text, dueTS, now(), id)
}

// CancelScheduled cancels a pending message.
func (s *Store) CancelScheduled(ctx context.Context, id int64) error {
	return s.pendingExec(ctx, `UPDATE most_scheduled_send SET status = 'cancelled', updated_ts = ? WHERE id = ? AND status = 'pending'`, now(), id)
}

func (s *Store) pendingExec(ctx context.Context, q string, args ...any) error {
	res, err := s.DB.ExecContext(ctx, q, args...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotPending
	}
	return nil
}

// ClaimDueScheduled marks every pending message due by nowTS as sending and returns them. A
// message is claimed once, so two wake-ups never send it twice.
//
// retries false leaves out messages waiting to be tried again after a failed send (pending with an
// error), so a run before their retry time does not try them early.
func (s *Store) ClaimDueScheduled(ctx context.Context, nowTS int64, retries bool) ([]*ScheduledSend, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := tx.QueryContext(ctx, `SELECT `+scheduledCols+` FROM most_scheduled_send WHERE status = 'pending' AND due_ts <= ? AND (? OR error = '') ORDER BY due_ts`, nowTS, retries)
	if err != nil {
		return nil, err
	}
	var out []*ScheduledSend
	for rows.Next() {
		m, err := scanScheduled(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, m)
	}
	rows.Close()
	ts := now()
	for _, m := range out {
		if _, err = tx.ExecContext(ctx, `UPDATE most_scheduled_send SET status = 'sending', updated_ts = ? WHERE id = ?`, ts, m.ID); err != nil {
			return nil, err
		}
		m.Status = "sending"
	}
	return out, tx.Commit()
}

// FinishScheduled records the outcome of a claimed message. status is sent, sent_late, failed, or
// pending to try again later.
func (s *Store) FinishScheduled(ctx context.Context, id int64, status, errText string, itemID *int64) error {
	ts := now()
	var sent any
	if status == "sent" || status == "sent_late" {
		sent = ts
	}
	_, err := s.DB.ExecContext(ctx, `UPDATE most_scheduled_send SET status = ?, error = ?, item_id = ?, sent_ts = ?, updated_ts = ? WHERE id = ?`,
		status, errText, itemID, sent, ts, id)
	return err
}

// FailStuckScheduled marks messages left "sending" by a crash as failed. They may or may not have
// gone out, and sending again could send twice, so the user decides.
func (s *Store) FailStuckScheduled(ctx context.Context) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE most_scheduled_send SET status = 'failed',
		error = ?, updated_ts = ?
		WHERE status = 'sending'`, interruptedSendMessage, now())
	return err
}

// NextScheduledDue returns the earliest pending due time, or 0.
func (s *Store) NextScheduledDue(ctx context.Context) (int64, error) {
	var due sql.NullInt64
	err := s.DB.QueryRowContext(ctx, `SELECT MIN(due_ts) FROM most_scheduled_send WHERE status = 'pending'`).Scan(&due)
	return due.Int64, err
}

// RescheduleScheduled sets a pending or failed message to go out at dueTS, clearing its error.
func (s *Store) RescheduleScheduled(ctx context.Context, id int64, dueTS int64) error {
	return s.pendingExec(ctx, `UPDATE most_scheduled_send SET status = 'pending', due_ts = ?, error = '', updated_ts = ?
		WHERE id = ? AND status IN ('pending', 'failed')`, dueTS, now(), id)
}
