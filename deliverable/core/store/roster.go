package store

import (
	"context"
	"database/sql"
	"errors"
)

// Rosters (data-model.md "Rosters", directory.md "Rosters"): the groups an account is in and their
// members, read from the network whether or not the group has a chat, with when each was seen. No
// message text is kept here.

// rosterSchema creates the roster tables. Self-contained, so it may be renumbered at merge.
const rosterSchema = `
CREATE TABLE IF NOT EXISTS most_roster_group (
	id         INTEGER PRIMARY KEY,
	account_id TEXT    NOT NULL,
	native_id  TEXT    NOT NULL,
	kind       TEXT    NOT NULL DEFAULT 'group',
	title      TEXT    NOT NULL DEFAULT '',
	size       INTEGER NOT NULL DEFAULT 0,
	complete   INTEGER NOT NULL DEFAULT 0,
	first_seen INTEGER NOT NULL,
	last_seen  INTEGER NOT NULL,
	left_at    INTEGER,
	conversation_id INTEGER REFERENCES most_conversation(id) ON DELETE SET NULL,
	UNIQUE (account_id, native_id)
);
CREATE TABLE IF NOT EXISTS most_roster_member (
	group_id    INTEGER NOT NULL REFERENCES most_roster_group(id) ON DELETE CASCADE,
	identity_id INTEGER NOT NULL REFERENCES most_identity(id) ON DELETE CASCADE,
	first_seen  INTEGER NOT NULL,
	last_seen   INTEGER NOT NULL,
	left_at     INTEGER,
	messages    INTEGER NOT NULL DEFAULT 0,
	first_ts    INTEGER,
	last_ts     INTEGER,
	PRIMARY KEY (group_id, identity_id)
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS most_roster_member_identity_idx ON most_roster_member(identity_id);
CREATE TABLE IF NOT EXISTS most_roster_title (
	group_id   INTEGER NOT NULL REFERENCES most_roster_group(id) ON DELETE CASCADE,
	title      TEXT    NOT NULL,
	first_seen INTEGER NOT NULL,
	last_seen  INTEGER NOT NULL,
	PRIMARY KEY (group_id, title)
) WITHOUT ROWID;
`

// OriginRoster is the identity source of a member read from an account's roster.
const OriginRoster = "roster"

// RosterSmallGroups selects the IDs of roster groups of at most ? people counting the user: the
// network's member count, or the members listed when more (people.md "Tiers and directory
// identities").
const RosterSmallGroups = `SELECT g.id FROM most_roster_group g WHERE MAX(g.size,
	(SELECT COUNT(*) FROM most_roster_member m WHERE m.group_id = g.id)) <= ?`

// RosterUnboundedConversations selects chats whose linked roster cannot attest a group of at most ? members.
const RosterUnboundedConversations = `SELECT conversation_id FROM most_roster_group
	WHERE conversation_id IS NOT NULL AND left_at IS NULL AND kind <> 'dm'
	AND (size > ? OR (size = 0 AND NOT complete))`

// RosterGroup is one group as a roster read returned it.
type RosterGroup struct {
	NativeID string
	Kind     string // "group", "channel" or "space"; "group" when empty
	Title    string
	// Size is the network's member count, which may exceed len(Members).
	Size int
	// Complete says Members lists every member.
	Complete bool
	// Members are the members' identity IDs.
	Members []int64
	// ConversationID is the group's chat in mux, 0 when it has none.
	ConversationID int64
}

// RosterRead is one roster read of an account.
type RosterRead struct {
	AccountID string
	Groups    []RosterGroup
	// Full says Groups are every group the account is in, so a group missing from them was left.
	Full bool
	// Now is the read's time, in Unix milliseconds.
	Now int64
}

// ApplyRoster records a roster read in one transaction: groups and their names, members with when
// they were seen, and, for a complete list, who left.
func (s *Store) ApplyRoster(ctx context.Context, r RosterRead) error {
	if r.AccountID == "" {
		return errors.New("roster read without an account")
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	seen := map[int64]bool{}
	for _, g := range r.Groups {
		if g.NativeID == "" {
			continue
		}
		kind := g.Kind
		if kind == "" {
			kind = "group"
		}
		var id int64
		var conv any
		if g.ConversationID != 0 {
			conv = g.ConversationID
		}
		err = tx.QueryRowContext(ctx, `INSERT INTO most_roster_group (account_id, native_id, kind, title, size, complete, first_seen, last_seen, conversation_id)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (account_id, native_id) DO UPDATE SET kind = excluded.kind,
				title = CASE WHEN excluded.title <> '' THEN excluded.title ELSE most_roster_group.title END,
				size = excluded.size, complete = excluded.complete, last_seen = excluded.last_seen, left_at = NULL,
				conversation_id = COALESCE(excluded.conversation_id, most_roster_group.conversation_id)
			RETURNING id`, r.AccountID, g.NativeID, kind, g.Title, g.Size, g.Complete, r.Now, r.Now, conv).Scan(&id)
		if err != nil {
			return err
		}
		seen[id] = true
		if g.Title != "" {
			if _, err = tx.ExecContext(ctx, `INSERT INTO most_roster_title (group_id, title, first_seen, last_seen) VALUES (?, ?, ?, ?)
				ON CONFLICT (group_id, title) DO UPDATE SET last_seen = excluded.last_seen`, id, g.Title, r.Now, r.Now); err != nil {
				return err
			}
		}
		for _, m := range g.Members {
			if _, err = tx.ExecContext(ctx, `INSERT INTO most_roster_member (group_id, identity_id, first_seen, last_seen) VALUES (?, ?, ?, ?)
				ON CONFLICT (group_id, identity_id) DO UPDATE SET last_seen = excluded.last_seen, left_at = NULL`, id, m, r.Now, r.Now); err != nil {
				return err
			}
		}
		if g.Complete {
			if _, err = tx.ExecContext(ctx, `UPDATE most_roster_member SET left_at = ? WHERE group_id = ? AND left_at IS NULL AND last_seen < ?`,
				r.Now, id, r.Now); err != nil {
				return err
			}
		}
	}
	if r.Full {
		rows, err := tx.QueryContext(ctx, `SELECT id FROM most_roster_group WHERE account_id = ? AND left_at IS NULL`, r.AccountID)
		if err != nil {
			return err
		}
		var gone []int64
		for rows.Next() {
			var id int64
			if err = rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			if !seen[id] {
				gone = append(gone, id)
			}
		}
		rows.Close()
		if err = rows.Err(); err != nil {
			return err
		}
		for _, id := range gone {
			if _, err = tx.ExecContext(ctx, `UPDATE most_roster_group SET left_at = ? WHERE id = ?`, r.Now, id); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

// TouchRosterGroups records that a run listed groups it reads later: each known one is seen now and
// not left. Unknown IDs are ignored.
func (s *Store) TouchRosterGroups(ctx context.Context, accountID string, nativeIDs []string, now int64) error {
	if len(nativeIDs) == 0 {
		return nil
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, id := range nativeIDs {
		if _, err = tx.ExecContext(ctx, `UPDATE most_roster_group SET last_seen = MAX(last_seen, ?), left_at = NULL
			WHERE account_id = ? AND native_id = ?`, now, accountID, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// LeaveRosterGroupsBefore marks as left, at now, every group of the account still in that a run
// which listed every group did not see: its last sighting is before the run started.
func (s *Store) LeaveRosterGroupsBefore(ctx context.Context, accountID string, started, now int64) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE most_roster_group SET left_at = ?
		WHERE account_id = ? AND left_at IS NULL AND last_seen < ?`, now, accountID, started)
	return err
}

// RosterMembership is one identity's membership of one roster group.
type RosterMembership struct {
	GroupID   int64
	AccountID string
	NativeID  string
	Title     string
	Size      int
	FirstSeen int64
	LastSeen  int64
	// Left is when the member or the account left, 0 while both are in.
	Left int64
}

// RosterMemberships lists the roster groups an identity is or was in.
func (s *Store) RosterMemberships(ctx context.Context, identityID int64) ([]RosterMembership, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT g.id, g.account_id, g.native_id, g.title, g.size, m.first_seen, m.last_seen,
		COALESCE(MIN(COALESCE(m.left_at, 9e18), COALESCE(g.left_at, 9e18)), 0)
		FROM most_roster_member m JOIN most_roster_group g ON g.id = m.group_id
		WHERE m.identity_id = ? ORDER BY g.id`, identityID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RosterMembership
	for rows.Next() {
		var m RosterMembership
		var left sql.NullFloat64
		if err = rows.Scan(&m.GroupID, &m.AccountID, &m.NativeID, &m.Title, &m.Size, &m.FirstSeen, &m.LastSeen, &left); err != nil {
			return nil, err
		}
		if left.Valid && left.Float64 < 9e18 {
			m.Left = int64(left.Float64)
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// CardPhonesNotOn lists the phone numbers on contact cards that no identity of network carries, in
// a stable order (directory.md "Rosters").
func (s *Store) CardPhonesNotOn(ctx context.Context, network string) ([]string, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT DISTINCT k.value FROM most_identity_key k
		JOIN most_identity i ON i.id = k.identity_id
		WHERE k.type = 'phone' AND i.network IN ('androidcontacts', 'maccontacts', 'qrcontacts')
			AND NOT EXISTS (SELECT 1 FROM most_identity_key k2 JOIN most_identity i2 ON i2.id = k2.identity_id
				WHERE k2.type = 'phone' AND k2.value = k.value AND i2.network = ?)
		ORDER BY k.value`, network)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v string
		if err = rows.Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// RosterActivity is who wrote in one group and when, from history.
type RosterActivity struct {
	NativeID string
	// ConversationID is the group's chat in mux, 0 when it has none.
	ConversationID int64
	Members        []RosterMemberActivity
}

// RosterMemberActivity is one member's messages in a group's history.
type RosterMemberActivity struct {
	IdentityID      int64
	Messages        int
	FirstTS, LastTS int64 // Unix ms
}

// ApplyRosterActivity records history counts in one transaction. A group or member history alone
// shows is added, seen from their first to their last message. Counts are the history's totals and
// never go down, since the bridge drops history it has copied into a chat.
func (s *Store) ApplyRosterActivity(ctx context.Context, accountID string, groups []RosterActivity) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, g := range groups {
		if g.NativeID == "" || len(g.Members) == 0 {
			continue
		}
		first, last := g.Members[0].FirstTS, g.Members[0].LastTS
		for _, m := range g.Members {
			first, last = min(first, m.FirstTS), max(last, m.LastTS)
		}
		var id int64
		var conv any
		if g.ConversationID != 0 {
			conv = g.ConversationID
		}
		// A group only history shows counts as left until a roster read finds the account in it.
		if err = tx.QueryRowContext(ctx, `INSERT INTO most_roster_group (account_id, native_id, first_seen, last_seen, conversation_id, left_at)
			VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT (account_id, native_id) DO UPDATE SET first_seen = MIN(first_seen, excluded.first_seen),
				conversation_id = COALESCE(excluded.conversation_id, most_roster_group.conversation_id)
			RETURNING id`, accountID, g.NativeID, first, last, conv, last).Scan(&id); err != nil {
			return err
		}
		for _, m := range g.Members {
			if _, err = tx.ExecContext(ctx, `INSERT INTO most_roster_member (group_id, identity_id, first_seen, last_seen, messages, first_ts, last_ts)
				VALUES (?, ?, ?, ?, ?, ?, ?)
				ON CONFLICT (group_id, identity_id) DO UPDATE SET messages = MAX(messages, excluded.messages),
					first_ts = MIN(COALESCE(first_ts, excluded.first_ts), excluded.first_ts),
					last_ts = MAX(COALESCE(last_ts, excluded.last_ts), excluded.last_ts),
					first_seen = MIN(first_seen, excluded.first_ts)`,
				id, m.IdentityID, m.FirstTS, m.LastTS, m.Messages, m.FirstTS, m.LastTS); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}
