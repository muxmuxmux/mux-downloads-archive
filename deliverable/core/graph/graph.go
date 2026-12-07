// Package graph is Graph (graph.md): an optional, on-device layer of facts about the user's people,
// the source of every fact, and the Today feed built from them. It is the only reader and writer of
// its own database, graph.db, which sits beside most.db. It reads the main store; nothing in the
// main store, people, localmx or the sources reads graph.db or imports this package.
//
// Graph's state lives in graph.db itself: no file means off, so deleting the file is a complete off.
package graph

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	_ "github.com/mattn/go-sqlite3" // graph.db's driver; the main store registers its own
)

// States of Graph (graph.md "On and off").
const (
	StateOff    = "off"
	StateOn     = "on"
	StatePaused = "paused"
)

// FileName is Graph's database file in the data directory.
const FileName = "graph.db"

// DisabledMarker is the file that says the user turned Graph off (graph.md "On and off"). Without
// it and without graph.db, Graph starts on.
const DisabledMarker = "graph.disabled"

// ErrOff is returned by requests that need Graph's data while Graph is off.
var ErrOff = errors.New("graph is off")

// Graph is one data directory's Graph.
type Graph struct {
	path   string
	marker string
	// main is the main store's database, read only.
	main *sql.DB
	// Location returns the phone's time zone, for days and birthdays.
	Location func() *time.Location
	// Now is the clock; tests replace it.
	Now func() time.Time

	mu    sync.Mutex
	db    *sql.DB
	state string

	rhythmMu sync.Mutex
	rhythm   *rhythmCache

	// momentMu guards the moment cache; gen counts writes that invalidate it (moments.go).
	momentMu sync.Mutex
	moments  *momentCache
	gen      atomic.Int64

	// edges is the connections cache (edges.go).
	edges edgeCache

	// search is hub search's index (searchindex.go).
	search searchIndexCache

	// mapMu guards the map's cache (mapview.go).
	mapMu sync.Mutex
	mapC  *mapCache

	// netMu guards the Graph page's cached network (edges.go).
	netMu sync.Mutex
	netU  map[networkCacheKey]*networkCache

	// noticeMu guards which days have a notification to announce (moments.go).
	noticeMu sync.Mutex
	notices  *noticeCache
}

// New makes the Graph of a data directory and opens graph.db when it exists. A Graph whose file
// is missing is off.
func New(dataDir string, main *sql.DB) (*Graph, error) {
	g := &Graph{path: filepath.Join(dataDir, FileName), marker: filepath.Join(dataDir, DisabledMarker), main: main, state: StateOff,
		Location: func() *time.Location { return time.Local }, Now: time.Now}
	_, errFile := os.Stat(g.path)
	_, errMarker := os.Stat(g.marker)
	switch {
	case errFile == nil:
		if err := g.open(context.Background()); err != nil {
			return g, err
		}
	case errors.Is(errMarker, os.ErrNotExist):
		// On by default (graph.md "On and off"): no data and no off marker starts Graph.
		if err := g.open(context.Background()); err != nil {
			return g, err
		}
		if err := metaSet(context.Background(), g.db, "state", StateOn); err != nil {
			return g, err
		}
		g.state = StateOn
	}
	return g, nil
}

func (g *Graph) now() time.Time { return g.Now() }

func (g *Graph) loc() *time.Location {
	if g.Location == nil {
		return time.Local
	}
	if l := g.Location(); l != nil {
		return l
	}
	return time.Local
}

// open opens (creating when missing) graph.db and reads its state. Called with g.mu held or
// before g is shared.
func (g *Graph) open(ctx context.Context) error {
	db, err := sql.Open("sqlite3", "file:"+g.path+"?_foreign_keys=on&_journal_mode=WAL&_busy_timeout=5000&_txlock=immediate")
	if err != nil {
		return err
	}
	// One connection: Graph's work is small and serial, and it never fights itself for the lock.
	db.SetMaxOpenConns(1)
	if err = upgrade(ctx, db); err != nil {
		_ = db.Close()
		return fmt.Errorf("upgrade graph.db: %w", err)
	}
	state, err := metaGet(ctx, db, "state")
	if err != nil {
		_ = db.Close()
		return err
	}
	if state != StateOn && state != StatePaused {
		state = StatePaused
	}
	g.db, g.state = db, state
	g.dropStaleExtractions(ctx)
	return nil
}

// check notices graph.db deleted from under an open Graph (graph.md "How the separation is
// kept"), and turns Graph off. Called with g.mu held.
func (g *Graph) check() {
	if g.db == nil {
		return
	}
	if _, err := os.Stat(g.path); errors.Is(err, os.ErrNotExist) {
		_ = g.db.Close()
		g.db, g.state = nil, StateOff
		g.dropRhythm()
	}
}

// State is Graph's state: off, on or paused.
func (g *Graph) State() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.check()
	return g.state
}

// On reports whether Graph is on, so sources hand it what they read.
func (g *Graph) On() bool { return g.State() == StateOn }

// HasData reports whether graph.db exists.
func (g *Graph) HasData() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.check()
	return g.db != nil
}

// SetState turns Graph on, pauses it (off, data kept) or turns it off with its data deleted.
func (g *Graph) SetState(ctx context.Context, state string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.check()
	// What Graph shows may change with its state, so the caches built from it are dropped.
	defer g.gen.Add(1)
	switch state {
	case StateOn, StatePaused:
		if g.db == nil {
			if state == StatePaused {
				return nil // nothing to keep
			}
			if err := g.open(ctx); err != nil {
				return err
			}
		}
		if err := metaSet(ctx, g.db, "state", state); err != nil {
			return err
		}
		g.state = state
		_ = os.Remove(g.marker)
		g.dropRhythm()
		return nil
	case StateOff:
		return g.deleteLocked()
	}
	return fmt.Errorf("unknown graph state %q", state)
}

// deleteLocked closes and deletes graph.db: Delete Graph's data.
func (g *Graph) deleteLocked() error {
	if g.db != nil {
		_ = g.db.Close()
		g.db = nil
	}
	g.state = StateOff
	g.dropRhythm()
	var first error
	// Off stays off across restarts.
	if err := os.WriteFile(g.marker, []byte("off\n"), 0o600); err != nil {
		first = err
	}
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		if err := os.Remove(g.path + suffix); err != nil && !errors.Is(err, os.ErrNotExist) && first == nil {
			first = err
		}
	}
	return first
}

// Close closes graph.db, leaving it on disk.
func (g *Graph) Close() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.db != nil {
		_ = g.db.Close()
		g.db = nil
	}
}

// conn returns graph.db while Graph holds data, or ErrOff. onOnly also requires the on state.
func (g *Graph) conn(onOnly bool) (*sql.DB, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.check()
	if g.db == nil || (onOnly && g.state != StateOn) {
		return nil, ErrOff
	}
	return g.db, nil
}

func metaGet(ctx context.Context, db *sql.DB, key string) (string, error) {
	var v string
	err := db.QueryRowContext(ctx, `SELECT value FROM g_meta WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

func metaSet(ctx context.Context, db *sql.DB, key, value string) error {
	_, err := db.ExecContext(ctx, `INSERT INTO g_meta (key, value) VALUES (?, ?)
		ON CONFLICT (key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}
