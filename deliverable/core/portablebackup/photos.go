package portablebackup

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"

	_ "github.com/mattn/go-sqlite3"

	"most/core/sources/gphotos"
	"most/core/store"
)

const localBlobPrefix = "mxc://most.local/"

// stagePhotoSnapshot stages the app-owned Takeout index and linked people.
// It must be called with the live data owner preventing blob deletion for its
// duration. The read-only SQLite attachment sees committed WAL data, and the
// transaction gives all projected tables the same source read snapshot.
func stagePhotoSnapshot(ctx context.Context, sourceDB, sourceBlobs, parent string) (stage string, m manifest, err error) {
	dir, err := os.MkdirTemp(parent, ".most-export-")
	if err != nil {
		return "", m, err
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(dir)
		}
	}()

	dbFile := filepath.Join(dir, "most.db")
	digests, schema, err := snapshotPhotoDB(ctx, sourceDB, dbFile)
	if err != nil {
		return "", m, err
	}
	database, err := fileEntry(ctx, dbFile, "most.db")
	if err != nil {
		return "", m, err
	}
	m = manifest{Version: formatVersion, Schema: schema, Scope: photoScope, Bytes: database.Bytes, Files: []entry{database}}
	settingsPath := filepath.Join(dir, "settings.json")
	if present, err := snapshotSettings(filepath.Join(filepath.Dir(sourceDB), "settings.json"), settingsPath); err != nil {
		return "", m, err
	} else if present {
		settings, err := fileEntry(ctx, settingsPath, "settings.json")
		if err != nil {
			return "", m, err
		}
		m.Bytes += settings.Bytes
		m.Files = append(m.Files, settings)
	}
	if len(digests) > maxEntries-len(m.Files) {
		return "", m, errInvalid
	}
	if len(digests) != 0 {
		root, err := os.OpenRoot(sourceBlobs)
		if err != nil {
			return "", m, err
		}
		defer root.Close()
		for _, digest := range digests {
			item, err := stageBlob(ctx, root, dir, digest)
			if err != nil {
				return "", m, err
			}
			m.Bytes += item.Bytes
			m.Files = append(m.Files, item)
		}
	}
	sort.Slice(m.Files, func(i, j int) bool { return m.Files[i].Name < m.Files[j].Name })
	if err = validateManifest(m, m.Bytes); err != nil {
		return "", m, err
	}
	return dir, m, nil
}

func sqliteURI(filename string, options url.Values) string {
	return (&url.URL{Scheme: "file", Path: filename, RawQuery: options.Encode()}).String()
}

func snapshotPhotoDB(ctx context.Context, sourceDB, dest string) ([]string, int, error) {
	db, err := sql.Open("sqlite3", sqliteURI(dest, url.Values{"_foreign_keys": {"1"}, "_busy_timeout": {"5000"}}))
	if err != nil {
		return nil, 0, err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	st := store.New(db)
	if err := st.Upgrade(ctx); err != nil {
		return nil, 0, err
	}
	var schema int
	if err := db.QueryRowContext(ctx, `SELECT version FROM most_version`).Scan(&schema); err != nil {
		return nil, 0, err
	}
	if _, err = db.ExecContext(ctx, `ATTACH DATABASE ? AS source`, sqliteURI(sourceDB, url.Values{"mode": {"ro"}})); err != nil {
		return nil, 0, err
	}
	if err = copyPhotoRows(ctx, db, schema); err != nil {
		return nil, 0, err
	}
	var count int
	if err = db.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM most_gphotos_photo) +
		(SELECT count(*) FROM most_identity WHERE network = 'gphotos') +
		(SELECT count(*) FROM most_gphotos_part)`).Scan(&count); err != nil {
		return nil, 0, err
	}
	if count > 0 {
		if err = gphotos.EnsureAccount(ctx, st); err != nil {
			return nil, 0, err
		}
	}
	digests, err := photoAvatarDigests(ctx, db)
	if err != nil {
		return nil, 0, err
	}
	return digests, schema, db.Close()
}

func copyPhotoRows(ctx context.Context, db *sql.DB, schema int) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var sourceVersion int
	if err = tx.QueryRowContext(ctx, `SELECT version FROM source.most_version`).Scan(&sourceVersion); err != nil {
		return err
	}
	if sourceVersion != schema {
		return errors.New("source database schema unsupported for snapshot")
	}
	for _, statement := range photoProjection {
		if _, err = tx.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("snapshot photo index: %w", err)
		}
	}
	return tx.Commit()
}

// The destination is created with the current schema. Device URI/ID columns
// retain their empty defaults. Completion rows omit retry and error state.
var photoProjection = []string{
	`INSERT INTO most_gphotos_photo (id, photo_key, title, taken_ts, size, media_path, city, region, country, lat1, lon1, updated_ts)
	 SELECT id, photo_key, title, taken_ts, size, media_path, city, region, country, lat1, lon1, updated_ts FROM source.most_gphotos_photo`,
	`INSERT INTO most_gphotos_tag (photo_id, name_key) SELECT photo_id, name_key FROM source.most_gphotos_tag`,
	`INSERT INTO most_gphotos_media (path, size) SELECT path, size FROM source.most_gphotos_media`,
	`INSERT INTO most_gphotos_part (id, name, size, origin, export_id, part_index, state, bytes, sidecars, photos, updated_ts, done_ts)
	 SELECT id, name, size, origin, export_id, part_index, state, bytes, sidecars, photos, updated_ts, done_ts
	 FROM source.most_gphotos_part WHERE state = 'done'`,
	`INSERT INTO most_identity (id, network, native_id, display_name, avatar, extra)
	 SELECT id, network, native_id, display_name,
		CASE WHEN avatar LIKE 'mxc://most.local/%' THEN avatar ELSE '' END,
		CASE WHEN json_valid(extra) AND json_type(extra, '$.face_photo') = 'integer'
			THEN json_object('face_photo', json_extract(extra, '$.face_photo')) ELSE '{}' END
	 FROM source.most_identity WHERE network = 'gphotos'`,
	`INSERT INTO most_person (id, display_name, avatar, is_self, include_groups, tier)
	 SELECT id, display_name, CASE WHEN avatar LIKE 'mxc://most.local/%' THEN avatar ELSE '' END, is_self, include_groups, tier
	 FROM source.most_person p WHERE EXISTS (
		SELECT 1 FROM source.most_person_identity link JOIN most_identity i ON link.identity_id = i.id WHERE link.person_id = p.id)`,
	`INSERT INTO most_person_identity (person_id, identity_id, source, confidence)
	 SELECT link.person_id, link.identity_id, link.source, link.confidence
	 FROM source.most_person_identity link
	 JOIN most_identity i ON link.identity_id = i.id
	 JOIN most_person p ON link.person_id = p.id`,
}

func photoAvatarDigests(ctx context.Context, db *sql.DB) ([]string, error) {
	rows, err := db.QueryContext(ctx, `SELECT avatar FROM most_identity WHERE avatar <> '' UNION
		SELECT avatar FROM most_person WHERE avatar <> '' ORDER BY avatar`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var digests []string
	for rows.Next() {
		var uri string
		if err = rows.Scan(&uri); err != nil {
			return nil, err
		}
		hash, ok := strings.CutPrefix(uri, localBlobPrefix)
		if !ok || !isDigest(hash) {
			return nil, errors.New("invalid local avatar in portable snapshot")
		}
		if len(digests) >= maxEntries-1 {
			return nil, errInvalid
		}
		digests = append(digests, hash)
	}
	return digests, rows.Err()
}

func stageBlob(ctx context.Context, source *os.Root, dest, digest string) (entry, error) {
	name := digest[:2] + "/" + digest
	info, err := source.Lstat(name)
	if err != nil || !info.Mode().IsRegular() {
		return entry{}, errors.New("portable snapshot needs a missing local avatar")
	}
	return stageKnownBlob(ctx, source, dest, digest, info.Size())
}

func stageKnownBlob(ctx context.Context, source *os.Root, dest, digest string, size int64) (entry, error) {
	name := digest[:2] + "/" + digest
	file, err := source.Open(name)
	if err != nil {
		return entry{}, err
	}
	defer file.Close()

	item := entry{"blobs/" + name, size, digest}
	p := filepath.Join(dest, item.Name)
	if err = os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return entry{}, err
	}
	out, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return entry{}, err
	}
	defer out.Close()
	if err = copyEntry(ctx, out, file, item, true); err != nil {
		_ = out.Close()
		if cleanupErr := os.Remove(p); cleanupErr != nil {
			return entry{}, cleanupErr
		}
		return entry{}, err
	}
	return item, out.Close()
}

func fileEntry(ctx context.Context, file, name string) (entry, error) {
	in, err := os.Open(file)
	if err != nil {
		return entry{}, err
	}
	defer in.Close()
	h := sha256.New()
	n, err := io.Copy(h, cancelReader{ctx, in})
	return entry{name, n, hex.EncodeToString(h.Sum(nil))}, err
}
