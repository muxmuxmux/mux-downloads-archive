package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"most/core/calendarinvite"
)

type CalendarInvite struct {
	ItemID        int64
	AccountID     string
	Attendee      string
	Authoritative bool
	Event         calendarinvite.Event
}

func (s *Store) PutCalendarInvites(ctx context.Context, item *Item, invites []CalendarInvite) error {
	if len(invites) == 0 || item.Redacted || item.FromMe || item.Kind != "email" {
		return nil
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, invite := range invites {
		e := invite.Event
		data, err := json.Marshal(e)
		if err != nil {
			return err
		}
		written, err := tx.ExecContext(ctx, `
INSERT INTO most_calendar_invite (item_id, account_id, invite_key, revision, uid, organizer,
  attendee, recurrence, sequence, dtstamp, authoritative, event)
SELECT ?,?,?,?,?,?,?,?,?,?,?,? FROM most_item
WHERE id=? AND kind='email' AND from_me=0 AND payload<>'{}'
ON CONFLICT (item_id,invite_key,revision) DO UPDATE SET
 attendee=excluded.attendee, authoritative=excluded.authoritative`,
			item.ID, item.AccountID, e.Key(), e.Revision(), e.UID, strings.ToLower(e.Organizer),
			strings.ToLower(invite.Attendee), e.Recurrence.Key(), e.Sequence, e.Stamp, invite.Authoritative, string(data), item.ID)
		if err != nil {
			return err
		}
		count, err := written.RowsAffected()
		if err != nil {
			return err
		}
		if count == 0 || !invite.Authoritative || e.Method == "CANCEL" && e.Unsupported {
			continue
		}
		// Keep the ordering keys without the email body so deleting a newer message cannot
		// make an old request actionable again.
		if _, err = tx.ExecContext(ctx, `
INSERT INTO most_calendar_invite_version
(account_id,series_key,invite_key,revision,sequence,dtstamp,method,recurrence_kind,recurrence_time,range_future)
VALUES (?,?,?,?,?,?,?,?,?,?) ON CONFLICT DO NOTHING`,
			item.AccountID, e.SeriesKey(), e.Key(), e.Revision(), e.Sequence, e.Stamp, e.Method,
			e.Recurrence.Kind, e.Recurrence.Time, e.Future); err != nil {
			return err
		}
	}
	return tx.Commit()
}

const calendarInviteQuery = `
SELECT i.item_id,i.account_id,i.attendee,i.authoritative,i.event
FROM most_calendar_invite i JOIN most_item it ON it.id=i.item_id
WHERE it.kind='email' AND it.from_me=0 AND it.payload<>'{}'
`

func (s *Store) scanCalendarInvites(ctx context.Context, where string, args ...any) ([]CalendarInvite, error) {
	rows, err := s.DB.QueryContext(ctx, calendarInviteQuery+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CalendarInvite
	for rows.Next() {
		var i CalendarInvite
		var data string
		if err = rows.Scan(&i.ItemID, &i.AccountID, &i.Attendee, &i.Authoritative, &data); err != nil {
			return nil, err
		}
		if err = json.Unmarshal([]byte(data), &i.Event); err != nil {
			return nil, err
		}
		out = append(out, i)
	}
	return out, rows.Err()
}

func (s *Store) CalendarInvitesAt(ctx context.Context, id int64) ([]CalendarInvite, error) {
	return s.scanCalendarInvites(ctx, ` AND i.item_id=? ORDER BY i.rowid`, id)
}

type CalendarInviteVersion struct {
	Key, Revision, Method string
	Sequence              int
	Stamp                 int64
	RecurrenceKind        string
	RecurrenceTime        int64
	Future                bool
}

func (s *Store) CalendarInviteVersions(ctx context.Context, account, series string) ([]CalendarInviteVersion, error) {
	rows, err := s.DB.QueryContext(ctx, `
SELECT invite_key,revision,method,sequence,dtstamp,recurrence_kind,recurrence_time,range_future
FROM most_calendar_invite_version WHERE account_id=? AND series_key=?
ORDER BY sequence DESC,dtstamp DESC`, account, series)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CalendarInviteVersion
	for rows.Next() {
		var v CalendarInviteVersion
		if err = rows.Scan(&v.Key, &v.Revision, &v.Method, &v.Sequence, &v.Stamp,
			&v.RecurrenceKind, &v.RecurrenceTime, &v.Future); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s *Store) CalendarInvitesForEvent(ctx context.Context, owner, uid, organizer string) ([]CalendarInvite, error) {
	return s.scanCalendarInvites(ctx, ` AND i.attendee=? AND i.uid=? AND i.organizer=? AND i.authoritative=1
ORDER BY i.sequence DESC,i.dtstamp DESC,i.item_id DESC`, strings.ToLower(owner), uid, strings.ToLower(organizer))
}

func (s *Store) RelatedCalendarEmails(ctx context.Context, uid, account string) ([]int64, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT DISTINCT it.id FROM most_activity_key k
JOIN most_item it ON it.activity_id=k.activity_id
WHERE k.type='ical_uid' AND (k.value=? OR substr(k.value,1,length(?)+1)=?||'@')
AND it.kind='email' AND it.from_me=0 AND (?='' OR it.account_id=?)
ORDER BY it.ts DESC LIMIT 300`, uid, uid, uid, account, account)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

type CalendarReply struct{ Revision, Choice, Status, MessageID, SentRevision, SentChoice string }

func (s *Store) CalendarReply(ctx context.Context, account, key string) (CalendarReply, error) {
	var r CalendarReply
	err := s.DB.QueryRowContext(ctx, `SELECT revision,choice,status,message_id,sent_revision,sent_choice
FROM most_calendar_reply WHERE account_id=? AND invite_key=?`, account, key).
		Scan(&r.Revision, &r.Choice, &r.Status, &r.MessageID, &r.SentRevision, &r.SentChoice)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return r, err
}

// BeginCalendarReply reserves a submission before sending it. An interrupted or uncertain
// submission stays reserved until the sent mailbox can establish delivery.
func (s *Store) BeginCalendarReply(ctx context.Context, i CalendarInvite, choice, id string) (bool, error) {
	e := i.Event
	r, err := s.DB.ExecContext(ctx, `
INSERT INTO most_calendar_reply (account_id,invite_key,revision,choice,status,message_id)
SELECT source.account_id,source.invite_key,source.revision,?,'sending',?
FROM most_calendar_invite source JOIN most_item item ON item.id=source.item_id
WHERE source.item_id=? AND source.account_id=? AND source.invite_key=? AND source.revision=?
  AND source.authoritative=1 AND item.kind='email' AND item.from_me=0 AND item.payload<>'{}'
  AND NOT EXISTS (
    SELECT 1 FROM most_calendar_invite_version newer
    WHERE newer.account_id=source.account_id AND newer.series_key=?
      AND (newer.sequence>source.sequence OR newer.sequence=source.sequence AND newer.dtstamp>=source.dtstamp)
      AND (
        (newer.invite_key=source.invite_key AND newer.revision<>source.revision)
        OR (
          source.recurrence<>'' AND newer.method='CANCEL'
          AND (newer.recurrence_kind='' OR (
            newer.range_future=1
            AND (newer.recurrence_kind=json_extract(source.event,'$.recurrence.kind')
              OR (newer.recurrence_kind IN ('zoned','utc') AND
                  json_extract(source.event,'$.recurrence.kind') IN ('zoned','utc')))
            AND newer.recurrence_time<=json_extract(source.event,'$.recurrence.time')
          ))
        )
      )
  )
ON CONFLICT (account_id,invite_key) DO UPDATE SET
  revision=excluded.revision,choice=excluded.choice,status='sending',message_id=excluded.message_id
WHERE status NOT IN ('sending','uncertain') AND NOT (sent_revision=excluded.revision AND sent_choice=excluded.choice)`,
		choice, id, i.ItemID, i.AccountID, e.Key(), e.Revision(), e.SeriesKey())
	if err != nil {
		return false, err
	}
	n, err := r.RowsAffected()
	return n != 0, err
}

func (s *Store) FinishCalendarReply(ctx context.Context, account, id, status string) (bool, error) {
	if status != "sent" && status != "failed" && status != "uncertain" {
		return false, errors.New("invalid calendar response delivery")
	}
	r, err := s.DB.ExecContext(ctx, `
UPDATE most_calendar_reply SET
 status=?, sent_revision=CASE WHEN ?='sent' THEN revision ELSE sent_revision END,
 sent_choice=CASE WHEN ?='sent' THEN choice ELSE sent_choice END
WHERE account_id=? AND message_id=? AND status IN ('sending','uncertain')`,
		status, status, status, account, id)
	if err != nil {
		return false, err
	}
	n, err := r.RowsAffected()
	return n != 0, err
}
