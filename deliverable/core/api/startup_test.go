package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// hubCalls are the reads the hub's first screen waits on (views.md "Opening the app").
var hubCalls = []struct {
	method string
	params map[string]any
}{
	{"hub.threads", map[string]any{"limit": 400}},
	{"hub.list", map[string]any{"limit": 50}},
	{"accounts.list", nil},
	{"profiles.list", nil},
	{"labels.list", nil},
	{"prefs.get", map[string]any{}},
}

// answersWithin runs one API call and fails when it takes longer than limit.
func answersWithin(t *testing.T, c *Core, method string, params any, limit time.Duration) json.RawMessage {
	t.Helper()
	done := make(chan json.RawMessage, 1)
	start := time.Now()
	go func() { done <- call(t, c, method, params) }()
	select {
	case res := <-done:
		t.Logf("%s answered in %v", method, time.Since(start))
		return res
	case <-time.After(limit):
		t.Fatalf("%s took longer than %v", method, limit)
		return nil
	}
}

// TestHubAnsweredWhileWritersHoldThePool covers the start after a launch (architecture.md "The
// UI's reads"): bridges catching up fill the shared pool with writers waiting for SQLite's write
// lock, and the hub's reads must not queue behind them.
func TestHubAnsweredWhileWritersHoldThePool(t *testing.T) {
	c, _ := newBareCore(t)
	groupConversation(t, c, "!g:most.local", "Fords")
	ctx := context.Background()

	// One writer holds the write lock; the rest of the pool waits for it (busy_timeout).
	holder, err := c.db.RawDB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = holder.ExecContext(ctx, `INSERT INTO most_meta (key, value) VALUES ('startup_test', 'x')`); err != nil {
		t.Fatal(err)
	}
	waiters := make(chan struct{})
	n := c.db.RawDB.Stats().MaxOpenConnections - 1
	for range n {
		go func() {
			defer func() { waiters <- struct{}{} }()
			if tx, err := c.db.RawDB.BeginTx(ctx, nil); err == nil {
				_ = tx.Rollback()
			}
		}()
	}
	deadline := time.Now().Add(5 * time.Second)
	for c.db.RawDB.Stats().InUse < c.db.RawDB.Stats().MaxOpenConnections {
		if time.Now().After(deadline) {
			t.Fatal("the shared pool did not fill")
		}
		time.Sleep(10 * time.Millisecond)
	}

	for _, hc := range hubCalls {
		res := answersWithin(t, c, hc.method, hc.params, time.Second)
		if hc.method == "hub.threads" && !strings.Contains(string(res), `"title":"Fords"`) {
			t.Fatalf("hub without the stored chat: %s", res)
		}
	}
	_ = holder.Rollback()
	for range n {
		<-waiters
	}
}

// TestHubAnsweredBeforeNetworksStart covers a launch whose networks cannot start yet: another
// connection holds SQLite's write lock, so every bridge waits, but the hub answers at once from
// what is stored (views.md "Opening the app").
func TestHubAnsweredBeforeNetworksStart(t *testing.T) {
	t.Setenv("TMPDIR", os.Getenv("TMPDIR"))
	t.Setenv("HOME", os.Getenv("HOME"))
	dir := t.TempDir()
	first, err := New(Config{DataDir: dir, LogLevel: "warn", Networks: []string{"none"}})
	if err != nil {
		t.Fatal(err)
	}
	first.startWG.Wait()
	groupConversation(t, first, "!g:most.local", "Fords")
	first.Shutdown()

	// A second process (here, a second connection) holds the write lock through the start.
	other, err := sql.Open("sqlite3-fk-wal", "file:"+filepath.Join(dir, "most.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	ctx := context.Background()
	lock, err := other.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = lock.ExecContext(ctx, `INSERT INTO most_meta (key, value) VALUES ('startup_test', 'x')`); err != nil {
		t.Fatal(err)
	}

	c, err := New(Config{DataDir: dir, LogLevel: "warn", Networks: []string{"whatsapp"}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Shutdown()
	defer func() { _ = lock.Rollback() }()
	// The rail's Snoozed count asks first; it is not the hub list, so it is not what gets logged.
	answersWithin(t, c, "hub.threads", map[string]any{"snoozed_only": true}, time.Second)
	if c.firstHub.Load() {
		t.Fatal("the Snoozed count was logged as the first hub list")
	}
	res := answersWithin(t, c, "hub.threads", map[string]any{"limit": 400}, time.Second)
	if !strings.Contains(string(res), `"title":"Fords"`) {
		t.Fatalf("hub without the stored chat: %s", res)
	}
	c.mu.Lock()
	ready := c.ready
	c.mu.Unlock()
	if ready {
		t.Fatal("networks started while the write lock was held; the test proves nothing")
	}
	if !c.firstHub.Load() {
		t.Fatal("the first hub answer was not logged")
	}
}
