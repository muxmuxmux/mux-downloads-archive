// Package loginseal keeps a network's login secrets out of the database (data-model.md "Secrets").
//
// bridgev2 stores each login's metadata as JSON in its user_login table, and a connector puts its
// session there: Google Chat's connector keeps the Google account's session cookies in it
// (chat-networks.md "Google Chat"). The connector cannot be changed, so the core's database
// connection rewrites every user_login write of a sealed network on its way to SQLite: a Sealer
// takes the secret values out of the metadata, keeps them in the secret store, and the row is
// written without them. The connector restores them when the login loads.
package loginseal

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
)

// Sealer keeps one network's login secrets outside the database.
type Sealer interface {
	// Seal is given the metadata JSON about to be written for a login and returns the JSON to
	// write instead, with its secrets kept elsewhere. An error stops the write.
	Seal(loginID string, metadata []byte) ([]byte, error)
	// Forget drops a deleted login's secrets.
	Forget(loginID string) error
}

// Registry holds the sealers of one database, by bridge ID.
type Registry struct {
	mu      sync.RWMutex
	sealers map[string]Sealer
}

// NewRegistry makes an empty registry.
func NewRegistry() *Registry { return &Registry{sealers: map[string]Sealer{}} }

// Set seals bridgeID's logins with s from now on; nil stops sealing them.
func (r *Registry) Set(bridgeID string, s Sealer) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if s == nil {
		delete(r.sealers, bridgeID)
	} else {
		r.sealers[bridgeID] = s
	}
}

func (r *Registry) get(bridgeID string) Sealer {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.sealers[bridgeID]
}

// Open opens a database pool through driverName's driver, with every connection's user_login writes
// passing through reg.
func Open(driverName, dsn string, reg *Registry) (*sql.DB, error) {
	c, err := NewConnector(driverName, dsn, reg)
	if err != nil {
		return nil, err
	}
	return sql.OpenDB(c), nil
}

// NewConnector returns the connector Open opens its pool with, for a caller that wraps it further.
func NewConnector(driverName, dsn string, reg *Registry) (driver.Connector, error) {
	probe, err := sql.Open(driverName, "")
	if err != nil {
		return nil, err
	}
	inner := probe.Driver()
	_ = probe.Close()
	return &connector{inner: inner, dsn: dsn, reg: reg}, nil
}

type connector struct {
	inner driver.Driver
	dsn   string
	reg   *Registry
}

func (c *connector) Connect(context.Context) (driver.Conn, error) {
	conn, err := c.inner.Open(c.dsn)
	if err != nil {
		return nil, err
	}
	return &sealConn{Conn: conn, reg: c.reg}, nil
}

func (c *connector) Driver() driver.Driver { return c.inner }

// The writes bridgev2 makes to user_login (mautrix bridgev2/database/userlogin.go): insert and
// update take bridge_id, user_mxid, id, remote_name, remote_profile, space_room and metadata as $1
// to $7; delete takes bridge_id and id.
const (
	argBridge   = 0
	argLoginID  = 2
	argMetadata = 6
)

type writeKind int

const (
	writeNone writeKind = iota
	writeUpsert
	writeDelete
	writeUnknown
)

// writesUserLogin matches any statement whose target is the user_login table.
var writesUserLogin = regexp.MustCompile(`(?i)^(INSERT( OR \w+)? INTO|REPLACE INTO|UPDATE( OR \w+)?|DELETE FROM) user_login\b`)

func kindOf(query string) writeKind {
	if !strings.Contains(query, "user_login") {
		return writeNone
	}
	// dbutil hands SQLite its $1 placeholders as ?1.
	q := strings.Join(strings.Fields(query), " ")
	if strings.Contains(q, "?") {
		b := []byte(q)
		for i := 0; i+1 < len(b); i++ {
			if b[i] == '?' && b[i+1] >= '0' && b[i+1] <= '9' {
				b[i] = '$'
			}
		}
		q = string(b)
	}
	switch {
	case strings.HasPrefix(q, "INSERT INTO user_login (bridge_id, user_mxid, id, remote_name, remote_profile, space_room, metadata) VALUES ($1, $2, $3, $4, $5, $6, $7)"),
		q == "UPDATE user_login SET remote_name=$4, remote_profile=$5, space_room=$6, metadata=$7 WHERE bridge_id=$1 AND user_mxid=$2 AND id=$3":
		return writeUpsert
	case q == "DELETE FROM user_login WHERE bridge_id=$1 AND id=$2":
		return writeDelete
	case writesUserLogin.MatchString(q):
		// A write this package does not know: refused for sealed bridges (see seal).
		return writeUnknown
	}
	return writeNone
}

// ErrUnknownWrite stops a user_login write of a sealed network whose shape this package does not
// know, which could carry the login's secrets into the database.
var ErrUnknownWrite = errors.New("loginseal: unrecognised write to user_login of a sealed network")

func asString(v driver.Value) (string, bool) {
	switch s := v.(type) {
	case string:
		return s, true
	case []byte:
		return string(s), true
	}
	return "", false
}

// seal returns the arguments to write in place of args.
func (c *sealConn) seal(query string, args []driver.NamedValue) ([]driver.NamedValue, error) {
	kind := kindOf(query)
	if kind == writeNone || len(args) == 0 {
		return args, nil
	}
	if kind == writeUnknown {
		for _, a := range args {
			if v, ok := asString(a.Value); ok && c.reg.get(v) != nil {
				return nil, ErrUnknownWrite
			}
		}
		return args, nil
	}
	bridgeID, _ := asString(args[argBridge].Value)
	s := c.reg.get(bridgeID)
	if s == nil {
		return args, nil
	}
	switch kind {
	case writeDelete:
		if len(args) < 2 {
			return nil, ErrUnknownWrite
		}
		loginID, _ := asString(args[1].Value)
		if err := s.Forget(loginID); err != nil {
			return nil, fmt.Errorf("loginseal: forget %s login: %w", bridgeID, err)
		}
		return args, nil
	case writeUpsert:
		if len(args) <= argMetadata {
			return nil, ErrUnknownWrite
		}
		loginID, _ := asString(args[argLoginID].Value)
		meta, ok := asString(args[argMetadata].Value)
		if !ok || meta == "" {
			return args, nil
		}
		sealed, err := s.Seal(loginID, []byte(meta))
		if err != nil {
			return nil, fmt.Errorf("loginseal: seal %s login: %w", bridgeID, err)
		}
		out := append([]driver.NamedValue(nil), args...)
		out[argMetadata].Value = string(sealed)
		return out, nil
	}
	return nil, ErrUnknownWrite
}

// sealConn passes everything to the driver's connection, rewriting user_login writes on the way.
type sealConn struct {
	driver.Conn
	reg *Registry
}

var (
	_ driver.ExecerContext      = (*sealConn)(nil)
	_ driver.QueryerContext     = (*sealConn)(nil)
	_ driver.ConnPrepareContext = (*sealConn)(nil)
	_ driver.ConnBeginTx        = (*sealConn)(nil)
	_ driver.Pinger             = (*sealConn)(nil)
)

func (c *sealConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	ex, ok := c.Conn.(driver.ExecerContext)
	if !ok {
		return nil, driver.ErrSkip
	}
	args, err := c.seal(query, args)
	if err != nil {
		return nil, err
	}
	return ex.ExecContext(ctx, query, args)
}

func (c *sealConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	q, ok := c.Conn.(driver.QueryerContext)
	if !ok {
		return nil, driver.ErrSkip
	}
	// A query that writes (an UPSERT ... RETURNING) is sealed the same way.
	args, err := c.seal(query, args)
	if err != nil {
		return nil, err
	}
	return q.QueryContext(ctx, query, args)
}

func (c *sealConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	var st driver.Stmt
	var err error
	if p, ok := c.Conn.(driver.ConnPrepareContext); ok {
		st, err = p.PrepareContext(ctx, query)
	} else {
		st, err = c.Conn.Prepare(query)
	}
	if err != nil || kindOf(query) == writeNone {
		return st, err
	}
	return &sealStmt{Stmt: st, conn: c, query: query}, nil
}

func (c *sealConn) Prepare(query string) (driver.Stmt, error) {
	return c.PrepareContext(context.Background(), query)
}

func (c *sealConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	if b, ok := c.Conn.(driver.ConnBeginTx); ok {
		return b.BeginTx(ctx, opts)
	}
	//lint:ignore SA1019 the fallback database/sql itself uses
	return c.Conn.Begin() //nolint:staticcheck
}

func (c *sealConn) Ping(ctx context.Context) error {
	if p, ok := c.Conn.(driver.Pinger); ok {
		return p.Ping(ctx)
	}
	return nil
}

func (c *sealConn) ResetSession(ctx context.Context) error {
	if r, ok := c.Conn.(driver.SessionResetter); ok {
		return r.ResetSession(ctx)
	}
	return nil
}

func (c *sealConn) IsValid() bool {
	if v, ok := c.Conn.(driver.Validator); ok {
		return v.IsValid()
	}
	return true
}

// sealStmt seals the arguments of a prepared user_login write.
type sealStmt struct {
	driver.Stmt
	conn  *sealConn
	query string
}

func (s *sealStmt) ExecContext(ctx context.Context, args []driver.NamedValue) (driver.Result, error) {
	args, err := s.conn.seal(s.query, args)
	if err != nil {
		return nil, err
	}
	if ex, ok := s.Stmt.(driver.StmtExecContext); ok {
		return ex.ExecContext(ctx, args)
	}
	return nil, errors.New("loginseal: the driver's statement has no ExecContext")
}

func (s *sealStmt) QueryContext(ctx context.Context, args []driver.NamedValue) (driver.Rows, error) {
	args, err := s.conn.seal(s.query, args)
	if err != nil {
		return nil, err
	}
	if q, ok := s.Stmt.(driver.StmtQueryContext); ok {
		return q.QueryContext(ctx, args)
	}
	return nil, errors.New("loginseal: the driver's statement has no QueryContext")
}
