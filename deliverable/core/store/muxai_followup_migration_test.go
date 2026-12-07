package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

func openMigrationDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite3", "file:"+filepath.Join(t.TempDir(), "most.db")+"?_foreign_keys=on&_txlock=immediate&_busy_timeout=5000")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// checkFollowupsAtV57 seeds rows a real v56 store has, upgrades twice, repeats the v57 body, and
// checks the version, the untouched rows, the new empty table and the integrity.
func checkFollowupsAtV57(t *testing.T, ctx context.Context, db *sql.DB, s *Store) {
	t.Helper()
	if err := s.UpsertAccount(ctx, &Account{ID: "muxai:assistant", Kind: "muxai", Network: "muxai"}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO most_muxai_rule (id, profile, revision, state, spec, policy_version, created_ts, updated_ts)
		VALUES ('rule_1', 'everything', 1, 'enabled', '{}', 1, 1, 1)`); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := s.Upgrade(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(ctx, MuxAIFollowupsSchema); err != nil {
			t.Fatalf("repeat v57 body: %v", err)
		}
	}
	var v int
	if err := db.QueryRowContext(ctx, `SELECT version FROM most_version`).Scan(&v); err != nil || v != schemaVersion {
		t.Fatalf("version %d, %v", v, err)
	}
	var followups int
	_ = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM most_muxai_followup`).Scan(&followups)
	if followups != 0 {
		t.Fatalf("the new table is not empty: %d", followups)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO most_muxai_followup (id, profile, instruction, due_ts, zone, local_time, anchor,
		created_ts, updated_ts, state) VALUES ('fu_1', 'everything', 'check my mail', 2, 'America/Toronto', '2026-12-03T09:00', 'wall', 1, 1, 'active')`); err != nil {
		t.Fatal(err)
	}
	var rules, accounts int
	_ = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM most_muxai_rule`).Scan(&rules)
	_ = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM most_account WHERE id = 'muxai:assistant'`).Scan(&accounts)
	if rules != 1 || accounts != 1 {
		t.Fatalf("existing rows changed: rules %d accounts %d", rules, accounts)
	}
	var integrity string
	if err := db.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&integrity); err != nil || integrity != "ok" {
		t.Fatalf("integrity check = %q, %v", integrity, err)
	}
}

// v57 adds the mux assistant's follow-ups table to a v56 store (after person marks) without
// touching existing rows, and repeating it changes nothing.
func TestMuxAIFollowupsUpgradeFromV56(t *testing.T) {
	ctx := context.Background()
	db := openMigrationDB(t)
	s := New(db)
	if err := s.upgradeTo(ctx, 56); err != nil {
		t.Fatal(err)
	}
	var marks int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM most_person_mark`).Scan(&marks); err != nil {
		t.Fatalf("v56 person marks missing before v57: %v", err)
	}
	checkFollowupsAtV57(t, ctx, db, s)
}

// A v55 store goes through v56 (person marks) and v57 (follow-ups) in one upgrade.
func TestMuxAIFollowupsUpgradeFromV55ThroughV56(t *testing.T) {
	ctx := context.Background()
	db := openMigrationDB(t)
	s := New(db)
	if err := s.upgradeTo(ctx, 55); err != nil {
		t.Fatal(err)
	}
	checkFollowupsAtV57(t, ctx, db, s)
	for _, table := range []string{"most_person_mark", "most_forgotten_identity", "most_person_action"} {
		var n int
		if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+table).Scan(&n); err != nil || n != 0 {
			t.Fatalf("%s after v55→v57: %d, %v", table, n, err)
		}
	}
}
