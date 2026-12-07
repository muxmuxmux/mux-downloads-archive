package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// User labels on threads (views.md "Labels"). A label names whole threads by their stable thread
// keys, so a labelled person keeps the label through merges and splits.

// LabelColors is the fixed palette a label's colour is chosen from.
var LabelColors = []string{"red", "orange", "yellow", "green", "teal", "blue", "purple", "gray"}

// Label is one user label.
type Label struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Color   string `json:"color"`
	Threads int    `json:"threads"`
}

func validLabel(name, color string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", errors.New("a label needs a name")
	}
	if len([]rune(name)) > 40 {
		return "", errors.New("a label name is at most 40 characters")
	}
	for _, c := range LabelColors {
		if c == color {
			return name, nil
		}
	}
	return "", errors.New("unknown label colour")
}

func (s *Store) labelNameTaken(ctx context.Context, name string, except int64) (bool, error) {
	var n int
	err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM most_label WHERE lower(name) = lower(?) AND id <> ?`, name, except).Scan(&n)
	return n > 0, err
}

// CreateLabel adds a label. Names are unique, ignoring case.
func (s *Store) CreateLabel(ctx context.Context, name, color string) (*Label, error) {
	name, err := validLabel(name, color)
	if err != nil {
		return nil, err
	}
	if taken, err := s.labelNameTaken(ctx, name, 0); err != nil {
		return nil, err
	} else if taken {
		return nil, errors.New("a label with that name exists")
	}
	ts := now()
	res, err := s.DB.ExecContext(ctx, `INSERT INTO most_label (name, color, created_ts, updated_ts) VALUES (?, ?, ?, ?)`, name, color, ts, ts)
	if err != nil {
		return nil, err
	}
	id, _ := res.LastInsertId()
	return &Label{ID: id, Name: name, Color: color}, nil
}

// UpdateLabel renames and recolours a label.
func (s *Store) UpdateLabel(ctx context.Context, id int64, name, color string) error {
	name, err := validLabel(name, color)
	if err != nil {
		return err
	}
	if taken, err := s.labelNameTaken(ctx, name, id); err != nil {
		return err
	} else if taken {
		return errors.New("a label with that name exists")
	}
	res, err := s.DB.ExecContext(ctx, `UPDATE most_label SET name = ?, color = ?, updated_ts = ? WHERE id = ?`, name, color, now(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errors.New("no such label")
	}
	return nil
}

// DeleteLabel deletes a label and takes it off every thread.
func (s *Store) DeleteLabel(ctx context.Context, id int64) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err = tx.ExecContext(ctx, `DELETE FROM most_label_thread WHERE label_id = ?`, id); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM most_label WHERE id = ?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

// GetLabel returns one label, or nil.
func (s *Store) GetLabel(ctx context.Context, id int64) (*Label, error) {
	var l Label
	err := s.DB.QueryRowContext(ctx, `SELECT id, name, color FROM most_label WHERE id = ?`, id).Scan(&l.ID, &l.Name, &l.Color)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &l, err
}

// ListLabels returns every label by name, with how many threads on this device carry it.
func (s *Store) ListLabels(ctx context.Context) ([]*Label, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id, name, color FROM most_label ORDER BY lower(name), id`)
	if err != nil {
		return nil, err
	}
	out := []*Label{}
	for rows.Next() {
		var l Label
		if err = rows.Scan(&l.ID, &l.Name, &l.Color); err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, &l)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return nil, err
	}
	byThread, err := s.ThreadLabels(ctx)
	if err != nil {
		return nil, err
	}
	counts := map[int64]int{}
	for _, ids := range byThread {
		for _, id := range ids {
			counts[id]++
		}
	}
	for _, l := range out {
		l.Threads = counts[l.ID]
	}
	return out, nil
}

// ThreadLabels maps each labelled local thread ID to its label IDs, in label order.
func (s *Store) ThreadLabels(ctx context.Context) (map[string][]int64, error) {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT lt.thread_key, lt.label_id FROM most_label_thread lt JOIN most_label l ON l.id = lt.label_id
		ORDER BY lower(l.name), l.id`)
	if err != nil {
		return nil, err
	}
	type row struct {
		key string
		id  int64
	}
	var all []row
	for rows.Next() {
		var r row
		if err = rows.Scan(&r.key, &r.id); err != nil {
			rows.Close()
			return nil, err
		}
		all = append(all, r)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return nil, err
	}
	res := s.resolver()
	out := map[string][]int64{}
	for _, r := range all {
		tid, err := res.resolve(ctx, r.key)
		if err != nil {
			return nil, err
		}
		if tid == "" {
			continue
		}
		dup := false
		for _, id := range out[tid] {
			dup = dup || id == r.id
		}
		if !dup {
			out[tid] = append(out[tid], r.id)
		}
	}
	return out, nil
}

// SetThreadLabels makes labelIDs exactly the thread's labels.
func (s *Store) SetThreadLabels(ctx context.Context, threadID string, labelIDs []int64) error {
	keys, err := s.keysOf(ctx, "most_label_thread", threadID, false)
	if err != nil {
		return err
	}
	key := ""
	if len(keys) > 0 {
		key = keys[0]
	} else if key, err = s.ThreadKeyFor(ctx, threadID); err != nil {
		return err
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	want := map[int64]bool{}
	for _, id := range labelIDs {
		want[id] = true
	}
	// Every key that names the thread loses the labels no longer wanted.
	for _, k := range keys {
		rows, err := tx.QueryContext(ctx, `SELECT label_id FROM most_label_thread WHERE thread_key = ?`, k)
		if err != nil {
			return err
		}
		var have []int64
		for rows.Next() {
			var id int64
			if err = rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			have = append(have, id)
		}
		rows.Close()
		for _, id := range have {
			if !want[id] {
				if _, err = tx.ExecContext(ctx, `DELETE FROM most_label_thread WHERE thread_key = ? AND label_id = ?`, k, id); err != nil {
					return err
				}
			}
		}
	}
	ts := now()
	for id := range want {
		res, err := tx.ExecContext(ctx, `INSERT INTO most_label_thread (label_id, thread_key, added_ts)
			SELECT id, ?, ? FROM most_label WHERE id = ? ON CONFLICT DO NOTHING`, key, ts, id)
		if err != nil {
			return err
		}
		_ = res
	}
	return tx.Commit()
}
