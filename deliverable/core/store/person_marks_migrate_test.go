package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

// TestUpgradeV55ToV56PersonMarks upgrades a v55 store with people and history to v56, then repeats
// the migration body and the upgrade: existing data is unchanged and the new tables start empty.
func TestUpgradeV55ToV56PersonMarks(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite3", "file:"+filepath.Join(t.TempDir(), "most.db")+"?_foreign_keys=on&_txlock=immediate&_busy_timeout=5000")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := New(db)
	if err = s.upgradeTo(ctx, 55); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO most_account (id, kind, network, bridge_id, login_id, created_ts, updated_ts) VALUES ('whatsapp:1', 'chat', 'whatsapp', 'whatsapp', '1', 1, 1)`,
		`INSERT INTO most_identity (id, network, native_id, display_name) VALUES (1, 'whatsapp', '16135550101', 'Alice')`,
		`INSERT INTO most_person (id, display_name) VALUES (7, 'Alice')`,
		`INSERT INTO most_person_identity (person_id, identity_id, source) VALUES (7, 1, 'auto')`,
		`INSERT INTO most_conversation (id, account_id, native_id, kind, last_activity_ts, thread_kind, thread_person_id) VALUES (3, 'whatsapp:1', '!dm', 'dm', 100, 'person', 7)`,
		`INSERT INTO most_item (id, account_id, conversation_id, kind, native_id, ts, summary) VALUES (1, 'whatsapp:1', 3, 'message', '$1', 100, 'hello')`,
	} {
		if _, err = db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	fingerprint := func() string {
		var out string
		if err := db.QueryRow(`SELECT (SELECT group_concat(id || display_name) FROM most_person) || '|' ||
			(SELECT group_concat(id || summary) FROM most_item) || '|' || (SELECT group_concat(id || native_id) FROM most_conversation)`).Scan(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	before := fingerprint()
	for round := 0; round < 2; round++ {
		if err = s.Upgrade(ctx); err != nil {
			t.Fatalf("upgrade round %d: %v", round, err)
		}
		if _, err = db.Exec(personMarksSchema); err != nil {
			t.Fatalf("repeat v56 body: %v", err)
		}
	}
	var v int
	if err = db.QueryRow(`SELECT version FROM most_version`).Scan(&v); err != nil || v != CurrentSchemaVersion() {
		t.Fatalf("version %d, %v", v, err)
	}
	if got := fingerprint(); got != before {
		t.Fatalf("data changed: %q -> %q", before, got)
	}
	for _, table := range []string{"most_person_mark", "most_forgotten_identity", "most_person_action"} {
		var n int
		if err = db.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&n); err != nil || n != 0 {
			t.Fatalf("%s: %d rows, %v", table, n, err)
		}
	}
	var integrity string
	if err = db.QueryRow(`PRAGMA integrity_check`).Scan(&integrity); err != nil || integrity != "ok" {
		t.Fatalf("integrity %q, %v", integrity, err)
	}
	if err = s.MarkPerson(ctx, 7, MarkHidden); err != nil {
		t.Fatal(err)
	}
	if m, _ := s.PersonMarkOf(ctx, 7); !m.Hidden {
		t.Fatal("mark after upgrade did not take")
	}
}
