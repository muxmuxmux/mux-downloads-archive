package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Hub pins (views.md, data-model.md). A pin row is keyed by a stable thread key:
// "conv:<conversation native_id>" for a group or standalone thread, and
// "person:<network>/<native_id>" for a person thread, naming one of the person's identities (the
// anchor). Unpinning keeps the row with pinned = 0 so a later sync can resolve last-writer-wins.
//
// The UI names threads by local thread IDs: "p:<person id>" and "c:<conversation id>".

// Pin is one row of most_pin.
type Pin struct {
	Key       string `json:"thread_key"`
	Pinned    bool   `json:"pinned"`
	Position  int    `json:"position"`
	UpdatedTS int64  `json:"updated_ts"`
}

// PersonThreadID is the local thread ID of a person thread.
func PersonThreadID(personID int64) string { return "p:" + strconv.FormatInt(personID, 10) }

// ConversationThreadID is the local thread ID of a group or standalone thread.
func ConversationThreadID(convID int64) string { return "c:" + strconv.FormatInt(convID, 10) }

// ParseThreadID splits a local thread ID into its kind ('p' or 'c') and row ID.
func ParseThreadID(threadID string) (byte, int64, error) {
	if len(threadID) < 3 || threadID[1] != ':' || (threadID[0] != 'p' && threadID[0] != 'c') {
		return 0, 0, fmt.Errorf("invalid thread id %q", threadID)
	}
	n, err := strconv.ParseInt(threadID[2:], 10, 64)
	if err != nil {
		return 0, 0, fmt.Errorf("invalid thread id %q", threadID)
	}
	return threadID[0], n, nil
}

// PersonPinKey is the pin key of a person thread anchored at one identity.
func PersonPinKey(network, nativeID string) string { return "person:" + network + "/" + nativeID }

// ListPins returns every pin row, tombstones included, by position.
func (s *Store) ListPins(ctx context.Context) ([]*Pin, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT thread_key, pinned, position, updated_ts FROM most_pin ORDER BY position, thread_key`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Pin
	for rows.Next() {
		var p Pin
		if err = rows.Scan(&p.Key, &p.Pinned, &p.Position, &p.UpdatedTS); err != nil {
			return nil, err
		}
		out = append(out, &p)
	}
	return out, rows.Err()
}

// SetPin writes one pin row.
func (s *Store) SetPin(ctx context.Context, key string, pinned bool, position int) error {
	_, err := s.DB.ExecContext(ctx, `
		INSERT INTO most_pin (thread_key, pinned, position, updated_ts) VALUES (?, ?, ?, ?)
		ON CONFLICT (thread_key) DO UPDATE SET pinned = excluded.pinned, position = excluded.position, updated_ts = excluded.updated_ts`,
		key, pinned, position, now())
	return err
}

// ResolvePinKey returns the local thread ID a pin key currently names, or "" when its thread is
// not on this device.
func (s *Store) ResolvePinKey(ctx context.Context, key string) (string, error) {
	switch {
	case strings.HasPrefix(key, "conv:"):
		var id int64
		var kind string
		var person sql.NullInt64
		err := s.queryer().QueryRowContext(ctx, `SELECT id, thread_kind, thread_person_id FROM most_conversation WHERE native_id = ?`,
			strings.TrimPrefix(key, "conv:")).Scan(&id, &kind, &person)
		if errors.Is(err, sql.ErrNoRows) {
			return "", nil
		} else if err != nil {
			return "", err
		}
		if kind == "person" && person.Valid {
			return PersonThreadID(person.Int64), nil
		}
		return ConversationThreadID(id), nil
	case strings.HasPrefix(key, "person:"):
		network, nativeID, ok := strings.Cut(strings.TrimPrefix(key, "person:"), "/")
		if !ok {
			return "", nil
		}
		var person int64
		err := s.queryer().QueryRowContext(ctx, `
			SELECT pi.person_id FROM most_identity i JOIN most_person_identity pi ON pi.identity_id = i.id
			WHERE i.network = ? AND i.native_id = ? LIMIT 1`, network, nativeID).Scan(&person)
		if errors.Is(err, sql.ErrNoRows) {
			return "", nil
		} else if err != nil {
			return "", err
		}
		return PersonThreadID(person), nil
	}
	return "", nil
}

// PinnedThreads maps each pinned local thread ID to its position. Two pins that now name the same
// thread (two pinned persons were merged) count once, at the earlier position.
func (s *Store) PinnedThreads(ctx context.Context) (map[string]int, error) {
	pins, err := s.ListPins(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]int{}
	for _, p := range pins {
		if !p.Pinned {
			continue
		}
		tid, err := s.ResolvePinKey(ctx, p.Key)
		if err != nil {
			return nil, err
		}
		if tid == "" {
			continue
		}
		if cur, ok := out[tid]; !ok || p.Position < cur {
			out[tid] = p.Position
		}
	}
	return out, nil
}

// pinKeyFor returns the pin key a new pin of a thread gets. A person thread is anchored at the
// identity of its most recent 1:1 conversation, else at its first identity.
func (s *Store) pinKeyFor(ctx context.Context, threadID string) (string, error) {
	kind, id, err := ParseThreadID(threadID)
	if err != nil {
		return "", err
	}
	if kind == 'c' {
		var nativeID string
		err = s.DB.QueryRowContext(ctx, `SELECT native_id FROM most_conversation WHERE id = ?`, id).Scan(&nativeID)
		if errors.Is(err, sql.ErrNoRows) {
			return "", errors.New("no such conversation")
		}
		return "conv:" + nativeID, err
	}
	var network, nativeID string
	err = s.DB.QueryRowContext(ctx, `
		SELECT i.network, i.native_id FROM most_person_identity pi
		JOIN most_identity i ON i.id = pi.identity_id
		LEFT JOIN most_conversation_identity ci ON ci.identity_id = i.id
		LEFT JOIN most_conversation c ON c.id = ci.conversation_id AND c.thread_person_id = pi.person_id
		WHERE pi.person_id = ?
		ORDER BY COALESCE(c.last_activity_ts, -1) DESC, i.network, i.native_id LIMIT 1`, id).Scan(&network, &nativeID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errors.New("no such person")
	}
	return PersonPinKey(network, nativeID), err
}

// PinThread pins a thread at the end of the pinned rows. Pinning a pinned thread does nothing.
func (s *Store) PinThread(ctx context.Context, threadID string) error {
	pinned, err := s.PinnedThreads(ctx)
	if err != nil {
		return err
	}
	if _, ok := pinned[threadID]; ok {
		return nil
	}
	key, err := s.pinKeyFor(ctx, threadID)
	if err != nil {
		return err
	}
	next := 0
	for _, pos := range pinned {
		next = max(next, pos+1)
	}
	return s.SetPin(ctx, key, true, next)
}

// UnpinThread unpins every pin that names the thread.
func (s *Store) UnpinThread(ctx context.Context, threadID string) error {
	pins, err := s.ListPins(ctx)
	if err != nil {
		return err
	}
	for _, p := range pins {
		if !p.Pinned {
			continue
		}
		tid, err := s.ResolvePinKey(ctx, p.Key)
		if err != nil {
			return err
		}
		if tid == threadID {
			if err = s.SetPin(ctx, p.Key, false, p.Position); err != nil {
				return err
			}
		}
	}
	return nil
}

// ReorderPins puts the given pinned threads first, in that order; other pinned threads follow in
// their previous order.
func (s *Store) ReorderPins(ctx context.Context, threadIDs []string) error {
	pins, err := s.ListPins(ctx)
	if err != nil {
		return err
	}
	order := map[string]int{}
	for i, t := range threadIDs {
		if _, ok := order[t]; !ok {
			order[t] = i
		}
	}
	type entry struct {
		pin  *Pin
		rank int
		seq  int
	}
	var entries []entry
	for i, p := range pins {
		if !p.Pinned {
			continue
		}
		tid, err := s.ResolvePinKey(ctx, p.Key)
		if err != nil {
			return err
		}
		r, ok := order[tid]
		if !ok {
			r = len(threadIDs)
		}
		entries = append(entries, entry{p, r, i})
	}
	// Stable: listed threads by the given order, then the rest by their old position.
	for i := 1; i < len(entries); i++ {
		for j := i; j > 0 && (entries[j].rank < entries[j-1].rank ||
			(entries[j].rank == entries[j-1].rank && entries[j].seq < entries[j-1].seq)); j-- {
			entries[j], entries[j-1] = entries[j-1], entries[j]
		}
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	ts := now()
	for pos, e := range entries {
		if e.pin.Position == pos {
			continue
		}
		if _, err = tx.ExecContext(ctx, `UPDATE most_pin SET position = ?, updated_ts = ? WHERE thread_key = ?`, pos, ts, e.pin.Key); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Meta reads a most_meta value ("" when unset).
func (s *Store) Meta(ctx context.Context, key string) (string, error) {
	var v string
	err := s.DB.QueryRowContext(ctx, `SELECT value FROM most_meta WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

// SetMeta writes a most_meta value.
func (s *Store) SetMeta(ctx context.Context, key, value string) error {
	return setMeta(ctx, s.DB, key, value)
}

func setMeta(ctx context.Context, db writeExecutor, key, value string) error {
	_, err := db.ExecContext(ctx, `INSERT INTO most_meta (key, value) VALUES (?, ?) ON CONFLICT (key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}

// SeedPinsFromNetworks runs once per database: the chats the networks marked as pinned or
// favourite become the initial hub pins (views.md). It reports whether it pinned anything.
func (s *Store) SeedPinsFromNetworks(ctx context.Context) (bool, error) {
	if done, err := s.Meta(ctx, "pins_seeded"); err != nil || done != "" {
		return false, err
	}
	rows, err := s.DB.QueryContext(ctx, `
		SELECT id, thread_kind, COALESCE(thread_person_id, 0) FROM most_conversation
		WHERE pinned = 1 ORDER BY last_activity_ts DESC, id`)
	if err != nil {
		return false, err
	}
	var threads []string
	for rows.Next() {
		var id, person int64
		var kind string
		if err = rows.Scan(&id, &kind, &person); err != nil {
			rows.Close()
			return false, err
		}
		if kind == "person" && person != 0 {
			threads = append(threads, PersonThreadID(person))
		} else {
			threads = append(threads, ConversationThreadID(id))
		}
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return false, err
	}
	for _, t := range threads {
		if err = s.PinThread(ctx, t); err != nil {
			return false, err
		}
	}
	return len(threads) > 0, s.SetMeta(ctx, "pins_seeded", "1")
}
