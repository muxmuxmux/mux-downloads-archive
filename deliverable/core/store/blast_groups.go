package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

type BlastGroup struct {
	ID         int64
	Name       string
	Revision   int64
	CreatedTS  int64
	SeenItemID int64
	ProfileID  string
	Members    []BlastMember
}

type BlastMember struct {
	ThreadKey       string
	ConversationKey string
}

type BlastTemplate struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	Body string `json:"body"`
}

func (s *Store) BlastGroups(ctx context.Context, id int64) ([]*BlastGroup, error) {
	q := `SELECT g.id, g.name, g.revision, g.created_ts, g.seen_item_id, COALESCE(scope.profile_id, ''), m.thread_key, m.conversation_key
		FROM most_blast_group g LEFT JOIN most_blast_member m ON m.group_id = g.id
		LEFT JOIN most_blast_group_scope scope ON scope.group_id = g.id`
	var args []any
	if id != 0 {
		q += ` WHERE g.id = ?`
		args = append(args, id)
	}
	rows, err := s.DB.QueryContext(ctx, q+` ORDER BY g.id, m.position`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*BlastGroup{}
	var group *BlastGroup
	for rows.Next() {
		var row BlastGroup
		var key, channel sql.NullString
		if err = rows.Scan(&row.ID, &row.Name, &row.Revision, &row.CreatedTS, &row.SeenItemID, &row.ProfileID, &key, &channel); err != nil {
			return nil, err
		}
		if group == nil || group.ID != row.ID {
			group = &row
			out = append(out, group)
		}
		if key.Valid {
			group.Members = append(group.Members, BlastMember{ThreadKey: key.String, ConversationKey: channel.String})
		}
	}
	return out, rows.Err()
}

func (s *Store) SaveBlastGroup(ctx context.Context, id, revision int64, name string, members []BlastMember) (int64, error) {
	return s.SaveBlastGroupInProfile(ctx, id, revision, name, "", members)
}

func (s *Store) SaveBlastGroupInProfile(ctx context.Context, id, revision int64, name, profileID string, members []BlastMember) (int64, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	if id == 0 {
		res, err := tx.ExecContext(ctx, `INSERT INTO most_blast_group (name, created_ts) VALUES (?, ?)`, name, now())
		if err != nil {
			return 0, err
		}
		id, err = res.LastInsertId()
		if err != nil {
			return 0, err
		}
		if profileID != "" {
			if _, err = tx.ExecContext(ctx, `INSERT INTO most_blast_group_scope (group_id, profile_id) VALUES (?, ?)`, id, profileID); err != nil {
				return 0, err
			}
		}
	} else {
		res, err := tx.ExecContext(ctx, `UPDATE most_blast_group SET name = ?, revision = revision + 1 WHERE id = ? AND revision = ?`, name, id, revision)
		if err != nil {
			return 0, err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return 0, errors.New("the Blast changed; reopen it before saving")
		}
		if _, err = tx.ExecContext(ctx, `DELETE FROM most_blast_member WHERE group_id = ?`, id); err != nil {
			return 0, err
		}
	}
	for i, m := range members {
		if _, err = tx.ExecContext(ctx, `INSERT INTO most_blast_member (group_id, position, thread_key, conversation_key) VALUES (?, ?, ?, ?)`,
			id, i, m.ThreadKey, m.ConversationKey); err != nil {
			return 0, err
		}
	}
	return id, tx.Commit()
}

func (s *Store) BlastMemberThread(ctx context.Context, key string) (string, error) {
	return s.resolver().resolve(ctx, key)
}

func (s *Store) BlastMemberConversation(ctx context.Context, key string) (int64, error) {
	if key == "" {
		return 0, nil
	}
	id, _, err := s.ConversationIDByNativeID(ctx, strings.TrimPrefix(key, "conv:"))
	return id, err
}

func (s *Store) ConfirmedBlastReview(ctx context.Context, groupID int64, reviewID string) (int64, error) {
	var id int64
	err := s.DB.QueryRowContext(ctx, `SELECT blast_id FROM most_blast_saved_send WHERE group_id = ? AND review_id = ?`, groupID, reviewID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return id, err
}

type BlastDispatch struct {
	ID           int64
	CreatedTS    int64
	BodyTemplate string
}

func (s *Store) BlastLastDispatch(ctx context.Context, groupID int64) (*BlastDispatch, error) {
	var d BlastDispatch
	err := s.DB.QueryRowContext(ctx, `SELECT b.id, b.created_ts, b.body_template
		FROM most_blast_saved_send bs JOIN most_blast b ON b.id = bs.blast_id
		WHERE bs.group_id = ? ORDER BY b.id DESC LIMIT 1`, groupID).Scan(&d.ID, &d.CreatedTS, &d.BodyTemplate)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &d, err
}

func (s *Store) BlastDispatches(ctx context.Context, groupID int64) ([]BlastDispatch, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT b.id, b.created_ts, b.body_template FROM most_blast_saved_send bs
		JOIN most_blast b ON b.id = bs.blast_id WHERE bs.group_id = ?
		AND EXISTS (SELECT 1 FROM most_blast_recipient r WHERE r.blast_id = b.id AND r.status <> 'discarded')
		ORDER BY b.id`, groupID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []BlastDispatch
	for rows.Next() {
		var d BlastDispatch
		if err = rows.Scan(&d.ID, &d.CreatedTS, &d.BodyTemplate); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// BlastNetworks includes the routes of saved sends, even after the audience changes.
func (s *Store) BlastNetworks(ctx context.Context, groupID int64) ([]string, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT DISTINCT r.network FROM most_blast_saved_send b
		JOIN most_blast_recipient r ON r.blast_id = b.blast_id
		WHERE b.group_id = ? AND r.status <> 'discarded' AND r.network <> '' ORDER BY r.network`, groupID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	networks := []string{}
	for rows.Next() {
		var network string
		if err := rows.Scan(&network); err != nil {
			return nil, err
		}
		networks = append(networks, network)
	}
	return networks, rows.Err()
}

func (s *Store) MarkBlastRead(ctx context.Context, groupID int64) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE most_blast_group SET seen_item_id = COALESCE((SELECT MAX(id) FROM most_item), 0) WHERE id = ?`, groupID)
	return err
}

func (s *Store) BlastTemplates(ctx context.Context) ([]BlastTemplate, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id, name, body FROM most_blast_template ORDER BY name COLLATE NOCASE, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []BlastTemplate{}
	for rows.Next() {
		var t BlastTemplate
		if err = rows.Scan(&t.ID, &t.Name, &t.Body); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) SaveBlastTemplate(ctx context.Context, t BlastTemplate) (BlastTemplate, error) {
	var err error
	if t.ID == 0 {
		err = s.DB.QueryRowContext(ctx, `INSERT INTO most_blast_template (name, body) VALUES (?, ?) RETURNING id`, t.Name, t.Body).Scan(&t.ID)
	} else {
		err = s.DB.QueryRowContext(ctx, `UPDATE most_blast_template SET name = ?, body = ? WHERE id = ? RETURNING id`, t.Name, t.Body, t.ID).Scan(&t.ID)
	}
	return t, err
}

func (s *Store) DeleteBlastTemplate(ctx context.Context, id int64) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM most_blast_template WHERE id = ?`, id)
	return err
}

type blastRecipientContextKey struct{}

func WithBlastRecipient(ctx context.Context, recipientID int64) context.Context {
	return context.WithValue(ctx, blastRecipientContextKey{}, recipientID)
}

func BlastRecipientInContext(ctx context.Context) int64 {
	id, _ := ctx.Value(blastRecipientContextKey{}).(int64)
	return id
}

// bindBlastAttempt records the source item before submission to the connector, in the same transaction.
// A deferred person chat can only bind to its original room after the first attempt. Email can use
// a new provisional thread for another attempt at the same reviewed address.
func bindBlastAttempt(ctx context.Context, tx *sql.Tx, recipientID int64, item *Item) error {
	if !item.FromMe || item.SendStatus != "pending" {
		return errors.New("the Blast attempt needs an outgoing pending item")
	}
	res, err := tx.ExecContext(ctx, `UPDATE most_blast_recipient
		SET item_native_id = ?, sent_ts = ?, updated_ts = MAX(updated_ts + 1, ?), conversation_id = ?
		WHERE id = ? AND status = 'sending' AND item_native_id = ''
		AND EXISTS (SELECT 1 FROM most_blast_route r JOIN most_conversation c
			ON c.id = ? AND c.account_id = r.account_id
			LEFT JOIN most_blast_route_scope scope ON scope.recipient_id = r.recipient_id
			LEFT JOIN most_person_multi_send pm ON pm.blast_id = most_blast_recipient.blast_id
			WHERE r.recipient_id = ? AND r.account_id = ?
			AND (most_blast_recipient.conversation_id = c.id OR scope.address_route <> '')
			AND (pm.blast_id IS NULL OR most_blast_recipient.network NOT IN ('kdeconnect', 'localsend') OR (
				c.thread_kind = 'person' AND c.thread_person_id = pm.person_id
				AND c.native_id = r.conversation_native_id
				AND EXISTS (
					SELECT 1 FROM most_conversation_identity ci
					JOIN most_person_identity pi ON pi.identity_id = ci.identity_id AND pi.person_id = pm.person_id
					WHERE ci.conversation_id = c.id AND ci.identity_id = CAST(most_blast_recipient.thread_key AS INTEGER)
				)
				AND NOT EXISTS (SELECT 1 FROM most_request_chat request WHERE request.conversation_id = c.id)
			))
			AND (pm.blast_id IS NULL OR COALESCE(scope.address_route, '') = '' OR (
				(most_blast_recipient.conversation_id IN (0, c.id) OR r.email_address <> '')
				AND most_blast_recipient.person_id = pm.person_id
				AND scope.profile_id = pm.profile_id AND c.thread_kind = 'person' AND c.thread_person_id = pm.person_id
				AND c.kind = CASE WHEN r.email_address <> '' THEN 'email_thread' ELSE 'dm' END
				AND EXISTS (SELECT 1 FROM most_account account WHERE account.id = c.account_id AND account.network = most_blast_recipient.network)
				AND NOT EXISTS (SELECT 1 FROM most_request_chat request WHERE request.conversation_id = c.id)
			)))`,
		item.NativeID, now(), now(), item.ConversationID, recipientID, item.ConversationID, recipientID, item.AccountID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return errors.New("the Blast source route changed before submission")
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO most_blast_attempt (item_native_id, recipient_id, started_ts) VALUES (?, ?, ?)`, item.NativeID, recipientID, now())
	return err
}

func (s *Store) FinishSavedRecipient(ctx context.Context, recipientID int64, sendErr error) error {
	status, msg := "accepted", ""
	if sendErr != nil {
		status, msg = "failed", sendErr.Error()
	}
	_, err := s.DB.ExecContext(ctx, `UPDATE most_blast_recipient SET
		status = CASE WHEN item_native_id <> '' THEN 'accepted' WHEN ? = 'accepted' THEN 'uncertain' ELSE ? END,
		error = ?, updated_ts = MAX(updated_ts + 1, ?) WHERE id = ? AND status = 'sending'`, status, status, msg, now(), recipientID)
	return err
}

// RetrySavedBlast only queues recipients with a conclusive pre-submission or connector failure.
func (s *Store) RetrySavedBlast(ctx context.Context, groupID, broadcastID int64) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE most_blast_recipient AS r
		SET status = 'queued', error = '', item_native_id = '', updated_ts = ?
		WHERE r.blast_id = ? AND EXISTS (SELECT 1 FROM most_blast_saved_send WHERE blast_id = r.blast_id AND group_id = ?)
		AND ((r.status = 'failed' AND r.item_native_id = '') OR (r.status = 'accepted' AND
			EXISTS (SELECT 1 FROM most_item it WHERE it.native_id = r.item_native_id AND it.send_status = 'failed')))`,
		now(), broadcastID, groupID)
	return err
}

func (s *Store) BlastHasMessages(ctx context.Context, conversationID int64) (bool, error) {
	var ok bool
	err := s.DB.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM most_item
		WHERE conversation_id = ? AND relation_type = '' AND kind IN ('message', 'email')
		AND send_status NOT IN ('failed', 'pending', 'uncertain'))`, conversationID).Scan(&ok)
	return ok, err
}

func (s *Store) MarkSavedRecipientWaiting(ctx context.Context, recipientID int64) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE most_blast_recipient SET status = 'waiting', error = '', updated_ts = MAX(updated_ts + 1, ?)
		WHERE id = ? AND status IN ('queued', 'waiting') AND NOT (status = 'waiting' AND error = '')`, now(), recipientID)
	return err
}

// MarkRecipientCheckWaiting shows a pending reviewed recipient as waiting for a short, user-facing reason
// while its readiness check is retried (outbound.md "Sending, status and retry").
func (s *Store) MarkRecipientCheckWaiting(ctx context.Context, recipientID int64, reason string) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE most_blast_recipient SET status = 'waiting', error = ?, updated_ts = MAX(updated_ts + 1, ?)
		WHERE id = ? AND status IN ('queued', 'waiting') AND NOT (status = 'waiting' AND error = ?)`, reason, now(), recipientID, reason)
	return err
}

// MarkRecipientNeedsAttention parks a reviewed recipient whose readiness check kept failing. Nothing
// was handed to a provider; the user can retry the check or cancel the recipient.
func (s *Store) MarkRecipientNeedsAttention(ctx context.Context, recipientID int64, reason string) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE most_blast_recipient SET status = 'attention', error = ?, updated_ts = MAX(updated_ts + 1, ?)
		WHERE id = ? AND status IN ('queued', 'waiting')`, reason, now(), recipientID)
	return err
}

// RecheckRecipient queues a recipient that needs attention for a fresh readiness check.
func (s *Store) RecheckRecipient(ctx context.Context, broadcastID, recipientID int64) error {
	return s.leaveAttention(ctx, broadcastID, recipientID, "queued")
}

// CancelAttentionRecipient stops a recipient that needs attention.
func (s *Store) CancelAttentionRecipient(ctx context.Context, broadcastID, recipientID int64) error {
	return s.leaveAttention(ctx, broadcastID, recipientID, "cancelled")
}

func (s *Store) leaveAttention(ctx context.Context, broadcastID, recipientID int64, status string) error {
	res, err := s.DB.ExecContext(ctx, `UPDATE most_blast_recipient SET status = ?, error = '', updated_ts = MAX(updated_ts + 1, ?)
		WHERE blast_id = ? AND id = ? AND status = 'attention' AND item_native_id = ''`, status, now(), broadcastID, recipientID)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return errors.New("this route no longer needs attention")
	}
	// Retry starts the checks from the beginning.
	return s.ClearBlastCheck(ctx, recipientID)
}

func (s *Store) IsBlastAttempt(ctx context.Context, nativeID string) bool {
	var matches bool
	_ = s.DB.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM most_blast_attempt WHERE item_native_id = ?)`, nativeID).Scan(&matches)
	return matches
}
