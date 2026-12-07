package store

import (
	"context"
	"database/sql"
	"errors"
)

type CalendarNotice struct {
	EventKey   string
	ProfileID  string
	Proof      string
	RecordedTS int64
	DispatchID int64
	GroupID    int64
	RoomID     int64
}

func (s *Store) RecordCalendarNoticeSave(ctx context.Context, n CalendarNotice) error {
	_, err := s.DB.ExecContext(ctx, `INSERT INTO most_calendar_notice (event_key, profile_id, proof, recorded_ts)
		VALUES (?, ?, ?, ?) ON CONFLICT(event_key) DO NOTHING`, n.EventKey, n.ProfileID, n.Proof, n.RecordedTS)
	if err != nil {
		return err
	}
	current, err := s.CalendarNoticeByKey(ctx, n.EventKey)
	if err != nil {
		return err
	}
	if current == nil || current.ProfileID != n.ProfileID || current.Proof != n.Proof {
		return errors.New("event save proof conflicts with the recorded event")
	}
	return nil
}

func (s *Store) CalendarNoticeByKey(ctx context.Context, key string) (*CalendarNotice, error) {
	return s.calendarNotice(ctx, `event_key = ?`, key)
}

func (s *Store) CalendarNoticeBySnapshot(ctx context.Context, snapshotID string) (*CalendarNotice, error) {
	return s.calendarNotice(ctx, `json_extract(proof, '$.snapshot_id') = ?`, snapshotID)
}

func (s *Store) CalendarNoticeByReview(ctx context.Context, reviewID string) (*CalendarNotice, error) {
	return s.calendarNotice(ctx, `review_id = ?`, reviewID)
}

func (s *Store) CalendarNoticeByDispatch(ctx context.Context, id int64) (*CalendarNotice, error) {
	return s.calendarNotice(ctx, `blast_id = ?`, id)
}

func (s *Store) calendarNotice(ctx context.Context, where string, arg any) (*CalendarNotice, error) {
	var n CalendarNotice
	err := s.DB.QueryRowContext(ctx, `SELECT event_key, profile_id, proof, recorded_ts,
		COALESCE(blast_id, 0), COALESCE(group_id, 0), COALESCE(room_id, 0)
		FROM most_calendar_notice WHERE `+where, arg).
		Scan(&n.EventKey, &n.ProfileID, &n.Proof, &n.RecordedTS, &n.DispatchID, &n.GroupID, &n.RoomID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &n, err
}

func (s *Store) CreateCalendarNoticeDispatch(ctx context.Context, n *CalendarNotice, reviewID, body string, recipients []*BroadcastRecipient) (int64, error) {
	return s.createBroadcast(ctx, body, recipients, 0, 0, reviewID, n, nil)
}

func (s *Store) RetryCalendarNoticeRecipient(ctx context.Context, dispatchID, recipientID int64) error {
	res, err := s.DB.ExecContext(ctx, `UPDATE most_blast_recipient AS r
		SET status = 'queued', error = '', item_native_id = '', sent_ts = NULL, updated_ts = ?
		WHERE r.blast_id = ? AND r.id = ?
		AND EXISTS (SELECT 1 FROM most_calendar_notice WHERE blast_id = r.blast_id)
		AND ((r.status = 'failed' AND r.item_native_id = '') OR (r.status = 'accepted' AND
			EXISTS (SELECT 1 FROM most_item WHERE native_id = r.item_native_id AND send_status = 'failed')))`,
		now(), dispatchID, recipientID)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return errors.New("only a definite Calendar notice failure can be retried")
	}
	return nil
}
