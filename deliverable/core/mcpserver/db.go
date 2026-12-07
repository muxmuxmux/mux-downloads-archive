// Package mcpserver is the network-facing Mux MCP server (mcp-server.md): MCP Streamable HTTP over
// TLS, bearer and OAuth authentication for named clients, client management, the per-client
// activity log and the audit. It reaches data only through the shared tool broker's mux registry.
//
// Its state lives in its own database (mcp.db) beside the main Store, so client transcripts and
// the audit stay out of backups, exports, search and Graph.
package mcpserver

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	tb "most/core/toolbroker"
)

const schemaVersion = 1

const schemaV1 = `
CREATE TABLE IF NOT EXISTS mcp_meta (key TEXT PRIMARY KEY, value TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS mcp_client (
	id          TEXT PRIMARY KEY,
	name        TEXT NOT NULL,
	kind        TEXT NOT NULL DEFAULT 'bearer',
	grant_json  TEXT NOT NULL,
	created_ts  INTEGER NOT NULL,
	expires_ts  INTEGER NOT NULL DEFAULT 0,
	last_used   INTEGER NOT NULL DEFAULT 0,
	epoch       INTEGER NOT NULL DEFAULT 1,
	revoked     INTEGER NOT NULL DEFAULT 0,
	oauth_app   TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS mcp_activity (
	id         INTEGER PRIMARY KEY,
	client_id  TEXT NOT NULL,
	ts         INTEGER NOT NULL,
	entry_json TEXT NOT NULL,
	bytes      INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS mcp_activity_client ON mcp_activity(client_id, id);
CREATE TABLE IF NOT EXISTS mcp_audit (
	id         INTEGER PRIMARY KEY,
	ts         INTEGER NOT NULL,
	entry_json TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS mcp_oauth_app (
	id            TEXT PRIMARY KEY,
	name          TEXT NOT NULL,
	redirect_json TEXT NOT NULL,
	created_ts    INTEGER NOT NULL
);
`

// DB is the server's private database.
type DB struct {
	sql *sql.DB
}

// OpenDB opens (and creates) the server database with driver at path.
func OpenDB(ctx context.Context, driver, path string) (*DB, error) {
	db, err := sql.Open(driver, path)
	if err != nil {
		return nil, err
	}
	d := &DB{sql: db}
	if err := d.upgrade(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	return d, nil
}

// Close closes the database.
func (d *DB) Close() error { return d.sql.Close() }

func (d *DB) upgrade(ctx context.Context) error {
	if _, err := d.sql.ExecContext(ctx, schemaV1); err != nil {
		return fmt.Errorf("mcp schema: %w", err)
	}
	if err := d.ensureDrafts(ctx); err != nil {
		return fmt.Errorf("mcp drafts schema: %w", err)
	}
	_, err := d.sql.ExecContext(ctx, `INSERT INTO mcp_meta (key, value) VALUES ('schema', ?) ON CONFLICT DO NOTHING`, fmt.Sprint(schemaVersion))
	return err
}

func (d *DB) meta(ctx context.Context, key string) (string, error) {
	var v string
	err := d.sql.QueryRowContext(ctx, `SELECT value FROM mcp_meta WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

func (d *DB) setMeta(ctx context.Context, key, value string) error {
	_, err := d.sql.ExecContext(ctx, `INSERT INTO mcp_meta (key, value) VALUES (?, ?)
		ON CONFLICT (key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}

// Client is one named MCP client. It never carries its credential.
type Client struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Kind      string    `json:"kind"` // "bearer" or "oauth"
	Grant     tb.Grant  `json:"grant"`
	Created   time.Time `json:"created"`
	Expires   time.Time `json:"expires,omitzero"`
	LastUsed  time.Time `json:"last_used,omitzero"`
	Epoch     int64     `json:"epoch"`
	Revoked   bool      `json:"revoked"`
	OAuthApp  string    `json:"oauth_app,omitempty"`
	Connected bool      `json:"connected"`
}

func msTime(ms int64) time.Time {
	if ms == 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms)
}

func timeMS(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

func (d *DB) clients(ctx context.Context, where string, args ...any) ([]*Client, error) {
	rows, err := d.sql.QueryContext(ctx, `SELECT id, name, kind, grant_json, created_ts, expires_ts, last_used, epoch,
		revoked, oauth_app FROM mcp_client `+where+` ORDER BY created_ts, id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Client
	for rows.Next() {
		var c Client
		var g string
		var created, expires, last int64
		if err := rows.Scan(&c.ID, &c.Name, &c.Kind, &g, &created, &expires, &last, &c.Epoch, &c.Revoked, &c.OAuthApp); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(g), &c.Grant); err != nil {
			return nil, err
		}
		c.Created, c.Expires, c.LastUsed = msTime(created), msTime(expires), msTime(last)
		out = append(out, &c)
	}
	return out, rows.Err()
}

func (d *DB) client(ctx context.Context, id string) (*Client, error) {
	cs, err := d.clients(ctx, `WHERE id = ?`, id)
	if err != nil || len(cs) == 0 {
		return nil, err
	}
	return cs[0], nil
}

func (d *DB) putClient(ctx context.Context, c *Client) error {
	g, err := json.Marshal(c.Grant)
	if err != nil {
		return err
	}
	_, err = d.sql.ExecContext(ctx, `INSERT INTO mcp_client (id, name, kind, grant_json, created_ts, expires_ts, last_used,
		epoch, revoked, oauth_app) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET name = excluded.name, grant_json = excluded.grant_json,
		expires_ts = excluded.expires_ts, last_used = excluded.last_used, epoch = excluded.epoch,
		revoked = excluded.revoked`,
		c.ID, c.Name, c.Kind, string(g), timeMS(c.Created), timeMS(c.Expires), timeMS(c.LastUsed), c.Epoch, c.Revoked, c.OAuthApp)
	return err
}

func (d *DB) touchClient(ctx context.Context, id string, t time.Time) error {
	_, err := d.sql.ExecContext(ctx, `UPDATE mcp_client SET last_used = ? WHERE id = ?`, timeMS(t), id)
	return err
}

func (d *DB) deleteClient(ctx context.Context, id string) error {
	tx, err := d.sql.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, q := range []string{`DELETE FROM mcp_client WHERE id = ?`, `DELETE FROM mcp_activity WHERE client_id = ?`} {
		if _, err := tx.ExecContext(ctx, q, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}
