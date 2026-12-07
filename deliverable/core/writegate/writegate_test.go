package writegate

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	_ "go.mau.fi/util/dbutil/litestream" // registers the sqlite3-fk-wal drivers
)

func TestMayWrite(t *testing.T) {
	for q, want := range map[string]bool{
		"SELECT 1":                                    false,
		"  \n\tselect * FROM portal":                  false,
		"-- note\nSELECT 1":                           false,
		"/* x */ SELECT 1":                            false,
		"VALUES (1)":                                  false,
		"EXPLAIN QUERY PLAN SELECT 1":                 false,
		"PRAGMA user_version":                         false,
		"PRAGMA user_version = 3":                     true,
		"WITH t AS (SELECT 1) SELECT * FROM t":        false,
		"WITH t AS (SELECT 1) INSERT INTO x SELECT 1": true,
		"\n\t\tINSERT INTO user_portal (a) VALUES (1) RETURNING a": true,
		"UPDATE portal SET name=$1":                                true,
		"DELETE FROM message":                                      true,
		"REPLACE INTO kv VALUES (1)":                               true,
		"CREATE TABLE t (a)":                                       true,
		"BEGIN":                                                    true,
	} {
		if got := mayWrite(q); got != want {
			t.Errorf("mayWrite(%q) = %v, want %v", q, got, want)
		}
	}
}

// busyConnector opens connections of the production driver with a given busy timeout.
type busyConnector struct {
	drv  driver.Driver
	dsn  string
	busy time.Duration
}

func (c *busyConnector) Connect(context.Context) (driver.Conn, error) {
	conn, err := c.drv.Open(c.dsn)
	if err != nil {
		return nil, err
	}
	st, err := conn.Prepare(fmt.Sprintf("PRAGMA busy_timeout = %d", c.busy.Milliseconds()))
	if err == nil {
		//lint:ignore SA1019 test-only setup on a raw driver connection
		_, err = st.Exec(nil) //nolint:staticcheck
		_ = st.Close()
	}
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	return conn, nil
}

func (c *busyConnector) Driver() driver.Driver { return c.drv }

// openPool opens a file database the way the core opens most.db (WAL, FULL sync, IMMEDIATE
// transactions, five connections), gated or not.
func openPool(t *testing.T, gate *Gate, busy time.Duration) *sql.DB {
	t.Helper()
	const drvName = "sqlite3-fk-wal-fullsync"
	probe, err := sql.Open(drvName, "")
	if err != nil {
		t.Fatal(err)
	}
	drv := probe.Driver()
	_ = probe.Close()
	var c driver.Connector = &busyConnector{drv: drv, dsn: "file:" + filepath.Join(t.TempDir(), "most.db") + "?_txlock=immediate", busy: busy}
	if gate != nil {
		c = gate.Connector(c)
	}
	db := sql.OpenDB(c)
	db.SetMaxOpenConns(5)
	db.SetMaxIdleConns(2)
	t.Cleanup(func() { _ = db.Close() })
	if _, err = db.Exec(`CREATE TABLE user_portal (bridge_id TEXT, portal_id TEXT, PRIMARY KEY (bridge_id, portal_id));
		CREATE TABLE receipt (bridge_id TEXT, portal_id TEXT, ts INTEGER, PRIMARY KEY (bridge_id, portal_id));
		CREATE TABLE message (id INTEGER PRIMARY KEY, body TEXT)`); err != nil {
		t.Fatal(err)
	}
	return db
}

// catchUp runs what the bridges do in the first minute after the phone was offline: one network
// backfills in back-to-back transactions while the others each make many small writes outside
// transactions (user portal rows, read receipts). It returns the writes that failed with
// "database is locked".
func catchUp(t *testing.T, db *sql.DB, flood time.Duration) []error {
	t.Helper()
	ctx := context.Background()
	stop := make(chan struct{})
	var wg sync.WaitGroup
	var mu sync.Mutex
	var locked []error
	fail := func(err error) {
		if err == nil {
			return
		}
		if !strings.Contains(err.Error(), "database is locked") {
			t.Error(err)
			return
		}
		mu.Lock()
		locked = append(locked, err)
		mu.Unlock()
	}

	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			tx, err := db.BeginTx(ctx, nil)
			if err != nil {
				fail(err)
				continue
			}
			for i := 0; i < 5; i++ {
				if _, err = tx.Exec(`INSERT INTO message (body) VALUES ('backfilled')`); err != nil {
					break
				}
			}
			time.Sleep(10 * time.Millisecond) // converting and storing the batch
			if err != nil {
				_ = tx.Rollback()
				fail(err)
			} else {
				fail(tx.Commit())
			}
		}
	}()

	var writes atomic.Int64
	for b := 0; b < 7; b++ {
		bridge := fmt.Sprintf("bridge%d", b)
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; ; i++ {
				select {
				case <-stop:
					return
				default:
				}
				portal := fmt.Sprintf("portal%d", i)
				var got string
				fail(db.QueryRowContext(ctx, `INSERT INTO user_portal (bridge_id, portal_id) VALUES ($1, $2)
					ON CONFLICT DO UPDATE SET portal_id=excluded.portal_id RETURNING portal_id`, bridge, portal).Scan(&got))
				_, err := db.ExecContext(ctx, `INSERT INTO receipt (bridge_id, portal_id, ts) VALUES ($1, $2, $3)
					ON CONFLICT DO UPDATE SET ts=excluded.ts`, bridge, portal, i)
				fail(err)
				writes.Add(2)
				time.Sleep(time.Millisecond)
			}
		}()
	}
	time.Sleep(flood)
	close(stop)
	wg.Wait()
	t.Logf("%d bridge writes, %d failed with database is locked", writes.Load(), len(locked))
	return locked
}

// TestCatchUpWritesWaitTheirTurn reproduces the startup catch-up with a busy timeout scaled down
// to keep the test short: without the gate, writers polling for the lock lose to the backfill
// until the timeout fails them; with it they queue and none fails.
func TestCatchUpWritesWaitTheirTurn(t *testing.T) {
	const busy, flood = 100 * time.Millisecond, 1500 * time.Millisecond
	t.Run("ungated", func(t *testing.T) {
		// The baseline only shows the failure the gate prevents; how often it fails depends on
		// the machine, so it is not asserted.
		catchUp(t, openPool(t, nil, busy), flood)
	})
	t.Run("gated", func(t *testing.T) {
		if locked := catchUp(t, openPool(t, New(), busy), flood); len(locked) > 0 {
			t.Fatalf("%d writes failed: %v", len(locked), locked[0])
		}
	})
}

func TestTransactionHoldsGateUntilItEnds(t *testing.T) {
	ctx := context.Background()
	db := openPool(t, New(), 5*time.Second)
	for _, end := range []func(*sql.Tx) error{(*sql.Tx).Commit, (*sql.Tx).Rollback} {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() {
			_, err := db.ExecContext(ctx, `INSERT INTO message (body) VALUES ('after')`)
			done <- err
		}()
		select {
		case err := <-done:
			t.Fatalf("a write outside the transaction ran while it was open: %v", err)
		case <-time.After(100 * time.Millisecond):
		}
		// Reads do not wait for the gate.
		var n int
		if err = db.QueryRowContext(ctx, `SELECT count(*) FROM message`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if err = end(tx); err != nil {
			t.Fatal(err)
		}
		if err = <-done; err != nil {
			t.Fatal(err)
		}
	}
}

func TestWaitEndsWithContextOrMaxWait(t *testing.T) {
	g := New()
	held, err := g.acquire(context.Background())
	if !held || err != nil {
		t.Fatalf("acquire = %v, %v", held, err)
	}
	// The holder's own goroutine goes on without the gate instead of waiting for itself.
	if held, err = g.acquire(context.Background()); held || err != nil {
		t.Fatalf("reentrant acquire = %v, %v", held, err)
	}

	result := make(chan error, 1)
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		_, err := g.acquire(ctx)
		result <- err
	}()
	cancel()
	if err = <-result; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled wait = %v", err)
	}

	g.MaxWait = 20 * time.Millisecond
	type res struct {
		held bool
		err  error
	}
	waited := make(chan res, 1)
	go func() {
		held, err := g.acquire(context.Background())
		waited <- res{held, err}
	}()
	if r := <-waited; r.held || r.err != nil {
		t.Fatalf("acquire after MaxWait = %v, %v", r.held, r.err)
	}

	g.release()
	go func() {
		held, err := g.acquire(context.Background())
		waited <- res{held, err}
	}()
	if r := <-waited; !r.held || r.err != nil {
		t.Fatalf("acquire after release = %v, %v", r.held, r.err)
	}
}

func TestLongHoldNamesTheCallerThatTookTheGate(t *testing.T) {
	ctx := context.Background()
	g := New()
	g.LongHold = 50 * time.Millisecond
	type report struct {
		held   time.Duration
		caller string
	}
	reports := make(chan report, 4)
	g.OnLongHold = func(held time.Duration, caller string) { reports <- report{held, caller} }
	db := openPool(t, g, 5*time.Second)
	for len(reports) > 0 {
		<-reports // the schema setup's own hold, if it was slow
	}

	quick, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = quick.Commit(); err != nil {
		t.Fatal(err)
	}
	slowHolder(t, db)
	select {
	case r := <-reports:
		if r.held < 100*time.Millisecond || !strings.Contains(r.caller, "slowHolder") || !strings.Contains(r.caller, "writegate_test.go:") {
			t.Fatalf("report = %+v", r)
		}
	default:
		t.Fatal("a 100 ms hold was not reported")
	}
	if len(reports) != 0 {
		t.Fatalf("the quick transaction was reported too: %+v", <-reports)
	}
}

func slowHolder(t *testing.T, db *sql.DB) {
	tx, err := db.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if err = tx.Rollback(); err != nil {
		t.Fatal(err)
	}
}
