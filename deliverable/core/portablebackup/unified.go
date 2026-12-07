package portablebackup

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"
)

type UnifiedCoverage struct {
	Category    string `json:"category"`
	Network     string `json:"network"`
	Rows        int64  `json:"rows"`
	CarriedRows int64  `json:"carriedRows,omitempty"`
}

type UnifiedManifest struct {
	Version   int               `json:"version"`
	CreatedAt string            `json:"createdAt"`
	Encrypted bool              `json:"encrypted"`
	Coverage  []UnifiedCoverage `json:"coverage"`
	Origin    *archiveOrigin    `json:"origin,omitempty"`
}

type UnifiedSelection struct {
	Categories []string `json:"categories"`
	Networks   []string `json:"networks"`
}

var (
	ErrUnifiedWrongKey     = errors.New("Archive encryption key does not match")
	ErrUnifiedCodeRequired = errors.New("Backup recovery code required")
	ErrUnifiedEmpty        = errors.New("This archive is empty (0 bytes). If it is still syncing, make the complete copy available and try again.")
	ErrUnifiedIncomplete   = errors.New("This archive appears incomplete. Wait for it to finish syncing or choose a complete copy.")
	ErrUnifiedUnsupported  = errors.New("This file is not a supported Mux archive. Choose a data archive exported by Mux.")
)

func (m UnifiedManifest) valid() bool {
	created, err := time.Parse(time.RFC3339, m.CreatedAt)
	return err == nil && created.UTC().Format(time.RFC3339) == m.CreatedAt &&
		(m.Version >= 1 && m.Version <= unifiedVersion) && validCoverage(m.Coverage, m.Version)
}

func validCoverage(rows []UnifiedCoverage, version int) bool {
	if rows == nil || len(rows) > 4096 {
		return false
	}
	last := ""
	for _, row := range rows {
		key := row.Category + "/" + row.Network
		if key <= last || !validNetwork(row.Network) || row.Rows <= 0 || row.CarriedRows < 0 || row.CarriedRows > row.Rows || (version == 1 && row.CarriedRows != 0) {
			return false
		}
		last = key
	}
	return true
}

func validNetwork(network string) bool {
	if network == "" || len(network) > 80 {
		return false
	}
	for _, c := range network {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

func openUnified(name string, readOnly bool) (*sql.DB, error) {
	options := url.Values{"_busy_timeout": {"5000"}}
	if readOnly {
		options.Set("mode", "ro")
		options.Set("immutable", "1")
		options.Set("_query_only", "1")
	} else {
		// Also bound SQLite while the snapshot is being built.
		options.Set("_page_size", strconv.Itoa(unifiedPageSize))
	}
	db, err := sql.Open("sqlite3", sqliteURI(name, options))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err = db.Exec("PRAGMA trusted_schema=OFF"); err != nil {
		db.Close()
		return nil, err
	}
	if !readOnly {
		if _, err = db.Exec(fmt.Sprintf("PRAGMA secure_delete=ON; PRAGMA max_page_count=%d", MaxPortableEntryBytes/unifiedPageSize)); err != nil {
			db.Close()
			return nil, err
		}
	}
	return db, nil
}

func createUnified(ctx context.Context, db *sql.DB) error {
	for _, t := range unifiedSchemaTables(unifiedVersion) {
		if _, err := db.ExecContext(ctx, t.ddl()); err != nil {
			return err
		}
	}
	_, err := db.ExecContext(ctx, carriedIdentityRefsDDL)
	return err
}

func attachUnified(ctx context.Context, db *sql.DB, name, path string, immutable bool) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errInvalid
	}
	options := url.Values{"mode": {"ro"}}
	if immutable {
		options.Set("immutable", "1")
	}
	_, err = db.ExecContext(ctx, "ATTACH DATABASE ? AS "+name, sqliteURI(path, options))
	return err
}

func projectUnified(ctx context.Context, dir, live string, transfer bool) error {
	db, err := openUnified(filepath.Join(dir, unifiedDB), false)
	if err != nil {
		return err
	}
	defer db.Close()
	if err = createUnified(ctx, db); err != nil {
		return err
	}
	if err = attachUnified(ctx, db, "live", filepath.Join(live, "most.db"), false); err != nil {
		return err
	}
	err = attachUnified(ctx, db, "graph", filepath.Join(live, "graph.db"), false)
	hasGraph := err == nil
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Pin both databases' read snapshots at the start of the projection. Graph
	// and the live store retain their independent writer transactions.
	pin := "SELECT (SELECT count(*) FROM live.most_version)"
	if hasGraph {
		pin += "+(SELECT count(*) FROM graph.g_meta)"
	}
	var schemaRows int
	if err = tx.QueryRowContext(ctx, pin).Scan(&schemaRows); err != nil {
		return err
	}
	for _, t := range unifiedTables {
		if t.category == "graph" && !hasGraph {
			continue
		}
		if _, err = tx.ExecContext(ctx, "INSERT INTO "+t.name+" "+t.projection); err != nil {
			return fmt.Errorf("project portable %s: %w", t.name, err)
		}
	}
	if transfer {
		if err = carryRunningLibrary(ctx, tx); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	_, err = snapshotSettings(filepath.Join(live, "settings.json"), filepath.Join(dir, "settings.json"))
	return err
}

func unifiedCoverage(ctx context.Context, db *sql.DB, settings bool, version int) ([]UnifiedCoverage, error) {
	counts := map[string]UnifiedCoverage{}
	for _, t := range unifiedSchemaTables(version) {
		rows, err := db.QueryContext(ctx, "SELECT network,count(*) FROM "+t.name+" GROUP BY network LIMIT 4097")
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var network string
			var n int64
			if err = rows.Scan(&network, &n); err != nil || !validNetwork(network) {
				rows.Close()
				return nil, errInvalid
			}
			key := t.category + "/" + network
			count := counts[key]
			count.Category, count.Network = t.category, network
			count.Rows += n
			if strings.HasPrefix(t.name, "carried_") {
				count.CarriedRows += n
			}
			counts[key] = count
			if len(counts) > 4096 {
				rows.Close()
				return nil, errInvalid
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
	}
	if settings {
		const key = "preferences/local"
		count := counts[key]
		count.Category, count.Network = "preferences", "local"
		count.Rows++
		counts[key] = count
	}
	keys := make([]string, 0, len(counts))
	for key := range counts {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	result := make([]UnifiedCoverage, 0, len(keys))
	for _, key := range keys {
		result = append(result, counts[key])
	}
	return result, nil
}

type portableBlobColumn struct{ table, column string }

var unifiedBlobColumns = []portableBlobColumn{
	{"people", "avatar"}, {"identities", "avatar"}, {"photo_choices", "blob"}, {"google_photo_faces", "avatar"}, {"messages", "attachment"},
}

func unifiedSchemaBlobColumns(version int) []portableBlobColumn {
	columns := append([]portableBlobColumn(nil), unifiedBlobColumns...)
	if version >= 2 {
		for _, column := range unifiedBlobColumns {
			column.table = "carried_" + column.table
			columns = append(columns, column)
		}
	}
	return columns
}

func unifiedBlobRefs(ctx context.Context, db *sql.DB, field portableBlobColumn) ([]string, error) {
	rows, err := db.QueryContext(ctx, "SELECT DISTINCT "+field.column+" FROM "+field.table+
		" WHERE "+field.column+" <> '' LIMIT ?", maxEntries)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []string
	for rows.Next() {
		var ref string
		if err = rows.Scan(&ref); err != nil {
			return nil, err
		}
		result = append(result, ref)
	}
	if len(result) >= maxEntries {
		return nil, errInvalid
	}
	return result, rows.Err()
}

// Copy verified, content-addressed files once. Normalized attachment fields
// contain hashes only. An absent or unverifiable transient picture is cleared.
func projectUnifiedBlobs(ctx context.Context, stage, source, recovery string) ([]entry, error) {
	db, err := openUnified(filepath.Join(stage, unifiedDB), false)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	root, err := os.OpenRoot(source)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if root != nil {
		defer root.Close()
	}
	var saved *os.Root
	if recovery != "" {
		saved, err = os.OpenRoot(recovery)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		if saved != nil {
			defer saved.Close()
		}
	}
	seen := map[string]bool{}
	var files []entry
	dbInfo, err := os.Stat(filepath.Join(stage, unifiedDB))
	if err != nil {
		return nil, err
	}
	if dbInfo.Size() > MaxPortableEntryBytes {
		return nil, ErrUnifiedTooLarge
	}
	columns := unifiedSchemaBlobColumns(unifiedVersion)
	// Carried files are required. Resolve them before checking optional live
	// files so both sections can share a single verified payload.
	columns = append(columns[len(unifiedBlobColumns):], columns[:len(unifiedBlobColumns)]...)
	for _, field := range columns {
		carried := strings.HasPrefix(field.table, "carried_")
		sources := []*os.Root{root}
		if carried {
			// Offline recovery keeps its own blobs. Current-library imports
			// retain theirs in the live content-addressed store.
			sources = []*os.Root{saved, root}
		}
		refs, err := unifiedBlobRefs(ctx, db, field)
		if err != nil {
			return nil, err
		}
		for _, ref := range refs {
			hash := strings.TrimPrefix(ref, localBlobPrefix)
			found, cached := seen[hash]
			if !cached && isDigest(hash) {
				for _, blobs := range sources {
					if blobs == nil {
						continue
					}
					item, err := projectHistoryBlob(ctx, blobs, stage, hash, MaxPortableEntryBytes)
					if errors.Is(err, errSpace) {
						return nil, ErrUnifiedTooLarge
					}
					if !carried && errors.Is(err, ErrArchiveIntegrity) {
						break
					}
					if err != nil {
						return nil, err
					}
					found = item.Name != ""
					if found {
						files = append(files, item)
						break
					}
				}
				seen[hash] = found
			}
			if !found {
				if carried {
					return nil, ErrArchiveIntegrity
				}
				hash = ""
				// Keep explicit evidence of an unavailable history attachment without
				// retaining a remote location or device URI.
				if field.table == "messages" {
					if _, err = db.ExecContext(ctx, "UPDATE messages SET attachment_unavailable=1 WHERE attachment=?", ref); err != nil {
						return nil, err
					}
				}
			}
			if ref != hash {
				if _, err = db.ExecContext(ctx, "UPDATE "+field.table+" SET "+field.column+"=? WHERE "+field.column+"=?", hash, ref); err != nil {
					return nil, err
				}
			}
		}
	}
	return files, nil
}

func assembleUnified(ctx context.Context, dir string, files []entry, summary UnifiedManifest) (manifest, error) {
	db, err := openUnified(filepath.Join(dir, unifiedDB), true)
	if err != nil {
		return manifest{}, err
	}
	defer db.Close()
	index, err := fileEntry(ctx, filepath.Join(dir, unifiedDB), unifiedDB)
	if err != nil {
		return manifest{}, err
	}
	files = append(files, index)
	hasSettings := false
	settings, err := fileEntry(ctx, filepath.Join(dir, "settings.json"), "settings.json")
	switch {
	case err == nil:
		files = append(files, settings)
		hasSettings = true
	case !errors.Is(err, os.ErrNotExist):
		return manifest{}, err
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Name < files[j].Name })
	summary.Coverage, err = unifiedCoverage(ctx, db, hasSettings, summary.Version)
	if err != nil {
		return manifest{}, err
	}
	m := manifest{Version: formatVersion, Schema: summary.Version, Scope: unifiedScope, Files: files, Unified: &summary}
	for _, file := range files {
		if file.Bytes < 0 || file.Bytes > MaxPortableEntryBytes || file.Bytes > maxUnifiedBytes-m.Bytes {
			return manifest{}, ErrUnifiedTooLarge
		}
		m.Bytes += file.Bytes
	}
	return m, validateManifest(m, maxUnifiedBytes)
}

func validateUnified(ctx context.Context, dir string, m manifest) error {
	db, err := openUnified(filepath.Join(dir, unifiedDB), true)
	if err != nil {
		return err
	}
	defer db.Close()
	objects, err := schemaObjects(ctx, db)
	expected := map[string]string{}
	for _, t := range unifiedSchemaTables(m.Schema) {
		expected[t.name] = t.ddl()
	}
	if m.Schema >= 3 {
		expected[carriedIdentityRefs] = carriedIdentityRefsDDL
	}
	if err != nil || len(objects) != len(expected) {
		return errInvalid
	}
	for _, object := range objects {
		if object.kind != "table" || expected[object.name] != object.definition {
			return errInvalid
		}
	}
	if err = checkSQLite(ctx, db); err != nil {
		return err
	}
	if m.Schema >= 6 {
		if err = validateArchiveContactDecisions(ctx, db); err != nil {
			return err
		}
	}
	if m.Schema >= 3 {
		if err = validateIdentityRefs(ctx, db); err != nil {
			return err
		}
	}
	files := map[string]bool{unifiedDB: true}
	for _, field := range unifiedSchemaBlobColumns(m.Schema) {
		refs, err := unifiedBlobRefs(ctx, db, field)
		if err != nil {
			return err
		}
		for _, ref := range refs {
			if !isDigest(ref) {
				return errInvalid
			}
			files["blobs/"+ref[:2]+"/"+ref] = true
		}
	}
	hasSettings := false
	for _, file := range m.Files {
		if file.Name == "settings.json" {
			if err = validateSettings(filepath.Join(dir, file.Name)); err != nil {
				return err
			}
			hasSettings = true
		} else if !files[file.Name] {
			return errInvalid
		} else {
			delete(files, file.Name)
		}
	}
	if len(files) != 0 {
		return errInvalid
	}
	coverage, err := unifiedCoverage(ctx, db, hasSettings, m.Schema)
	if err != nil || !reflect.DeepEqual(coverage, m.Unified.Coverage) {
		return errInvalid
	}
	return nil
}

func WriteUnified(ctx context.Context, dst io.Writer, live, parent string, encrypted bool, code string) (UnifiedManifest, string, error) {
	return writeUnified(ctx, dst, live, parent, encrypted, code, nil)
}

// WriteTransfer signs the allowlisted payload independently of the recovery key.
func WriteTransfer(ctx context.Context, dst io.Writer, live, parent, key string, origin ed25519.PrivateKey) error {
	if key == "" || len(origin) != ed25519.PrivateKeySize {
		return errInvalid
	}
	_, _, err := writeUnified(ctx, dst, live, parent, true, key, origin)
	return err
}

func writeUnified(ctx context.Context, dst io.Writer, live, parent string, encrypted bool, code string, origin ed25519.PrivateKey) (UnifiedManifest, string, error) {
	var err error
	if encrypted && code == "" {
		code, err = recoveryCode()
	}
	if err != nil {
		return UnifiedManifest{}, "", err
	}
	if encrypted {
		code, err = canonicalCode(code)
		if err != nil {
			return UnifiedManifest{}, "", err
		}
	} else if code != "" {
		return UnifiedManifest{}, "", errCode
	}
	dir, err := os.MkdirTemp(parent, "export-")
	if err != nil {
		return UnifiedManifest{}, "", err
	}
	defer os.RemoveAll(dir)
	if err = projectUnified(ctx, dir, live, origin != nil); err != nil {
		return UnifiedManifest{}, "", err
	}
	db, err := openUnified(filepath.Join(dir, unifiedDB), false)
	if err != nil {
		return UnifiedManifest{}, "", err
	}
	recovery, err := carryUnified(ctx, db, live, dir)
	closeErr := db.Close()
	if err != nil {
		return UnifiedManifest{}, "", err
	}
	if closeErr != nil {
		return UnifiedManifest{}, "", closeErr
	}
	files, err := projectUnifiedBlobs(ctx, dir, filepath.Join(live, "blobs"), recovery)
	if err != nil {
		return UnifiedManifest{}, "", err
	}
	m, err := assembleUnified(ctx, dir, files, UnifiedManifest{Version: unifiedVersion, Encrypted: encrypted, CreatedAt: time.Now().UTC().Format(time.RFC3339)})
	if err != nil {
		return UnifiedManifest{}, "", err
	}
	if err = validateUnified(ctx, dir, m); err != nil {
		return UnifiedManifest{}, "", err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return UnifiedManifest{}, "", err
	}
	defer root.Close()
	if origin != nil {
		if err = signOrigin(&m, origin); err != nil {
			return UnifiedManifest{}, "", err
		}
	}
	if err = writeArchive(ctx, dst, root, m, code); err != nil {
		return UnifiedManifest{}, "", err
	}
	return *m.Unified, code, nil
}

func verifyUnified(ctx context.Context, src io.Reader, parent, code string) (string, manifest, error) {
	return verifyUnifiedWithProgress(ctx, src, parent, code, nil)
}

func verifyUnifiedWithProgress(ctx context.Context, src io.Reader, parent, code string, progress func(UnifiedManifest) error) (string, manifest, error) {
	var report func(manifest) error
	if progress != nil {
		report = func(m manifest) error { return progress(*m.Unified) }
	}
	dir, m, err := stageArchiveWithManifest(ctx, src, parent, code, maxUnifiedBytes, unifiedScope, report)
	if err == nil {
		err = validateUnified(ctx, dir, m)
		if err != nil {
			os.RemoveAll(dir)
		}
	}
	return dir, m, err
}

func VerifyUnified(ctx context.Context, src io.Reader, parent, code string) (UnifiedManifest, error) {
	return VerifyUnifiedWithProgress(ctx, src, parent, code, nil)
}

func VerifyUnifiedWithProgress(ctx context.Context, src io.Reader, parent, code string, progress func(UnifiedManifest) error) (UnifiedManifest, error) {
	dir, m, err := verifyUnifiedWithProgress(ctx, src, parent, code, progress)
	if err != nil {
		return UnifiedManifest{}, err
	}
	defer os.RemoveAll(dir)
	return *m.Unified, nil
}

func writeUnifiedManifest(dir string, m manifest) error {
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, manifestName), data, 0o600)
}
