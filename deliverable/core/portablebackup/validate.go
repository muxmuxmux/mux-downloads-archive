package portablebackup

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"path/filepath"
	"reflect"
	"strings"

	"most/core/store"
)

const minimumPhotoSchema = 38

func supportsPhotoSchema(version int) bool {
	return version >= minimumPhotoSchema && version <= store.CurrentSchemaVersion()
}

// validatePhotoStage runs offline after the entire document is authenticated.
// It compares against trusted migrations, never SQL from the input file.
func validatePhotoStage(ctx context.Context, dir string, m manifest) error {
	if !supportsPhotoSchema(m.Schema) {
		return errInvalid
	}
	template, err := store.SchemaTemplate(ctx, m.Schema)
	if err != nil {
		return err
	}
	defer template.Close()
	templateSchema, err := schemaObjects(ctx, template)
	if err != nil {
		return err
	}

	db, err := sql.Open("sqlite3", sqliteURI(filepath.Join(dir, "most.db"), url.Values{
		"mode": {"ro"}, "immutable": {"1"}, "_query_only": {"1"},
	}))
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err = db.ExecContext(ctx, "PRAGMA trusted_schema=OFF"); err != nil {
		return err
	}
	actual, err := schemaObjects(ctx, db)
	if err != nil || !reflect.DeepEqual(actual, templateSchema) {
		return fmt.Errorf("%w: incompatible database schema", errInvalid)
	}

	if err = checkSQLite(ctx, db); err != nil {
		return err
	}
	for _, obj := range templateSchema {
		if obj.kind != "table" || photoDataTable(obj.name) {
			continue
		}
		hasRows, err := tableHasRows(ctx, db, obj.name)
		if err != nil {
			return err
		}
		if hasRows {
			return fmt.Errorf("%w: unexpected rows in %s", errInvalid, obj.name)
		}
	}
	var version int
	if err = db.QueryRowContext(ctx, "SELECT CASE WHEN count(*) = 1 THEN min(version) ELSE 0 END FROM most_version").Scan(&version); err != nil {
		return err
	}
	if version != m.Schema {
		return errInvalid
	}
	for i, check := range photoPolicyChecks {
		var bad bool
		if err = db.QueryRowContext(ctx, check).Scan(&bad); err != nil {
			return err
		}
		if bad {
			return fmt.Errorf("%w: failed photo policy check %d", errInvalid, i+1)
		}
	}

	digests, err := photoAvatarDigests(ctx, db)
	if err != nil {
		return err
	}
	expectedFiles := map[string]bool{"most.db": true}
	for _, digest := range digests {
		expectedFiles["blobs/"+digest[:2]+"/"+digest] = true
	}
	for _, file := range m.Files {
		if file.Name == "settings.json" {
			if err := validateSettings(filepath.Join(dir, file.Name)); err != nil {
				return err
			}
			expectedFiles[file.Name] = true
		}
	}
	if len(expectedFiles) != len(m.Files) {
		return errInvalid
	}
	for _, file := range m.Files {
		if !expectedFiles[file.Name] {
			return errInvalid
		}
	}
	return nil
}

type schemaObject struct {
	kind, name, definition string
}

func schemaObjects(ctx context.Context, db *sql.DB) ([]schemaObject, error) {
	rows, err := db.QueryContext(ctx, `SELECT type, name, COALESCE(sql, '') FROM sqlite_schema
		ORDER BY type, name LIMIT 2049`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var objects []schemaObject
	for rows.Next() {
		var entry schemaObject
		if err := rows.Scan(&entry.kind, &entry.name, &entry.definition); err != nil {
			return nil, err
		}
		objects = append(objects, entry)
		if len(objects) > 2048 {
			return nil, errInvalid
		}
	}
	return objects, rows.Err()
}

type sqliteChecker interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func checkSQLite(ctx context.Context, db sqliteChecker) error {
	var integrity string
	if err := db.QueryRowContext(ctx, "PRAGMA integrity_check(1)").Scan(&integrity); err != nil {
		return err
	}
	if integrity != "ok" {
		return errInvalid
	}
	rows, err := db.QueryContext(ctx, "PRAGMA foreign_key_check")
	if err != nil {
		return err
	}
	defer rows.Close()
	if rows.Next() {
		return errInvalid
	}
	return rows.Err()
}

func photoDataTable(name string) bool {
	switch name {
	case "most_version", "most_account", "most_identity", "most_person", "most_person_identity",
		"most_fts", "most_identity_fts", "most_profile",
		"most_gphotos_photo", "most_gphotos_tag", "most_gphotos_media", "most_gphotos_part":
		return true
	}
	// Empty virtual tables retain SQLite-created shadow metadata. Their
	// visible rows are checked by tableHasRows on the base table.
	for _, prefix := range []string{"most_fts_", "most_identity_fts_"} {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}

func tableHasRows(ctx context.Context, db *sql.DB, name string) (bool, error) {
	ident := `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
	var found bool
	err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM "+ident+")").Scan(&found)
	return found, err
}

var photoPolicyChecks = []string{
	`SELECT EXISTS(SELECT 1 FROM most_account WHERE id <> 'gphotos:takeout' OR network <> 'gphotos'
		OR kind <> 'photos' OR coalesce(login_id, '') <> 'takeout' OR coalesce(bridge_id, '') <> '')`,
	`SELECT EXISTS(SELECT 1 FROM most_identity WHERE network <> 'gphotos' OR mxid IS NOT NULL)`,
	`SELECT EXISTS(SELECT 1 FROM most_gphotos_photo WHERE local_id <> '' OR local_uri <> '')`,
	`SELECT EXISTS(SELECT 1 FROM most_gphotos_part WHERE state <> 'done' OR error <> '' OR attempts <> 0)`,
	`SELECT count(*) <> 1 OR min(id = 'global' AND name = 'Global' AND icon = 'global' AND color = ''
		AND position = 0 AND notify = 'on' AND muted_until = 0 AND schedule = '' AND outside = 'mute'
		AND summary_ts = 0 AND created_ts = 0 AND updated_ts = 0) IS NOT 1 FROM most_profile`,
	`SELECT EXISTS(SELECT rowid, text, kind, CAST(ref AS TEXT) FROM most_fts
		EXCEPT SELECT id * 2 + 1, display_name, 'person', CAST(id AS TEXT) FROM most_person)`,
	`SELECT EXISTS(SELECT rowid, text FROM most_identity_fts
		EXCEPT SELECT id, display_name || ' ' FROM most_identity)`,
}
