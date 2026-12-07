package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const (
	statusMediaGrace        = 48 * time.Hour
	statusMediaDryRunMarker = "story-media-dry-run"
	statusMediaStopMarker   = ".disable-story-media-reclaim"
)

var statusBlobHash = regexp.MustCompile(`(?i)[a-f0-9]{64}`)

type statusMediaReport struct {
	Candidates, Referenced, Unreferenced, Unclassified int
	UnreferencedBytes                                  int64
}

func (c *Core) reclaimExpiredStatusMedia() {
	if _, err := os.Lstat(filepath.Join(c.cfg.DataDir, statusMediaStopMarker)); !errors.Is(err, os.ErrNotExist) {
		return
	}
	// A dry-run marker of any type disables deletion.
	_, markerErr := os.Lstat(filepath.Join(c.cfg.DataDir, statusMediaDryRunMarker))
	dryRun := !errors.Is(markerErr, os.ErrNotExist)
	ctx, cancel := context.WithTimeout(c.ctx, 10*time.Second)
	defer cancel()
	report, candidates, err := scanExpiredStatusMedia(ctx, c.readDB, c.cfg.DataDir, c.now())
	if err != nil {
		// SQLite and filesystem errors can include private paths or identifiers.
		c.log.Warn().Msg("WhatsApp Status media scan incomplete")
		return
	}
	if report.Candidates == 0 && !dryRun {
		return
	}
	var deleted int
	var deletedBytes int64
	if !dryRun && report.Unclassified == 0 && len(candidates) != 0 {
		deleted, deletedBytes, err = removeExpiredStatusMedia(ctx, c.cfg.DataDir, candidates)
	}
	c.log.Info().Int("candidates", report.Candidates).Int("referenced", report.Referenced).
		Int("no_visible_reference", report.Unreferenced).Int("unclassified", report.Unclassified).
		Int64("no_visible_reference_bytes", report.UnreferencedBytes).
		Int("deleted", deleted).Int64("deleted_bytes", deletedBytes).
		Bool("dry_run", dryRun).Bool("removal_incomplete", err != nil).Msg("WhatsApp Status media maintenance")
}

func removeExpiredStatusMedia(ctx context.Context, dataDir string, candidates map[string]os.FileInfo) (int, int64, error) {
	root, err := os.OpenRoot(filepath.Join(dataDir, "blobs"))
	if err != nil {
		return 0, 0, err
	}
	defer root.Close()
	var deleted int
	var bytes int64
	for hash, scanned := range candidates {
		if err := ctx.Err(); err != nil {
			return deleted, bytes, err
		}
		path := filepath.Join(hash[:2], hash)
		current, err := root.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return deleted, bytes, err
		}
		if !current.Mode().IsRegular() || !os.SameFile(current, scanned) ||
			current.Size() != scanned.Size() || !current.ModTime().Equal(scanned.ModTime()) {
			continue
		}
		if err = root.Remove(path); err != nil {
			return deleted, bytes, err
		}
		deleted++
		bytes += current.Size()
	}
	return deleted, bytes, nil
}

func scanExpiredStatusMedia(ctx context.Context, main *sql.DB, dataDir string, now time.Time) (statusMediaReport, map[string]os.FileInfo, error) {
	var report statusMediaReport
	tx, err := main.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return report, nil, err
	}
	defer tx.Rollback()
	expiredRows, blobs, err := expiredStatusBlobCandidates(ctx, tx, dataDir, now)
	if err != nil || len(blobs) == 0 {
		return report, nil, err
	}
	report.Candidates = len(blobs)
	mark := func(value string) {
		markHashes(value, blobs)
		// JSON can escape a character in a canonical reference. Visit the original
		// string tokens, including duplicate keys, without rewriting stored data.
		if strings.Contains(value, `\`) && json.Valid([]byte(value)) {
			decoder := json.NewDecoder(strings.NewReader(value))
			for {
				token, err := decoder.Token()
				if err != nil {
					break
				}
				if decoded, ok := token.(string); ok {
					markHashes(decoded, blobs)
				}
			}
		}
	}
	opaque, err := scanStatusMediaReferences(ctx, tx, expiredRows, mark)
	if err != nil {
		return report, nil, err
	}
	report.Unclassified += opaque
	opaque, err = scanOtherStatusMediaStores(ctx, dataDir, mark)
	if err != nil {
		return report, nil, err
	}
	report.Unclassified += opaque
	report.Referenced = report.Candidates - len(blobs)
	report.Unreferenced = len(blobs)
	for _, size := range blobs {
		report.UnreferencedBytes += size.Size()
	}
	return report, blobs, nil
}

func markHashes(value string, blobs map[string]os.FileInfo) {
	for _, hash := range statusBlobHash.FindAllString(value, -1) {
		delete(blobs, strings.ToLower(hash))
	}
}

func expiredStatusBlobCandidates(ctx context.Context, tx *sql.Tx, dataDir string, now time.Time) (map[int64]string, map[string]os.FileInfo, error) {
	root, err := os.OpenRoot(filepath.Join(dataDir, "blobs"))
	if err != nil {
		return nil, nil, err
	}
	defer root.Close()
	rows, err := tx.QueryContext(ctx, `
		SELECT item.id, item.blob_ref
		FROM most_item AS item
		JOIN most_conversation AS feed ON feed.id = item.conversation_id AND feed.kind = 'story_feed'
		JOIN most_account AS account ON account.id = feed.account_id AND account.network = 'whatsapp'
		LEFT JOIN most_item AS original ON item.relation_type = 'edit' AND original.native_id = item.relates_to
		    AND original.conversation_id = item.conversation_id AND original.account_id = item.account_id
		    AND original.sender_identity_id = item.sender_identity_id AND original.kind = 'story'
		    AND original.relation_type = ''
		WHERE item.account_id = account.id AND item.kind = 'story' AND item.blob_ref <> ''
		  AND (item.relation_type = '' OR original.id IS NOT NULL)
		  AND COALESCE(original.ts, item.ts) BETWEEN 1 AND ?`,
		now.Add(-24*time.Hour-statusMediaGrace).UnixMilli())
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	expiredRows := make(map[int64]string)
	blobs := make(map[string]os.FileInfo)
	for rows.Next() {
		var id int64
		var hash string
		if err := rows.Scan(&id, &hash); err != nil {
			return nil, nil, err
		}
		if len(hash) != 64 || hash != strings.ToLower(hash) || !statusBlobHash.MatchString(hash) {
			continue
		}
		info, err := root.Lstat(filepath.Join(hash[:2], hash))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		if info.Mode().IsRegular() && !info.ModTime().After(now.Add(-statusMediaGrace)) {
			expiredRows[id] = hash
			blobs[hash] = info
		}
	}
	return expiredRows, blobs, rows.Err()
}

func scanStatusMediaReferences(ctx context.Context, tx *sql.Tx, expiredRows map[int64]string, mark func(string)) (int, error) {
	tables, err := tx.QueryContext(ctx, `SELECT name, type FROM pragma_table_list
		WHERE schema='main' AND type IN ('table','virtual') AND name NOT LIKE 'sqlite\_%' ESCAPE '\'`)
	if err != nil {
		return 0, err
	}
	var names []string
	opaque := 0
	for tables.Next() {
		var name, kind string
		if err := tables.Scan(&name, &kind); err != nil {
			tables.Close()
			return 0, err
		}
		if kind == "table" {
			names = append(names, name)
		} else if name != "most_fts" && name != "most_identity_fts" {
			opaque++
		}
	}
	err = tables.Err()
	tables.Close()
	if err != nil {
		return 0, err
	}
	for _, name := range names {
		count, err := scanStatusMediaTable(ctx, tx, name, expiredRows, mark)
		if err != nil {
			return 0, err
		}
		opaque += count
	}
	return opaque, nil
}

func scanStatusMediaTable(ctx context.Context, tx *sql.Tx, table string, expiredRows map[int64]string, mark func(string)) (int, error) {
	name := `"` + strings.ReplaceAll(table, `"`, `""`) + `"`
	rows, err := tx.QueryContext(ctx, "SELECT * FROM "+name)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		return 0, err
	}
	values, dest := make([]any, len(columns)), make([]any, len(columns))
	idIndex := -1
	for i, column := range columns {
		dest[i] = &values[i]
		if table == "most_item" && column == "id" {
			idIndex = i
		}
	}
	opaque := 0
	for rows.Next() {
		if err = rows.Scan(dest...); err != nil {
			return 0, err
		}
		var expiredHash string
		if idIndex >= 0 {
			if id, ok := values[idIndex].(int64); ok {
				expiredHash = expiredRows[id]
			}
		}
		for i, value := range values {
			switch v := value.(type) {
			case string:
				if expiredHash != "" {
					switch columns[i] {
					case "blob_ref":
						continue
					case "payload":
						for _, hash := range statusBlobHash.FindAllString(v, -1) {
							if !strings.EqualFold(hash, expiredHash) {
								mark(hash)
							}
						}
						v = stripExpiredStatusMediaURL(v, expiredHash)
					}
				}
				mark(v)
			case []byte:
				if len(v) != 0 {
					if !statusMediaCryptographicColumn(table, columns[i]) {
						opaque++
					}
					mark(string(v))
				}
			}
		}
	}
	return opaque, rows.Err()
}

// These pinned whatsmeow columns hold protocol keys, signatures or cryptographic state.
// Message buffers and any new or unknown binary columns still block reclamation.
func statusMediaCryptographicColumn(table, column string) bool {
	switch table {
	case "whatsmeow_device":
		switch column {
		case "noise_key", "identity_key", "signed_pre_key", "signed_pre_key_sig", "adv_key",
			"adv_details", "adv_account_sig", "adv_account_sig_key", "adv_device_sig":
			return true
		}
	case "whatsmeow_identity_keys":
		return column == "identity"
	case "whatsmeow_pre_keys", "whatsmeow_message_secrets":
		return column == "key"
	case "whatsmeow_sessions":
		return column == "session"
	case "whatsmeow_sender_keys":
		return column == "sender_key"
	case "whatsmeow_app_state_sync_keys":
		return column == "key_id" || column == "key_data" || column == "fingerprint"
	case "whatsmeow_app_state_version":
		return column == "hash"
	case "whatsmeow_app_state_mutation_macs":
		return column == "index_mac" || column == "value_mac"
	case "whatsmeow_privacy_tokens":
		return column == "token"
	case "whatsmeow_nct_salt":
		return column == "salt"
	}
	return false
}

func stripExpiredStatusMediaURL(payload, hash string) string {
	var content map[string]json.RawMessage
	if json.Unmarshal([]byte(payload), &content) != nil {
		return payload
	}
	url := "mxc://most.local/" + hash
	removed := 0
	remove := func(fields map[string]json.RawMessage) {
		var value string
		if json.Unmarshal(fields["url"], &value) == nil && value == url {
			delete(fields, "url")
			removed++
		}
	}
	remove(content)
	if raw, ok := content["m.new_content"]; ok {
		var edited map[string]json.RawMessage
		if json.Unmarshal(raw, &edited) == nil {
			remove(edited)
			content["m.new_content"], _ = json.Marshal(edited)
		}
	}
	scrubbed, err := json.Marshal(content)
	if err != nil || strings.Count(strings.ToLower(payload), hash)-strings.Count(strings.ToLower(string(scrubbed)), hash) != removed {
		return payload
	}
	return string(scrubbed)
}

func scanOtherStatusMediaStores(ctx context.Context, dataDir string, mark func(string)) (int, error) {
	entries, err := os.ReadDir(dataDir)
	if err != nil {
		return 0, err
	}
	var opaque int
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		switch entry.Name() {
		case "most.db", "most.db-wal", "most.db-shm", "graph.db-wal", "graph.db-shm",
			// The MCP server's database holds clients, activity and drafts, never blob handles.
			"mcp.db", "mcp.db-wal", "mcp.db-shm",
			"blobs", "cache", "logs", "host.lock", coreRootLockName, "graph.disabled",
			statusMediaDryRunMarker, statusMediaStopMarker:
			if entry.Type()&os.ModeSymlink != 0 {
				opaque++
			}
		case "graph.db":
			if entry.Type().IsRegular() {
				count, err := scanStatusGraphDB(ctx, filepath.Join(dataDir, entry.Name()), mark)
				if err != nil {
					return 0, err
				}
				opaque += count
			} else {
				opaque++
			}
		case "secrets.enc":
			// This store contains credentials and keys, never local blob handles.
			if !entry.Type().IsRegular() {
				opaque++
			}
		case "settings.json", "secrets.json":
			info, err := entry.Info()
			if err != nil {
				return 0, err
			}
			if !info.Mode().IsRegular() || info.Size() > 1<<20 {
				opaque++
				continue
			}
			data, err := os.ReadFile(filepath.Join(dataDir, entry.Name()))
			if err != nil {
				return 0, err
			}
			mark(string(data))
			if !json.Valid(data) {
				opaque++
			}
		default:
			opaque++
		}
	}
	return opaque, nil
}

func scanStatusGraphDB(ctx context.Context, path string, mark func(string)) (int, error) {
	dsn := (&url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&_query_only=true"}).String()
	db, err := sql.Open("sqlite3", dsn)
	if err != nil {
		return 0, err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	return scanStatusMediaReferences(ctx, tx, nil, mark)
}
