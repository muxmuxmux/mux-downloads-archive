package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

const CalendarFeedNetwork = "calendarfeed"
const CalendarFeedState = "subscription"

type CalendarFeedEvent struct {
	ID, Series, Title string
	Start             int64
	Payload           json.RawMessage
}

// ReplaceCalendarFeed commits metadata, profile assignment and the complete event snapshot together.
func (s *Store) ReplaceCalendarFeed(ctx context.Context, id, name, profile string, state any, events []CalendarFeedEvent, at int64) error {
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err = tx.ExecContext(ctx, `INSERT INTO most_account (id,kind,network,remote_name,state,state_message,created_ts,updated_ts)
		VALUES (?,'calendar',?,?,'CONNECTED','Calendar subscription',?,?)
		ON CONFLICT (id) DO UPDATE SET remote_name=excluded.remote_name, updated_ts=excluded.updated_ts`,
		id, CalendarFeedNetwork, name, at, at); err != nil {
		return err
	}
	if profile != "" && profile != GlobalProfile && profile != EverythingProfile {
		if _, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO most_profile_member (profile_id, member_key, mode, added_ts) VALUES (?,?,?,?)`,
			profile, "acct:"+id, MemberInclude, at); err != nil {
			return err
		}
	}
	if err = putCalendarFeedState(ctx, tx, id, raw); err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, `SELECT id,native_id FROM most_item WHERE account_id=?`, id)
	if err != nil {
		return err
	}
	missing := map[string]int64{}
	for rows.Next() {
		var rowID int64
		var native string
		if err = rows.Scan(&rowID, &native); err != nil {
			rows.Close()
			return err
		}
		missing[native] = rowID
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return err
	}

	for _, e := range events {
		var conversation int64
		native := id + "/" + e.Series
		if err = tx.QueryRowContext(ctx, `INSERT INTO most_conversation(account_id,native_id,kind,thread_kind,title)
			VALUES (?,?,'event','standalone',?) ON CONFLICT(native_id) DO UPDATE SET title=excluded.title RETURNING id`,
			id, native, e.Title).Scan(&conversation); err != nil {
			return err
		}
		native = id + "/" + e.ID
		if _, err = tx.ExecContext(ctx, `INSERT INTO most_item(account_id,conversation_id,kind,native_id,ts,summary,payload)
			VALUES (?,?,'event',?,?,?,?) ON CONFLICT(native_id) DO UPDATE SET
			ts=excluded.ts, summary=excluded.summary, payload=excluded.payload
			WHERE ts<>excluded.ts OR summary<>excluded.summary OR payload<>excluded.payload`,
			id, conversation, native, e.Start, "📅 "+e.Title, string(e.Payload)); err != nil {
			return err
		}
		delete(missing, native)
	}
	for _, item := range missing {
		if _, err = tx.ExecContext(ctx, `DELETE FROM most_item WHERE id=?`, item); err != nil {
			return err
		}
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM most_conversation WHERE account_id=? AND NOT EXISTS
		(SELECT 1 FROM most_item it WHERE it.conversation_id=most_conversation.id)`, id); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE most_conversation SET last_activity_ts=COALESCE(
		(SELECT MAX(it.ts) FROM most_item it WHERE it.conversation_id=most_conversation.id
		 AND `+eventSurface+`<=?),0) WHERE account_id=?`, at, id); err != nil {
		return err
	}
	return tx.Commit()
}

func putCalendarFeedState(ctx context.Context, tx interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, id string, raw []byte) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO most_source_state(account_id,key,value) VALUES (?,?,?)
		ON CONFLICT(account_id,key) DO UPDATE SET value=excluded.value`, id, CalendarFeedState, string(raw))
	return err
}

func (s *Store) UpdateCalendarFeed(ctx context.Context, id, name, color string, state any) error {
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `UPDATE most_account SET remote_name=?,updated_ts=? WHERE id=? AND network=?`,
		name, now(), id, CalendarFeedNetwork)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return errors.New("calendar subscription is unavailable")
	}
	if err = putCalendarFeedState(ctx, tx, id, raw); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE most_item SET payload=json_set(payload,'$.calendar',?,'$.color',?) WHERE account_id=?`, name, color, id); err != nil {
		return err
	}
	return tx.Commit()
}
