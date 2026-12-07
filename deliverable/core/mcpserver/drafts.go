package mcpserver

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// Draft is a local draft owned by one client or agent session (mcp-server.md "Tool catalog"). It
// never reaches a provider; the user can send it from Mux.
type Draft struct {
	ID       int64     `json:"draft_id"`
	Profile  string    `json:"profile_id"`
	Kind     string    `json:"kind"` // "message" or "email"
	RouteRef string    `json:"route_ref,omitempty"`
	Subject  string    `json:"subject,omitempty"`
	Body     string    `json:"body"`
	Revision int64     `json:"revision"`
	Created  time.Time `json:"created"`
	Updated  time.Time `json:"updated"`
}

// ErrRevision is a stale expected revision.
var ErrRevision = errors.New("the draft changed; read it again")

const draftsSchema = `
CREATE TABLE IF NOT EXISTS mcp_draft (
	id         INTEGER PRIMARY KEY,
	owner      TEXT NOT NULL,
	profile    TEXT NOT NULL,
	kind       TEXT NOT NULL,
	route_ref  TEXT NOT NULL DEFAULT '',
	subject    TEXT NOT NULL DEFAULT '',
	body       TEXT NOT NULL,
	revision   INTEGER NOT NULL DEFAULT 1,
	created_ts INTEGER NOT NULL,
	updated_ts INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS mcp_draft_owner ON mcp_draft(owner, profile, id);
`

// MaxDraftsPerOwner bounds each owner's drafts.
const MaxDraftsPerOwner = 50

func (d *DB) ensureDrafts(ctx context.Context) error {
	_, err := d.sql.ExecContext(ctx, draftsSchema)
	return err
}

// Drafts lists an owner's drafts in a profile, newest first, after the given ID (0 = start).
func (d *DB) Drafts(ctx context.Context, owner, profile, kind string, afterID int64, limit int) ([]*Draft, error) {
	q := `SELECT id, profile, kind, route_ref, subject, body, revision, created_ts, updated_ts FROM mcp_draft
		WHERE owner = ? AND profile = ? AND (? = '' OR kind = ?) AND (? = 0 OR id < ?) ORDER BY id DESC LIMIT ?`
	rows, err := d.sql.QueryContext(ctx, q, owner, profile, kind, kind, afterID, afterID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Draft{}
	for rows.Next() {
		dr, err := scanDraft(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, dr)
	}
	return out, rows.Err()
}

func scanDraft(row interface{ Scan(...any) error }) (*Draft, error) {
	var dr Draft
	var created, updated int64
	if err := row.Scan(&dr.ID, &dr.Profile, &dr.Kind, &dr.RouteRef, &dr.Subject, &dr.Body, &dr.Revision, &created, &updated); err != nil {
		return nil, err
	}
	dr.Created, dr.Updated = msTime(created), msTime(updated)
	return &dr, nil
}

// Draft returns one of an owner's drafts, or nil.
func (d *DB) Draft(ctx context.Context, owner, profile string, id int64) (*Draft, error) {
	dr, err := scanDraft(d.sql.QueryRowContext(ctx, `SELECT id, profile, kind, route_ref, subject, body, revision, created_ts,
		updated_ts FROM mcp_draft WHERE owner = ? AND profile = ? AND id = ?`, owner, profile, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return dr, err
}

// SaveDraft creates a draft (ID 0) or replaces one at the expected revision.
func (d *DB) SaveDraft(ctx context.Context, owner string, dr *Draft, expected int64, now time.Time) (*Draft, error) {
	if dr.ID == 0 {
		var n int
		_ = d.sql.QueryRowContext(ctx, `SELECT COUNT(*) FROM mcp_draft WHERE owner = ?`, owner).Scan(&n)
		if n >= MaxDraftsPerOwner {
			return nil, errors.New("too many drafts; delete some first")
		}
		res, err := d.sql.ExecContext(ctx, `INSERT INTO mcp_draft (owner, profile, kind, route_ref, subject, body, revision,
			created_ts, updated_ts) VALUES (?, ?, ?, ?, ?, ?, 1, ?, ?)`, owner, dr.Profile, dr.Kind, dr.RouteRef, dr.Subject, dr.Body,
			timeMS(now), timeMS(now))
		if err != nil {
			return nil, err
		}
		id, _ := res.LastInsertId()
		return d.Draft(ctx, owner, dr.Profile, id)
	}
	res, err := d.sql.ExecContext(ctx, `UPDATE mcp_draft SET kind = ?, route_ref = ?, subject = ?, body = ?, revision = revision + 1,
		updated_ts = ? WHERE owner = ? AND profile = ? AND id = ? AND revision = ?`, dr.Kind, dr.RouteRef, dr.Subject, dr.Body,
		timeMS(now), owner, dr.Profile, dr.ID, expected)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, ErrRevision
	}
	return d.Draft(ctx, owner, dr.Profile, dr.ID)
}

// DeleteDraft deletes an owner's draft at the expected revision.
func (d *DB) DeleteDraft(ctx context.Context, owner, profile string, id, expected int64) error {
	res, err := d.sql.ExecContext(ctx, `DELETE FROM mcp_draft WHERE owner = ? AND profile = ? AND id = ? AND revision = ?`,
		owner, profile, id, expected)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrRevision
	}
	return nil
}

// DeleteOwnerDrafts removes every draft of an owner (client deletion).
func (d *DB) DeleteOwnerDrafts(ctx context.Context, owner string) error {
	_, err := d.sql.ExecContext(ctx, `DELETE FROM mcp_draft WHERE owner = ?`, owner)
	return err
}

// DB returns the server database for host-owned tools (drafts).
func (s *Server) DB() *DB { return s.db }

func (d *DB) deleteProfileDrafts(ctx context.Context, profileID string) error {
	_, err := d.sql.ExecContext(ctx, `DELETE FROM mcp_draft WHERE profile = ?`, profileID)
	return err
}
