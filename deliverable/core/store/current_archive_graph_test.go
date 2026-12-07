package store

import (
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestCurrentArchiveMigrationFromMacV48PreservesExistingStore(t *testing.T) {
	ctx := t.Context()
	old, err := SchemaTemplate(ctx, 48)
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	if _, err = old.ExecContext(ctx, `
		INSERT INTO most_account(id,kind,network,login_id,created_ts,updated_ts)
			VALUES ('fixture','chat','telegram','login-fixture',1,1);
		INSERT INTO most_pref(scope,key,value,updated_ts) VALUES ('','fixture','Keep',1);
		CREATE TABLE connector_fixture (state TEXT NOT NULL);
		INSERT INTO connector_fixture VALUES ('existing state');`); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "most.db")
	if _, err = old.ExecContext(ctx, "VACUUM INTO ?", path); err != nil {
		t.Fatal(err)
	}
	copy, err := sql.Open("sqlite3", "file:"+path+"?_foreign_keys=on")
	if err != nil {
		t.Fatal(err)
	}
	defer copy.Close()
	library := New(copy)
	for range 2 {
		if err = library.Upgrade(ctx); err != nil {
			t.Fatal(err)
		}
	}
	var version int
	var account, prefs, source, integrity string
	err = copy.QueryRowContext(ctx, `SELECT version,(SELECT login_id FROM most_account WHERE id='fixture'),
		(SELECT value FROM most_pref WHERE key='fixture'),(SELECT state FROM connector_fixture)
		FROM most_version`).Scan(&version, &account, &prefs, &source)
	if err != nil || version != CurrentSchemaVersion() || account != "login-fixture" || prefs != "Keep" || source != "existing state" {
		t.Fatalf("migration changed live state: %d %q %q %q: %v", version, account, prefs, source, err)
	}
	if err = copy.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&integrity); err != nil || integrity != "ok" {
		t.Fatalf("upgraded SQLite integrity = %q, %v", integrity, err)
	}
	archive := CurrentArchiveImport{ID: strings.Repeat("a", 64)}
	if _, err = library.ApplyCurrentArchive(ctx, GlobalProfile, archive); err != nil {
		t.Fatal(err)
	}
	if _, err = library.CurrentArchiveGraph(ctx, GlobalProfile, 0, 10, ""); err != nil {
		t.Fatal(err)
	}
}

func TestCurrentArchiveGraphMigrationPreservesV49AndRollsBackInvalidRows(t *testing.T) {
	ctx := t.Context()
	db, err := SchemaTemplate(ctx, 49)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	library := New(db)
	archiveID := strings.Repeat("f", 64)
	if _, err = db.ExecContext(ctx, `INSERT INTO most_current_archive(id,profile_id,imported_ts) VALUES (?,?,1);
		INSERT INTO most_current_archive_contact(archive_id,source_id,name) VALUES (?,1,'Existing fixture')`,
		archiveID, GlobalProfile, archiveID); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err = library.Upgrade(ctx); err != nil {
			t.Fatal(err)
		}
	}
	var version int
	var contact, integrity string
	if err = db.QueryRowContext(ctx, `SELECT version,(SELECT name FROM most_current_archive_contact) FROM most_version`).
		Scan(&version, &contact); err != nil || version != CurrentSchemaVersion() || contact != "Existing fixture" {
		t.Fatalf("migration produced %d, %q, %v", version, contact, err)
	}
	if err = db.QueryRowContext(ctx, `PRAGMA integrity_check`).Scan(&integrity); err != nil || integrity != "ok" {
		t.Fatalf("integrity = %q, %v", integrity, err)
	}
	archive := CurrentArchiveImport{
		ID: archiveID,
		Graph: func(yield func(CurrentArchiveGraphRecord, error) bool) {
			if yield(CurrentArchiveGraphRecord{Table: "graph_entities", Key: "[1]", Data: `{"id":1,"label":"Fixture"}`}, nil) {
				yield(CurrentArchiveGraphRecord{Table: "most_account", Key: "[2]", Data: "{}"}, nil)
			}
		},
	}
	if _, err = library.ApplyCurrentArchive(ctx, GlobalProfile, archive); !errors.Is(err, ErrCurrentArchive) {
		t.Fatalf("invalid portable table returned %v", err)
	}
	result, err := library.CurrentArchiveGraph(ctx, GlobalProfile, 0, 10, "")
	if err != nil || len(result.Rows) != 0 {
		t.Fatalf("partially committed rejected Graph = %+v, %v", result, err)
	}
}
