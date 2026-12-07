package muxfollowup

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

// Schema is the follow-ups table. It is device-local: excluded from sync, the portable backup,
// data exports and restore. It holds the user's instruction and IDs, never copies of messages.
// store.MuxAIFollowupsSchema must stay identical (TestStoreMigrationMatchesSchema).
const Schema = `
CREATE TABLE IF NOT EXISTS most_muxai_followup (
	id           TEXT PRIMARY KEY,
	profile      TEXT NOT NULL,
	instruction  TEXT NOT NULL,
	due_ts       INTEGER NOT NULL,
	zone         TEXT NOT NULL,
	local_time   TEXT NOT NULL,
	anchor       TEXT NOT NULL,
	recurrence   TEXT NOT NULL DEFAULT '',
	context      TEXT NOT NULL DEFAULT '',
	created_turn TEXT NOT NULL DEFAULT '',
	created_ts   INTEGER NOT NULL,
	updated_ts   INTEGER NOT NULL,
	last_run_ts  INTEGER NOT NULL DEFAULT 0,
	runs         INTEGER NOT NULL DEFAULT 0,
	state        TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS most_muxai_followup_due_idx ON most_muxai_followup(state, due_ts);
`

// ErrNotFound is an unknown follow-up, or one in another profile.
var ErrNotFound = errors.New("no such follow-up")

// ErrConflict is a write that lost a race: the follow-up ran, changed or was cancelled meanwhile.
var ErrConflict = errors.New("the follow-up changed; reload it")

// sqlStore persists follow-ups in the Store's database.
type sqlStore struct{ db *sql.DB }

const cols = `id, profile, instruction, due_ts, zone, local_time, anchor, recurrence, context,
	created_turn, created_ts, updated_ts, last_run_ts, runs, state`

type scanner interface{ Scan(...any) error }

func scan(sc scanner) (Followup, error) {
	var f Followup
	var rec, ctxRefs string
	if err := sc.Scan(&f.ID, &f.Profile, &f.Instruction, &f.DueTS, &f.Zone, &f.Local, &f.Anchor, &rec, &ctxRefs,
		&f.CreatedTurn, &f.CreatedTS, &f.UpdatedTS, &f.LastRunTS, &f.Runs, &f.State); err != nil {
		return Followup{}, err
	}
	if rec != "" {
		var r Repeat
		if err := json.Unmarshal([]byte(rec), &r); err != nil {
			return Followup{}, err
		}
		f.Repeat = &r
	}
	if ctxRefs != "" {
		if err := json.Unmarshal([]byte(ctxRefs), &f.Context); err != nil {
			return Followup{}, err
		}
	}
	return f, nil
}

func encode(f Followup) (rec, ctxRefs string) {
	if f.Repeat != nil {
		b, _ := json.Marshal(f.Repeat)
		rec = string(b)
	}
	if !f.Context.empty() {
		b, _ := json.Marshal(f.Context)
		ctxRefs = string(b)
	}
	return rec, ctxRefs
}

func (s *sqlStore) insert(ctx context.Context, f Followup, maxActive int) error {
	rec, ctxRefs := encode(f)
	// The cap is checked in the same statement, so two saves at once cannot both pass it.
	res, err := s.db.ExecContext(ctx, `INSERT INTO most_muxai_followup (`+cols+`)
		SELECT ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?
		WHERE (SELECT COUNT(*) FROM most_muxai_followup WHERE state = ?) < ?`,
		f.ID, f.Profile, f.Instruction, f.DueTS, f.Zone, f.Local, f.Anchor, rec, ctxRefs,
		f.CreatedTurn, f.CreatedTS, f.UpdatedTS, f.LastRunTS, f.Runs, f.State, StateActive, maxActive)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return errTooMany
	}
	return nil
}

func (s *sqlStore) get(ctx context.Context, id string) (Followup, error) {
	f, err := scan(s.db.QueryRowContext(ctx, `SELECT `+cols+` FROM most_muxai_followup WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Followup{}, ErrNotFound
	}
	return f, err
}

func (s *sqlStore) query(ctx context.Context, where string, args ...any) ([]Followup, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+cols+` FROM most_muxai_followup WHERE `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Followup
	for rows.Next() {
		f, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// update replaces a follow-up's schedule and text if it is still active at the due time and run
// count it was read with. The run count and due time make it a compare-and-swap against a run.
func (s *sqlStore) update(ctx context.Context, f Followup, prevDue int64, prevRuns int) error {
	rec, ctxRefs := encode(f)
	res, err := s.db.ExecContext(ctx, `UPDATE most_muxai_followup SET instruction = ?, due_ts = ?, zone = ?,
		local_time = ?, anchor = ?, recurrence = ?, context = ?, updated_ts = ?, last_run_ts = ?, runs = ?, state = ?
		WHERE id = ? AND state = ? AND due_ts = ? AND runs = ?`,
		f.Instruction, f.DueTS, f.Zone, f.Local, f.Anchor, rec, ctxRefs, f.UpdatedTS, f.LastRunTS, f.Runs, f.State,
		f.ID, StateActive, prevDue, prevRuns)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrConflict
	}
	return nil
}

func (s *sqlStore) nextDue(ctx context.Context) (int64, error) {
	var due sql.NullInt64
	err := s.db.QueryRowContext(ctx, `SELECT MIN(due_ts) FROM most_muxai_followup WHERE state = ?`, StateActive).Scan(&due)
	return due.Int64, err
}

func (s *sqlStore) prune(ctx context.Context, before int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM most_muxai_followup WHERE state <> ? AND updated_ts < ?`, StateActive, before)
	return err
}
