package store

import (
	"context"
	"database/sql"
	"hash/fnv"
	"sort"
	"strings"
)

// Email correspondents (data-model.md "Email correspondents", directory.md "History pass"): who
// each email account exchanged mail with and which other addresses were on a message together,
// counted from headers only, each message once by its Message-ID.

// mailHistorySchema creates the email history tables. Self-contained, so it may be renumbered at
// merge.
const mailHistorySchema = `
CREATE TABLE IF NOT EXISTS most_mail_correspondent (
	account_id  TEXT    NOT NULL,
	identity_id INTEGER NOT NULL REFERENCES most_identity(id) ON DELETE CASCADE,
	received    INTEGER NOT NULL DEFAULT 0,
	sent        INTEGER NOT NULL DEFAULT 0,
	first_ts    INTEGER NOT NULL,
	last_ts     INTEGER NOT NULL,
	PRIMARY KEY (account_id, identity_id)
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS most_mail_correspondent_identity_idx ON most_mail_correspondent(identity_id);
CREATE TABLE IF NOT EXISTS most_mail_pair (
	account_id TEXT    NOT NULL,
	a          INTEGER NOT NULL REFERENCES most_identity(id) ON DELETE CASCADE,
	b          INTEGER NOT NULL REFERENCES most_identity(id) ON DELETE CASCADE,
	messages   INTEGER NOT NULL DEFAULT 0,
	first_ts   INTEGER NOT NULL,
	last_ts    INTEGER NOT NULL,
	PRIMARY KEY (account_id, a, b),
	CHECK (a < b)
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS most_mail_pair_b_idx ON most_mail_pair(b);
CREATE TABLE IF NOT EXISTS most_mail_seen (
	account_id TEXT    NOT NULL,
	hash       INTEGER NOT NULL,
	PRIMARY KEY (account_id, hash)
) WITHOUT ROWID;
`

// MailMaxAddresses is the most addresses (From, To and Cc, the user's included) a message may carry
// to count for anyone.
const MailMaxAddresses = 20

// MailHeader is one message's counted headers, as identities. Others are the addresses other than
// the user's on the message (From, To and Cc), each once.
type MailHeader struct {
	// Key is the Message-ID, or another stable key of the message when it has none.
	Key string
	// TS is the message's Date, Unix ms.
	TS int64
	// FromMe says the user sent it; then Recipients are the To and Cc identities it went to.
	FromMe     bool
	Recipients []int64
	// Sender is the From identity of a message the user received, 0 when it has none.
	Sender int64
	Others []int64
	// Skip marks bulk mail and messages with more than MailMaxAddresses addresses: seen, counted for
	// no one.
	Skip bool
}

// MailKeyHash is the seen-set hash of a message key: FNV-1a 64 of the lowercased key without its
// angle brackets.
func MailKeyHash(key string) int64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(strings.ToLower(strings.Trim(strings.TrimSpace(key), "<>"))))
	return int64(h.Sum64())
}

// RecordMailHistory counts a page of messages for an account in one transaction. A message whose
// key the account has already seen is skipped. It reports how many messages were new.
func (s *Store) RecordMailHistory(ctx context.Context, accountID string, msgs []MailHeader) (int, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	fresh := 0
	correspondents := map[int64]bool{}
	for _, m := range msgs {
		res, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO most_mail_seen (account_id, hash) VALUES (?, ?)`,
			accountID, MailKeyHash(m.Key))
		if err != nil {
			return 0, err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			continue
		}
		fresh++
		if m.Skip {
			continue
		}
		count := func(id int64, received, sent int) error {
			correspondents[id] = true
			return countCorrespondent(ctx, tx, accountID, id, received, sent, m.TS)
		}
		if m.FromMe {
			for _, id := range distinctIDs(m.Recipients) {
				if err = count(id, 0, 1); err != nil {
					return 0, err
				}
			}
		} else if m.Sender != 0 {
			if err = count(m.Sender, 1, 0); err != nil {
				return 0, err
			}
		}
		if err = countPairs(ctx, tx, accountID, distinctIDs(m.Others), m.TS); err != nil {
			return 0, err
		}
	}
	// A correspondent is someone the user knows through this account (people.md "Only people the
	// user knows").
	for id := range correspondents {
		if err = addIdentitySource(ctx, tx, id, accountID, OriginEmail, "correspondent", 0); err != nil {
			return 0, err
		}
	}
	if err = tx.Commit(); err != nil {
		return 0, err
	}
	if fresh > 0 {
		// New provenance and counts: people's known status and Graph links are recomputed.
		s.identityChanged(0)
	}
	return fresh, nil
}

// countCorrespondent adds one message or event to an identity's correspondent row.
func countCorrespondent(ctx context.Context, tx *sql.Tx, accountID string, id int64, received, sent int, ts int64) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO most_mail_correspondent (account_id, identity_id, received, sent, first_ts, last_ts)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (account_id, identity_id) DO UPDATE SET received = received + excluded.received,
			sent = sent + excluded.sent, first_ts = MIN(first_ts, excluded.first_ts), last_ts = MAX(last_ts, excluded.last_ts)`,
		accountID, id, received, sent, ts, ts)
	return err
}

// countPairs adds one message or event to every pair of the distinct, sorted ids.
func countPairs(ctx context.Context, tx *sql.Tx, accountID string, ids []int64, ts int64) error {
	for i := range ids {
		for j := i + 1; j < len(ids); j++ {
			if _, err := tx.ExecContext(ctx, `INSERT INTO most_mail_pair (account_id, a, b, messages, first_ts, last_ts)
				VALUES (?, ?, ?, 1, ?, ?)
				ON CONFLICT (account_id, a, b) DO UPDATE SET messages = messages + 1,
					first_ts = MIN(first_ts, excluded.first_ts), last_ts = MAX(last_ts, excluded.last_ts)`,
				accountID, ids[i], ids[j], ts, ts); err != nil {
				return err
			}
		}
	}
	return nil
}

// CalendarMaxAttendees is the most other attendees an event may have to count for anyone, the
// graph's limit for a meeting.
const CalendarMaxAttendees = 20

// CalendarHistoryEvent is one phone calendar event instance the history pass counts
// (data-model.md "Email correspondents", directory.md "History pass").
type CalendarHistoryEvent struct {
	// Key is the instance's stable key: its event and start.
	Key string
	// TS is the instance's start, Unix ms.
	TS int64
	// FromMe says the user organized it.
	FromMe bool
	// Others are the organizer and attendees other than the user, as identities.
	Others []int64
	// Skip marks an event counted for no one: cancelled, declined, not started yet or with more
	// than CalendarMaxAttendees others.
	Skip bool
}

// RecordCalendarHistory counts a page of event instances for a calendar account in one transaction,
// in the email history tables: each other attendee as a correspondent (sent when the user
// organized the event, received otherwise) and each pair of them. An instance the account has
// already counted is skipped. Attendees get no provenance. It reports how many instances were new.
func (s *Store) RecordCalendarHistory(ctx context.Context, accountID string, events []CalendarHistoryEvent) (int, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	fresh := 0
	for _, ev := range events {
		res, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO most_mail_seen (account_id, hash) VALUES (?, ?)`,
			accountID, MailKeyHash(ev.Key))
		if err != nil {
			return 0, err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			continue
		}
		fresh++
		others := distinctIDs(ev.Others)
		if ev.Skip || len(others) == 0 || len(others) > CalendarMaxAttendees {
			continue
		}
		received, sent := 1, 0
		if ev.FromMe {
			received, sent = 0, 1
		}
		for _, id := range others {
			if err = countCorrespondent(ctx, tx, accountID, id, received, sent, ev.TS); err != nil {
				return 0, err
			}
		}
		if err = countPairs(ctx, tx, accountID, others, ev.TS); err != nil {
			return 0, err
		}
	}
	if err = tx.Commit(); err != nil {
		return 0, err
	}
	if fresh > 0 {
		// New counts: Graph links are recomputed.
		s.identityChanged(0)
	}
	return fresh, nil
}

// distinctIDs sorts ids and drops zeros and repeats.
func distinctIDs(ids []int64) []int64 {
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		if id != 0 {
			out = append(out, id)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	n := 0
	for i, id := range out {
		if i == 0 || id != out[n-1] {
			out[n] = id
			n++
		}
	}
	return out[:n]
}

// MailCorrespondent is one correspondent row.
type MailCorrespondent struct {
	AccountID      string
	IdentityID     int64
	Received, Sent int
	FirstTS        int64
	LastTS         int64
}

// MailCorrespondents lists an account's correspondents, by identity.
func (s *Store) MailCorrespondents(ctx context.Context, accountID string) ([]MailCorrespondent, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT account_id, identity_id, received, sent, first_ts, last_ts
		FROM most_mail_correspondent WHERE account_id = ? ORDER BY identity_id`, accountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MailCorrespondent
	for rows.Next() {
		var c MailCorrespondent
		if err = rows.Scan(&c.AccountID, &c.IdentityID, &c.Received, &c.Sent, &c.FirstTS, &c.LastTS); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// MailPairCount is how many counted messages of an account had both identities on them.
func (s *Store) MailPairCount(ctx context.Context, accountID string, x, y int64) (int, error) {
	if x > y {
		x, y = y, x
	}
	var n int
	err := s.DB.QueryRowContext(ctx, `SELECT COALESCE(SUM(messages), 0) FROM most_mail_pair WHERE account_id = ? AND a = ? AND b = ?`,
		accountID, x, y).Scan(&n)
	return n, err
}
