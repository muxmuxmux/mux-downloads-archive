// Package writegate queues a database pool's writers in the process, first come first served,
// instead of leaving them to race for SQLite's write lock.
//
// most.db is one SQLite file shared by every bridge and the store through one pool of several
// connections. SQLite lets one connection write at a time, and a connection that finds the lock
// taken polls for it (busy_timeout) with growing sleeps rather than waiting in a queue. While the
// bridges catch up after the phone was offline, some connection almost always holds the lock, the
// one that just committed often takes it again before a sleeping poller wakes, and a write that
// keeps losing for the whole busy timeout fails with "database is locked". The gate puts one
// connection at a time into a write, in arrival order, so the busy timeout only covers other
// processes and handles.
//
// A transaction holds the gate from BEGIN to COMMIT or ROLLBACK (the pool begins every
// transaction IMMEDIATE, so each one takes the write lock). Outside a transaction, a statement that
// may write holds it until it finishes; reads never wait for it.
package writegate

import (
	"context"
	"database/sql/driver"
	"errors"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/petermattis/goid"
)

// DefaultMaxWait is how long a writer waits for the gate before it goes on without it and leaves
// the wait to SQLite's busy timeout.
const DefaultMaxWait = 30 * time.Second

// Gate admits one writer at a time.
type Gate struct {
	// MaxWait bounds the wait for the gate. A writer that waited this long goes on without it, so
	// a holder that never finishes delays writes instead of stopping them.
	MaxWait time.Duration
	// OnLongHold, when set, is told about every hold of at least LongHold: how long the gate was
	// held and the first caller outside the database layers that took it.
	OnLongHold func(held time.Duration, caller string)
	LongHold   time.Duration

	slot  chan struct{}
	mu    sync.Mutex
	owner int64 // goroutine holding the gate, 0 if none
	since time.Time
	pcs   [24]uintptr
	npcs  int
}

// New returns an open gate.
func New() *Gate { return &Gate{MaxWait: DefaultMaxWait, slot: make(chan struct{}, 1)} }

// acquire waits for the gate. held reports whether it was taken: a goroutine that already holds
// it (a write outside its own transaction) and a writer that waited MaxWait go on without it.
func (g *Gate) acquire(ctx context.Context) (held bool, err error) {
	id := goid.Get()
	g.mu.Lock()
	reentrant := g.owner == id
	g.mu.Unlock()
	if reentrant {
		return false, nil
	}
	select {
	case g.slot <- struct{}{}:
	default:
		timer := time.NewTimer(g.MaxWait)
		defer timer.Stop()
		// Blocked senders on a channel are served in arrival order.
		select {
		case g.slot <- struct{}{}:
		case <-ctx.Done():
			return false, ctx.Err()
		case <-timer.C:
			return false, nil
		}
	}
	g.mu.Lock()
	g.owner = id
	g.since = time.Now()
	if g.OnLongHold != nil {
		g.npcs = runtime.Callers(2, g.pcs[:])
	}
	g.mu.Unlock()
	return true, nil
}

func (g *Gate) release() {
	g.mu.Lock()
	g.owner = 0
	held := time.Since(g.since)
	var pcs []uintptr
	if g.OnLongHold != nil && held >= g.LongHold {
		pcs = append(pcs, g.pcs[:g.npcs]...)
	}
	g.mu.Unlock()
	<-g.slot
	if pcs != nil {
		g.OnLongHold(held, callerOf(pcs))
	}
}

// infrastructure holds the packages a hold passes through on its way to the gate.
var infrastructure = []string{"database/sql.", "most/core/loginseal.", "go.mau.fi/util/dbutil.", "github.com/mattn/go-sqlite3.", "runtime."}

// callerOf names the first frame outside the database layers.
func callerOf(pcs []uintptr) string {
	frames := runtime.CallersFrames(pcs)
	for {
		f, more := frames.Next()
		outside := f.Function != "" && filepath.Base(f.File) != "writegate.go"
		for _, prefix := range infrastructure {
			if strings.HasPrefix(f.Function, prefix) {
				outside = false
				break
			}
		}
		if outside {
			return f.Function + " " + filepath.Base(f.File) + ":" + strconv.Itoa(f.Line)
		}
		if !more {
			return "unknown"
		}
	}
}

// Connector returns a connector whose connections pass their writes through g.
func (g *Gate) Connector(inner driver.Connector) driver.Connector {
	return &connector{inner: inner, gate: g}
}

type connector struct {
	inner driver.Connector
	gate  *Gate
}

func (c *connector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.inner.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return &gatedConn{Conn: conn, gate: c.gate}, nil
}

func (c *connector) Driver() driver.Driver { return c.inner.Driver() }

var leadingComments = regexp.MustCompile(`^(\s+|--[^\n]*(\n|$)|/\*(?s:.*?)\*/)+`)
var writeKeyword = regexp.MustCompile(`(?i)\b(INSERT|UPDATE|DELETE|REPLACE)\b`)

// mayWrite reports whether a query may write. A read it gets wrong only waits; a write it gets
// wrong goes to SQLite's busy timeout as it would without the gate.
func mayWrite(query string) bool {
	q := leadingComments.ReplaceAllString(query, "")
	word := q
	if i := strings.IndexFunc(q, func(r rune) bool { return !('a' <= r && r <= 'z' || 'A' <= r && r <= 'Z') }); i >= 0 {
		word = q[:i]
	}
	switch strings.ToUpper(word) {
	case "SELECT", "VALUES", "EXPLAIN":
		return false
	case "WITH":
		return writeKeyword.MatchString(q)
	case "PRAGMA":
		return strings.Contains(q, "=")
	}
	return true
}

// gatedConn is one pooled connection. database/sql uses a connection from one goroutine at a time, so
// inTx needs no lock.
type gatedConn struct {
	driver.Conn
	gate *Gate
	inTx bool
}

var (
	_ driver.ExecerContext      = (*gatedConn)(nil)
	_ driver.QueryerContext     = (*gatedConn)(nil)
	_ driver.ConnPrepareContext = (*gatedConn)(nil)
	_ driver.ConnBeginTx        = (*gatedConn)(nil)
	_ driver.Pinger             = (*gatedConn)(nil)
	_ driver.SessionResetter    = (*gatedConn)(nil)
	_ driver.Validator          = (*gatedConn)(nil)
)

// enter takes the gate for a statement outside a transaction that may write. The returned func
// gives it back, is safe to call more than once, and is nil when the gate was not taken.
func (c *gatedConn) enter(ctx context.Context, query string) (func(), error) {
	if c.inTx || !mayWrite(query) {
		return nil, nil
	}
	held, err := c.gate.acquire(ctx)
	if err != nil || !held {
		return nil, err
	}
	var once sync.Once
	return func() { once.Do(c.gate.release) }, nil
}

func (c *gatedConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	ex, ok := c.Conn.(driver.ExecerContext)
	if !ok {
		return nil, driver.ErrSkip
	}
	leave, err := c.enter(ctx, query)
	if err != nil {
		return nil, err
	}
	if leave != nil {
		defer leave()
	}
	return ex.ExecContext(ctx, query, args)
}

func (c *gatedConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	q, ok := c.Conn.(driver.QueryerContext)
	if !ok {
		return nil, driver.ErrSkip
	}
	leave, err := c.enter(ctx, query)
	if err != nil {
		return nil, err
	}
	rows, err := q.QueryContext(ctx, query, args)
	return wrapRows(rows, err, leave)
}

func (c *gatedConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	var st driver.Stmt
	var err error
	if p, ok := c.Conn.(driver.ConnPrepareContext); ok {
		st, err = p.PrepareContext(ctx, query)
	} else {
		st, err = c.Conn.Prepare(query)
	}
	if err != nil || !mayWrite(query) {
		return st, err
	}
	return &stmt{Stmt: st, conn: c, query: query}, nil
}

func (c *gatedConn) Prepare(query string) (driver.Stmt, error) {
	return c.PrepareContext(context.Background(), query)
}

func (c *gatedConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	held, err := c.gate.acquire(ctx)
	if err != nil {
		return nil, err
	}
	var t driver.Tx
	if b, ok := c.Conn.(driver.ConnBeginTx); ok {
		t, err = b.BeginTx(ctx, opts)
	} else {
		//lint:ignore SA1019 the fallback database/sql itself uses
		t, err = c.Conn.Begin() //nolint:staticcheck
	}
	if err != nil {
		if held {
			c.gate.release()
		}
		return nil, err
	}
	c.inTx = true
	return &tx{Tx: t, conn: c, held: held}, nil
}

func (c *gatedConn) Ping(ctx context.Context) error {
	if p, ok := c.Conn.(driver.Pinger); ok {
		return p.Ping(ctx)
	}
	return nil
}

func (c *gatedConn) ResetSession(ctx context.Context) error {
	if r, ok := c.Conn.(driver.SessionResetter); ok {
		return r.ResetSession(ctx)
	}
	return nil
}

func (c *gatedConn) IsValid() bool {
	if v, ok := c.Conn.(driver.Validator); ok {
		return v.IsValid()
	}
	return true
}

type tx struct {
	driver.Tx
	conn *gatedConn
	held bool
}

func (t *tx) end(err error) error {
	t.conn.inTx = false
	if t.held {
		t.held = false
		t.conn.gate.release()
	}
	return err
}

func (t *tx) Commit() error   { return t.end(t.Tx.Commit()) }
func (t *tx) Rollback() error { return t.end(t.Tx.Rollback()) }

// stmt gates a prepared statement that may write, when it runs outside a transaction.
type stmt struct {
	driver.Stmt
	conn  *gatedConn
	query string
}

func (s *stmt) ExecContext(ctx context.Context, args []driver.NamedValue) (driver.Result, error) {
	ex, ok := s.Stmt.(driver.StmtExecContext)
	if !ok {
		return nil, errors.New("writegate: the driver's statement has no ExecContext")
	}
	leave, err := s.conn.enter(ctx, s.query)
	if err != nil {
		return nil, err
	}
	if leave != nil {
		defer leave()
	}
	return ex.ExecContext(ctx, args)
}

func (s *stmt) QueryContext(ctx context.Context, args []driver.NamedValue) (driver.Rows, error) {
	q, ok := s.Stmt.(driver.StmtQueryContext)
	if !ok {
		return nil, errors.New("writegate: the driver's statement has no QueryContext")
	}
	leave, err := s.conn.enter(ctx, s.query)
	if err != nil {
		return nil, err
	}
	rows, err := q.QueryContext(ctx, args)
	return wrapRows(rows, err, leave)
}

// rows holds the gate until a writing query's rows are closed: SQLite keeps the write lock until
// the statement finishes.
type rows struct {
	driver.Rows
	leave func()
}

func wrapRows(r driver.Rows, err error, leave func()) (driver.Rows, error) {
	if leave == nil {
		return r, err
	}
	if err != nil {
		leave()
		return nil, err
	}
	return &rows{Rows: r, leave: leave}, nil
}

func (r *rows) Close() error {
	defer r.leave()
	return r.Rows.Close()
}
