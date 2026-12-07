package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// Broadcasts (outbound.md "Broadcasts"): one row per broadcast and one per recipient, in review
// order. The queue lives in most_blast_recipient so it survives restarts. The tables keep the
// feature's earlier name, "blast", so existing databases need no migration.

// BroadcastRecipient is one recipient of a broadcast.
type BroadcastRecipient struct {
	ID             int64  `json:"id"`
	BroadcastID    int64  `json:"broadcast_id"`
	Position       int    `json:"position"`
	ThreadKey      string `json:"-"`
	PersonID       *int64 `json:"person_id,omitempty"`
	ConversationID int64  `json:"conversation_id"`
	Network        string `json:"network"`
	Name           string `json:"name"`
	Text           string `json:"text"`
	Status         string `json:"status"`
	Error          string `json:"error,omitempty"`
	ItemNativeID   string `json:"item_native_id,omitempty"`
	Attempts       int    `json:"attempts"`
	SentTS         int64  `json:"sent_ts,omitempty"`
	// ItemStatus is the sent item's own status as the network reported it (sent, failed, …).
	ItemStatus                 string `json:"item_status,omitempty"`
	ItemError                  string `json:"item_error,omitempty"`
	PersonMultiSend            bool   `json:"-"`
	CalendarNotice             bool   `json:"-"`
	BlastGroupID               int64  `json:"-"`
	FrozenAccountID            string `json:"-"`
	FrozenConversationNativeID string `json:"-"`
	EmailAddress               string `json:"-"`
	EmailAnchorID              int64  `json:"-"`
	AddressRoute               string `json:"-"`
	ProfileID                  string `json:"-"`
}

// Reviewed reports whether the lane has a frozen route and records provider evidence.
func (r *BroadcastRecipient) Reviewed() bool {
	return r.BlastGroupID != 0 || r.CalendarNotice || r.PersonMultiSend
}

// Failed reports whether the recipient's send failed, either at the send or later on the network.
func (r *BroadcastRecipient) Failed() bool {
	return r.Status == "failed" || (r.Status == "sent" && r.ItemStatus == "failed")
}

// Broadcast is one broadcast with its recipients' counts.
type Broadcast struct {
	BlastGroupID int64  `json:"blast_group_id,omitempty"`
	ID           int64  `json:"id"`
	BodyTemplate string `json:"body_template"`
	CreatedTS    int64  `json:"created_ts"`
	Status       string `json:"status"`
	Total        int    `json:"total"`
	Queued       int    `json:"queued"`
	Sent         int    `json:"sent"`
	Uncertain    int    `json:"uncertain,omitempty"`
	Failed       int    `json:"failed"`
	Cancelled    int    `json:"cancelled"`
	// Attention counts recipients whose route check stalled; they wait for Retry or Cancel.
	Attention  int                   `json:"attention,omitempty"`
	Recipients []*BroadcastRecipient `json:"recipients,omitempty"`
}

// CreateBroadcast stores a confirmed broadcast with every recipient queued.
func (s *Store) CreateBroadcast(ctx context.Context, body string, recipients []*BroadcastRecipient) (int64, error) {
	return s.createBroadcast(ctx, body, recipients, 0, 0, "", nil, nil)
}

func (s *Store) CreateSavedBlast(ctx context.Context, body string, recipients []*BroadcastRecipient, groupID, revision int64, reviewID string) (int64, error) {
	return s.createBroadcast(ctx, body, recipients, groupID, revision, reviewID, nil, nil)
}

func (s *Store) createBroadcast(ctx context.Context, body string, recipients []*BroadcastRecipient, groupID, revision int64, reviewID string, notice *CalendarNotice, multi *PersonMultiSendOwner) (int64, error) {
	if len(recipients) == 0 {
		return 0, errors.New("a broadcast needs at least one recipient")
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	if groupID != 0 {
		var currentRevision int64
		if err = tx.QueryRowContext(ctx, `SELECT revision FROM most_blast_group WHERE id = ?`, groupID).Scan(&currentRevision); err != nil {
			return 0, err
		}
		if currentRevision != revision {
			return 0, errors.New("the Blast changed; preview the messages again")
		}
	}
	ts := now()
	res, err := tx.ExecContext(ctx, `INSERT INTO most_blast (body_template, created_ts, confirmed_ts, status) VALUES (?, ?, ?, 'sending')`, body, ts, ts)
	if err != nil {
		return 0, err
	}
	id, _ := res.LastInsertId()
	if groupID != 0 {
		if _, err = tx.ExecContext(ctx, `INSERT INTO most_blast_saved_send (blast_id, group_id, review_id) VALUES (?, ?, ?)`, id, groupID, reviewID); err != nil {
			return 0, err
		}
	}
	if notice != nil {
		result, err := tx.ExecContext(ctx, `UPDATE most_calendar_notice
			SET blast_id = ?, review_id = ?, group_id = ?, room_id = ?
			WHERE event_key = ? AND profile_id = ? AND blast_id IS NULL`,
			id, reviewID, notice.GroupID, notice.RoomID, notice.EventKey, notice.ProfileID)
		if err != nil {
			return 0, err
		}
		if updated, err := result.RowsAffected(); err != nil || updated != 1 {
			return 0, errors.New("this Calendar event already has a dispatch or its save is unavailable")
		}
	}

	if multi != nil {
		if _, err = tx.ExecContext(ctx, `INSERT INTO most_person_multi_send
			(blast_id, person_id, profile_id, review_id) VALUES (?, ?, ?, ?)`,
			id, multi.PersonID, multi.ProfileID, reviewID); err != nil {
			return 0, err
		}
	}

	if multi != nil && multi.Payload != nil {
		meta, err := json.Marshal(multi.Payload.Attachment)
		if err != nil {
			return 0, err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO most_person_multi_payload
			(blast_id, request_hash, subject, attachment, attachment_bytes) VALUES (?, ?, ?, ?, ?)`,
			id, multi.Payload.RequestHash, multi.Payload.Subject, string(meta), multi.Payload.Bytes); err != nil {
			return 0, err
		}
	}

	for i, r := range recipients {
		var person any
		if r.PersonID != nil {
			person = *r.PersonID
		}
		if res, err = tx.ExecContext(ctx, `
			INSERT INTO most_blast_recipient (blast_id, position, thread_key, person_id, conversation_id, network, name, text, status, updated_ts)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, 'queued', ?)`,
			id, i, r.ThreadKey, person, r.ConversationID, r.Network, r.Name, r.Text, ts); err != nil {
			return 0, err
		}
		if groupID != 0 || notice != nil || multi != nil {
			recipientID, err := res.LastInsertId()
			if err != nil {
				return 0, err
			}
			if _, err = tx.ExecContext(ctx, `INSERT INTO most_blast_route
				(recipient_id, account_id, conversation_native_id, email_address, email_anchor_id) VALUES (?, ?, ?, ?, ?)`,
				recipientID, r.FrozenAccountID, r.FrozenConversationNativeID, r.EmailAddress, r.EmailAnchorID); err != nil {
				return 0, err
			}
			if r.AddressRoute != "" || r.ProfileID != "" {
				if _, err = tx.ExecContext(ctx, `INSERT INTO most_blast_route_scope (recipient_id, address_route, profile_id) VALUES (?, ?, ?)`,
					recipientID, r.AddressRoute, r.ProfileID); err != nil {
					return 0, err
				}
			}
		}
	}
	return id, tx.Commit()
}

const recipientCols = `r.id, r.blast_id, r.position, r.thread_key, r.person_id, r.conversation_id, r.network, r.name, r.text,
	r.status, r.error, r.item_native_id, r.attempts, COALESCE(r.sent_ts, 0), COALESCE(it.send_status, ''), COALESCE(it.send_error, ''),
	COALESCE(bs.group_id, 0), COALESCE(br.account_id, ''), COALESCE(br.conversation_native_id, ''), COALESCE(br.email_address, ''), COALESCE(br.email_anchor_id, 0), cn.blast_id IS NOT NULL, pm.blast_id IS NOT NULL,
	COALESCE(scope.address_route, ''), COALESCE(scope.profile_id, '')`

const recipientFrom = ` FROM most_blast_recipient r LEFT JOIN most_item it ON r.item_native_id <> '' AND it.native_id = r.item_native_id
	LEFT JOIN most_blast_saved_send bs ON bs.blast_id = r.blast_id
	LEFT JOIN most_blast_route br ON br.recipient_id = r.id
	LEFT JOIN most_blast_route_scope scope ON scope.recipient_id = r.id
	LEFT JOIN most_calendar_notice cn ON cn.blast_id = r.blast_id
	LEFT JOIN most_person_multi_send pm ON pm.blast_id = r.blast_id `

func scanRecipient(row interface{ Scan(...any) error }) (*BroadcastRecipient, error) {
	var r BroadcastRecipient
	var person sql.NullInt64
	err := row.Scan(&r.ID, &r.BroadcastID, &r.Position, &r.ThreadKey, &person, &r.ConversationID, &r.Network, &r.Name, &r.Text,
		&r.Status, &r.Error, &r.ItemNativeID, &r.Attempts, &r.SentTS, &r.ItemStatus, &r.ItemError,
		&r.BlastGroupID, &r.FrozenAccountID, &r.FrozenConversationNativeID, &r.EmailAddress, &r.EmailAnchorID, &r.CalendarNotice, &r.PersonMultiSend, &r.AddressRoute, &r.ProfileID)
	if person.Valid {
		r.PersonID = &person.Int64
	}
	if r.Reviewed() && r.ItemNativeID != "" {
		switch r.ItemStatus {
		case "sent", "delivered", "read":
			r.Status, r.Error = "sent", ""
		case "failed":
			r.Status, r.Error = "failed", r.ItemError
		case "uncertain", "":
			r.Status = "uncertain"
		default:
			if r.Status == "accepted" && now()-r.SentTS > (15*time.Minute).Milliseconds() {
				r.Status, r.Error = "uncertain", "The provider has not confirmed this send"
			}
		}
	}
	return &r, err
}

func (s *Store) queryRecipients(ctx context.Context, where string, args ...any) ([]*BroadcastRecipient, error) {
	rows, err := s.queryer().QueryContext(ctx, `SELECT `+recipientCols+recipientFrom+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*BroadcastRecipient
	for rows.Next() {
		r, err := scanRecipient(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func countRecipients(b *Broadcast, rs []*BroadcastRecipient) {
	b.Total = len(rs)
	for _, r := range rs {
		switch {
		case r.Failed():
			b.Failed++
		case r.Status == "sent":
			b.Sent++
		case r.Status == "uncertain":
			b.Uncertain++
		case r.Status == "cancelled":
			b.Cancelled++
		case r.Status == "attention":
			b.Attention++
		default:
			b.Queued++
		}
	}
	if b.Queued == 0 && b.Attention == 0 {
		b.Status = "done"
	}
}

// GetBroadcast returns a broadcast with its recipients in review order, or nil.
func (s *Store) GetBroadcast(ctx context.Context, id int64) (*Broadcast, error) {
	var b Broadcast
	err := s.queryer().QueryRowContext(ctx, `SELECT b.id, b.body_template, b.created_ts, b.status, COALESCE(bs.group_id, 0)
		FROM most_blast b LEFT JOIN most_blast_saved_send bs ON bs.blast_id = b.id WHERE b.id = ?`, id).
		Scan(&b.ID, &b.BodyTemplate, &b.CreatedTS, &b.Status, &b.BlastGroupID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	if b.Recipients, err = s.queryRecipients(ctx, `WHERE r.blast_id = ? AND r.status <> 'discarded' ORDER BY r.position`, id); err != nil {
		return nil, err
	}
	countRecipients(&b, b.Recipients)
	return &b, nil
}

// ListBroadcasts returns every broadcast, newest first, with counts but without recipients.
func (s *Store) ListBroadcasts(ctx context.Context) ([]*Broadcast, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id FROM most_blast WHERE id NOT IN (SELECT blast_id FROM most_blast_saved_send)
		AND id NOT IN (SELECT blast_id FROM most_calendar_notice WHERE blast_id IS NOT NULL)
		AND id NOT IN (SELECT blast_id FROM most_person_multi_send) ORDER BY created_ts DESC, id DESC`)
	if err != nil {
		return nil, err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return nil, err
	}
	out := []*Broadcast{}
	for _, id := range ids {
		b, err := s.GetBroadcast(ctx, id)
		if err != nil {
			return nil, err
		}
		if b != nil {
			b.Recipients = nil
			out = append(out, b)
		}
	}
	return out, nil
}

// QueuedRecipients lists every queued recipient, oldest broadcast first, in review order.
func (s *Store) QueuedRecipients(ctx context.Context) ([]*BroadcastRecipient, error) {
	return s.queryRecipients(ctx, `WHERE r.status IN ('queued', 'waiting') ORDER BY r.blast_id, r.position`)
}

// MarkRecipientSending records that a send is starting. It reports false when the recipient is no
// longer queued (stopped meanwhile), so it is not sent.
func (s *Store) MarkRecipientSending(ctx context.Context, id int64) (bool, error) {
	res, err := s.DB.ExecContext(ctx, `UPDATE most_blast_recipient SET status = 'sending', attempts = attempts + 1, error = '', updated_ts = MAX(updated_ts + 1, ?)
		WHERE id = ? AND status IN ('queued', 'waiting')`, now(), id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// FinishRecipient records a send's outcome: sent with its item, or failed with the error.
func (s *Store) FinishRecipient(ctx context.Context, id int64, itemNativeID string, sendErr error) error {
	ts := now()
	if sendErr != nil {
		_, err := s.DB.ExecContext(ctx, `UPDATE most_blast_recipient SET status = 'failed', error = ?, item_native_id = ?, updated_ts = ? WHERE id = ?`,
			sendErr.Error(), itemNativeID, ts, id)
		return err
	}
	_, err := s.DB.ExecContext(ctx, `UPDATE most_blast_recipient SET status = 'sent', error = '', item_native_id = ?, sent_ts = ?, updated_ts = ? WHERE id = ?`,
		itemNativeID, ts, ts, id)
	return err
}

// FailRecipient marks a queued recipient failed without sending (its chat is gone).
func (s *Store) FailRecipient(ctx context.Context, id int64, msg string) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE most_blast_recipient SET status = 'failed', error = ?, updated_ts = MAX(updated_ts + 1, ?) WHERE id = ? AND status IN ('queued', 'waiting')`, msg, now(), id)
	return err
}

// InterruptedSendError is the error of a send that was in progress when the core stopped.
const InterruptedSendError = "interrupted; check the chat before retrying"

// RecoverInterruptedSends marks sends left in progress by a stop as failed, never as queued, so a
// restart cannot send a duplicate (outbound.md).
func (s *Store) RecoverInterruptedSends(ctx context.Context) (int64, error) {
	res, err := s.DB.ExecContext(ctx, `UPDATE most_blast_recipient SET status = CASE
			WHEN id NOT IN (SELECT recipient_id FROM most_blast_route) THEN 'failed'
			WHEN item_native_id <> '' THEN 'accepted'
			ELSE 'uncertain' END, error = ?, updated_ts = MAX(updated_ts + 1, ?) WHERE status = 'sending'`,
		InterruptedSendError, now())
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// RetryFailed puts only the broadcast's failed recipients back in the queue.
func (s *Store) RetryFailed(ctx context.Context, broadcastID int64) (int, error) {
	rs, err := s.queryRecipients(ctx, `WHERE r.blast_id = ?`, broadcastID)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, r := range rs {
		if r.Reviewed() || !r.Failed() {
			continue
		}
		if _, err = s.DB.ExecContext(ctx, `UPDATE most_blast_recipient SET status = 'queued', error = '', item_native_id = '', sent_ts = NULL, updated_ts = ? WHERE id = ?`,
			now(), r.ID); err != nil {
			return n, err
		}
		n++
	}
	if n > 0 {
		_, err = s.DB.ExecContext(ctx, `UPDATE most_blast SET status = 'sending' WHERE id = ?`, broadcastID)
	}
	return n, err
}

// StopBroadcast cancels every recipient still queued.
func (s *Store) StopBroadcast(ctx context.Context, broadcastID int64) (int64, error) {
	res, err := s.DB.ExecContext(ctx, `UPDATE most_blast_recipient SET status = 'cancelled', updated_ts = ? WHERE blast_id = ? AND status = 'queued' AND blast_id NOT IN (SELECT blast_id FROM most_blast_saved_send)
		AND blast_id NOT IN (SELECT blast_id FROM most_calendar_notice WHERE blast_id IS NOT NULL)
		AND blast_id NOT IN (SELECT blast_id FROM most_person_multi_send)`, now(), broadcastID)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// BroadcastSendsSince counts broadcast sends on a network since ts, for the hourly cap.
func (s *Store) BroadcastSendsSince(ctx context.Context, network string, ts int64) (int, int64, error) {
	var n int
	var oldest sql.NullInt64
	err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*), MIN(ts) FROM (
		SELECT sent_ts AS ts FROM most_blast_recipient r WHERE network = ?1 AND sent_ts >= ?2
			AND NOT EXISTS (SELECT 1 FROM most_blast_route WHERE recipient_id = r.id)
		UNION ALL
		SELECT a.started_ts FROM most_blast_attempt a JOIN most_blast_recipient r ON r.id = a.recipient_id
			WHERE r.network = ?1 AND a.started_ts >= ?2
	)`, network, ts).Scan(&n, &oldest)
	return n, oldest.Int64, err
}

// LastBroadcastSend returns the time of the latest broadcast send on a network, or 0.
func (s *Store) LastBroadcastSend(ctx context.Context, network string) (int64, error) {
	var ts sql.NullInt64
	err := s.DB.QueryRowContext(ctx, `SELECT MAX(ts) FROM (
		SELECT sent_ts AS ts FROM most_blast_recipient WHERE network = ?1
		UNION ALL
		SELECT a.started_ts FROM most_blast_attempt a JOIN most_blast_recipient r ON r.id = a.recipient_id WHERE r.network = ?1
	)`, network).Scan(&ts)
	return ts.Int64, err
}

// MessageCount counts a conversation's messages (not edits or reactions), for the rule that a broadcast
// only goes to conversations that already hold a message.
func (s *Store) MessageCount(ctx context.Context, convID int64) (int, error) {
	var n int
	err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM (SELECT 1 FROM most_item WHERE conversation_id = ? AND relation_type = '' LIMIT 1)`, convID).Scan(&n)
	return n, err
}
