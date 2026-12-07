package api

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"

	"most/core/loginseal"
)

// TestBridgeCatchUpWritesDoNotFailLocked runs the startup catch-up against the pool openDB opens:
// one bridge backfills in back-to-back transactions while the other bridges each record their user
// portal rows through bridgev2's own query. Every write must wait its turn; none may fail with
// "database is locked". The connections' busy timeout is scaled down to keep the test short.
func TestBridgeCatchUpWritesDoNotFailLocked(t *testing.T) {
	ctx := context.Background()
	db, err := openDB(filepath.Join(t.TempDir(), "most.db"), loginseal.NewRegistry(), zerolog.Nop())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	const bridges, portals = 6, 40
	owner := database.User{MXID: "@owner:most.local"}
	bdbs := make([]*database.Database, bridges)
	logins := make([]*database.UserLogin, bridges)
	for b := range bdbs {
		bdb := database.New(networkid.BridgeID(fmt.Sprintf("bridge%d", b)), database.MetaTypes{}, db)
		if err = bdb.Upgrade(ctx); err != nil {
			t.Fatal(err)
		}
		user := owner
		if err = bdb.User.Insert(ctx, &user); err != nil {
			t.Fatal(err)
		}
		logins[b] = &database.UserLogin{ID: "1", UserMXID: owner.MXID, RemoteName: "Alice"}
		if err = bdb.UserLogin.Insert(ctx, logins[b]); err != nil {
			t.Fatal(err)
		}
		for p := 0; p < portals; p++ {
			if err = bdb.Portal.Insert(ctx, &database.Portal{PortalKey: networkid.PortalKey{ID: networkid.PortalID(fmt.Sprint(p))}}); err != nil {
				t.Fatal(err)
			}
		}
		bdbs[b] = bdb
	}

	// Scale the busy timeout down on every pooled connection.
	db.RawDB.SetMaxIdleConns(32)
	conns := make([]interface{ Close() error }, 0, 32)
	for i := 0; i < 32; i++ {
		c, err := db.RawDB.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = c.ExecContext(ctx, "PRAGMA busy_timeout = 100"); err != nil {
			t.Fatal(err)
		}
		conns = append(conns, c)
	}
	for _, c := range conns {
		_ = c.Close()
	}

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
		backfill := bdbs[0]
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			fail(db.DoTxn(ctx, nil, func(ctx context.Context) error {
				for p := 0; p < 5; p++ {
					up := &database.UserPortal{
						BridgeID: backfill.BridgeID, UserMXID: owner.MXID, LoginID: logins[0].ID,
						Portal: networkid.PortalKey{ID: networkid.PortalID(fmt.Sprint((i + p) % portals))},
					}
					if err := backfill.UserPortal.Put(ctx, up); err != nil {
						return err
					}
				}
				time.Sleep(10 * time.Millisecond) // converting and storing the batch
				return nil
			}))
		}
	}()
	for b := 1; b < bridges; b++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; ; i++ {
				select {
				case <-stop:
					return
				default:
				}
				key := networkid.PortalKey{ID: networkid.PortalID(fmt.Sprint(i % portals))}
				_, err := bdbs[b].UserPortal.GetOrCreate(ctx, logins[b], key)
				fail(err)
				time.Sleep(time.Millisecond)
			}
		}()
	}
	time.Sleep(1500 * time.Millisecond)
	close(stop)
	wg.Wait()
	if len(locked) > 0 {
		t.Fatalf("%d bridge writes failed: %v", len(locked), locked[0])
	}
}

// TestReadsDoNotQueueBehindParkedWriters: a writer waiting for the write gate keeps the pool
// connection database/sql gave it, so a burst of waiting writers must leave connections for the
// reads bridges make between writes (portal lookups, database_owner).
func TestReadsDoNotQueueBehindParkedWriters(t *testing.T) {
	ctx := context.Background()
	db, err := openDB(filepath.Join(t.TempDir(), "most.db"), loginseal.NewRegistry(), zerolog.Nop())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	bdb := database.New("bridge0", database.MetaTypes{}, db)
	if err = bdb.Upgrade(ctx); err != nil {
		t.Fatal(err)
	}

	tx, err := db.RawDB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	const parked = 8
	var wg sync.WaitGroup
	for i := 0; i < parked; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := bdb.Portal.Insert(ctx, &database.Portal{PortalKey: networkid.PortalKey{ID: networkid.PortalID(fmt.Sprint(i))}}); err != nil {
				t.Error(err)
			}
		}()
	}
	time.Sleep(200 * time.Millisecond) // the writers are now waiting for the gate

	readCtx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	start := time.Now()
	_, err = bdb.Portal.GetByKey(readCtx, networkid.PortalKey{ID: "0"})
	waited := time.Since(start)
	if rerr := tx.Rollback(); rerr != nil {
		t.Fatal(rerr)
	}
	wg.Wait()
	if err != nil || waited > 200*time.Millisecond {
		t.Fatalf("a portal lookup waited %v behind %d parked writers: %v", waited, parked, err)
	}
}

// TestGateHolderGetsAConnectionPastParkedWriters: the goroutine holding the write gate may need a
// second pool connection (a read outside its transaction, a bridge startup check). If writers
// waiting for the gate held every connection, it would wait for one until their MaxWait ran out,
// stalling every writer and read behind it, as on the phone after a cold start.
func TestGateHolderGetsAConnectionPastParkedWriters(t *testing.T) {
	ctx := context.Background()
	db, err := openDB(filepath.Join(t.TempDir(), "most.db"), loginseal.NewRegistry(), zerolog.Nop())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	bdb := database.New("bridge0", database.MetaTypes{}, db)
	if err = bdb.Upgrade(ctx); err != nil {
		t.Fatal(err)
	}

	tx, err := db.RawDB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	const parked = 16
	var wg sync.WaitGroup
	for i := 0; i < parked; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := bdb.Portal.Insert(ctx, &database.Portal{PortalKey: networkid.PortalKey{ID: networkid.PortalID(fmt.Sprint(i))}}); err != nil {
				t.Error(err)
			}
		}()
	}
	time.Sleep(200 * time.Millisecond)

	// The holder reads outside its transaction, the way a bridge's startup checks do.
	readCtx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	var n int
	err = db.RawDB.QueryRowContext(readCtx, `SELECT count(*) FROM portal`).Scan(&n)
	if rerr := tx.Commit(); rerr != nil {
		t.Fatal(rerr)
	}
	wg.Wait()
	if err != nil {
		t.Fatalf("the gate holder could not get a connection past %d parked writers: %v", parked, err)
	}
}
