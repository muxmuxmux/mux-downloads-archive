package portablebackup

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

type restoredKey struct{ table, match string }

// These keys identify rows published by the offline materializers. They are
// matched only against the freshly created databases, never a signed-in store
// where an unrelated record could have reused an archive ID.
var restoredKeys = map[string]restoredKey{
	"contact_decisions":      {"live.most_merge_op", "d.op_id=s.op_id"},
	"people":                 {"live.most_person", "d.id=s.id"},
	"identities":             {"live.most_identity", "d.id=s.id AND s.face_photo IS json_extract(d.extra,'$.face_photo')"},
	"identity_keys":          {"live.most_identity_key", "d.identity_id=s.identity_id AND d.type=s.kind AND d.value=s.value"},
	"person_identities":      {"live.most_person_identity", "d.person_id=s.person_id AND d.identity_id=s.identity_id"},
	"contact_details":        {"live.most_pref", "d.scope=s.scope AND d.key=s.key AND d.value=s.value"},
	"device_contact_details": {"live.most_identity", "d.id=s.identity_id AND d.network=s.network AND json(d.extra->'$.contact_details') = json(s.details)"},
	"google_photos":          {"live.most_gphotos_photo", "d.id=s.id"},
	"google_photo_tags":      {"live.most_gphotos_tag", "d.photo_id=s.photo_id AND d.name_key=s.name_key"},
	"google_photo_media":     {"live.most_gphotos_media", "d.path=s.path"},
	"google_photo_imports":   {"live.most_gphotos_part", "d.id=s.id"},
	"google_photo_faces":     {"live.most_identity", "d.id=s.identity_id AND s.photo_id IS json_extract(d.extra,'$.face_photo') AND s.person_id IS (SELECT min(p.person_id) FROM live.most_person_identity p WHERE p.identity_id=d.id)"},
	"photo_choices":          {"live.most_pref", "d.scope=s.scope AND d.key='photo' AND s.conversation='' AND s.members=0"},
	"default_channels":       {"live.most_pref", "d.scope=s.scope AND d.key='default_channel'"},
	"pins":                   {"live.most_pin", "d.thread_key=s.thread_key"},
	"archived_threads":       {"live.most_archive", "d.thread_key=s.thread_key"},
	"drafts":                 {"live.most_draft", "d.thread_key=s.thread_key"},
	"discovery_overrides":    {"live.most_discovery_always_show", "d.number=s.number"},
	"labels":                 {"live.most_label", "d.id=s.id"},
	"blast_groups":           {"live.most_blast_group", "d.id=s.id"},
	"blast_templates":        {"live.most_blast_template", "d.id=s.id"},
	"graph_entities":         {"graph.g_entity", "d.id=s.id"},
	"graph_observations":     {"graph.g_observation", "d.id=s.id AND d.source_ref=s.source_ref AND d.account_id=s.account_id"},
	"graph_claims":           {"graph.g_claim", "d.id=s.id AND d.object IS s.object"},
	"graph_evidence":         {"graph.g_claim_evidence", "d.claim_id=s.claim_id AND d.observation_id=s.observation_id"},
	"graph_claim_links":      {"graph.g_claim_link", "d.from_claim=s.from_claim AND d.to_claim=s.to_claim AND d.kind=s.kind"},
	"graph_edits":            {"graph.g_user_op", "d.op_id=s.id"},
}

// foldCarried retains the complement of the fresh materialization. Already
// carried rows keep their namespace, even across repeated transfers.
func foldCarried(ctx context.Context, recovery, stage, archiveID string, selected manifest) (int64, error) {
	db, err := openUnified(filepath.Join(recovery, unifiedDB), false)
	if err != nil {
		return 0, err
	}
	defer db.Close()
	if err = attachUnified(ctx, db, "live", filepath.Join(stage, "most.db"), true); err != nil {
		return 0, err
	}
	err = attachUnified(ctx, db, "graph", filepath.Join(stage, "graph.db"), true)
	hasGraph := err == nil
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return 0, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	for _, table := range unifiedTables {
		from := " FROM " + table.name + " s"
		cols := strings.TrimPrefix(table.columnNames(), "network, ")
		// The source is the only relation in this SELECT, so the stable key match
		// in the correlated query can qualify its own columns independently.
		if key, ok := restoredKeys[table.name]; ok && (table.category != "graph" || hasGraph) {
			from += " WHERE NOT EXISTS(SELECT 1 FROM " + key.table + " d WHERE " + key.match + ")"
		}
		query := "INSERT INTO " + table.carried().name + " (" + table.carried().columnNames() + ") SELECT network, ?, " + cols + from
		if _, err = tx.ExecContext(ctx, query, archiveID); err != nil {
			return 0, err
		}
	}
	if err = recordIdentityRefs(ctx, tx, archiveID); err != nil {
		return 0, err
	}
	for _, table := range unifiedTables {
		if _, err = tx.ExecContext(ctx, "DELETE FROM "+table.name); err != nil {
			return 0, err
		}
	}
	if err = tx.Commit(); err != nil {
		return 0, err
	}

	refs := map[string]bool{}
	for _, field := range unifiedSchemaBlobColumns(unifiedVersion) {
		values, err := unifiedBlobRefs(ctx, db, field)
		if err != nil {
			return 0, err
		}
		for _, hash := range values {
			refs["blobs/"+hash[:2]+"/"+hash] = true
		}
	}
	if err = db.Close(); err != nil {
		return 0, err
	}
	var retained []entry
	for _, file := range selected.Files {
		if refs[file.Name] {
			retained = append(retained, file)
			continue
		}
		if file.Name != unifiedDB {
			if err = os.Remove(filepath.Join(recovery, file.Name)); err != nil {
				return 0, err
			}
		}
	}
	m, err := assembleUnified(ctx, recovery, retained, *selected.Unified)
	if err != nil {
		return 0, err
	}
	if err = validateUnified(ctx, recovery, m); err != nil {
		return 0, err
	}
	if err = writeUnifiedManifest(recovery, m); err != nil {
		return 0, err
	}
	var count int64
	for _, row := range m.Unified.Coverage {
		count += row.Rows
	}
	return count, nil
}

func savedUnified(ctx context.Context, path string) (manifest, error) {
	root, err := os.OpenRoot(path)
	if err != nil {
		return manifest{}, err
	}
	defer root.Close()
	input, err := root.Open(manifestName)
	if err != nil {
		return manifest{}, err
	}
	defer input.Close()
	data, err := io.ReadAll(io.LimitReader(input, maxManifestBytes+1))
	if err != nil || len(data) > maxManifestBytes {
		return manifest{}, errInvalid
	}
	m, err := parseManifest(data, maxUnifiedBytes, unifiedScope)
	if err != nil {
		return manifest{}, err
	}
	// Validate bytes before SQLite sees the saved index or the next archive
	// trusts a carried external reference.
	for _, file := range m.Files {
		if err = writeEntry(ctx, io.Discard, root, file); err != nil {
			return manifest{}, err
		}
	}
	return m, validateUnified(ctx, path, m)
}

func unifiedArchiveID(m manifest) string {
	for _, file := range m.Files {
		if file.Name == unifiedDB {
			return file.SHA256
		}
	}
	return ""
}

// carryUnified copies only dormant tables, leaving live projections and their
// identifiers independent. Older saved selections are classified by replaying
// the original fresh restore offline, so later live edits cannot revive a
// previously materialized row or hide an unrelated dormant row.
func carryUnified(ctx context.Context, db *sql.DB, live, scratch string) (string, error) {
	recovery := filepath.Join(live, unifiedRecoveryDir)
	info, err := os.Lstat(recovery)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", errInvalid
	}
	m, err := savedUnified(ctx, recovery)
	if err != nil {
		return "", err
	}
	if m.Schema >= 2 {
		for _, row := range m.Unified.Coverage {
			if row.Rows != row.CarriedRows {
				return "", errInvalid
			}
		}
	}
	hasIdentityRefs := m.Schema >= 3
	if m.Schema == 1 {
		stage, err := os.MkdirTemp(scratch, "legacy-recovery-")
		if err != nil {
			return "", err
		}
		upgraded := filepath.Join(stage, unifiedRecoveryDir)
		if err = os.Mkdir(upgraded, 0o700); err != nil {
			return "", err
		}
		selection, err := selectUnified(ctx, recovery, upgraded, UnifiedSelection{}, m)
		if err != nil {
			return "", err
		}
		if err = materializeStore(ctx, stage, upgraded, selection); err != nil {
			return "", err
		}
		if _, err = foldCarried(ctx, upgraded, stage, unifiedArchiveID(m), selection); err != nil {
			return "", err
		}
		recovery = upgraded
		hasIdentityRefs = true
	}
	if err = attachUnified(ctx, db, "saved", filepath.Join(recovery, unifiedDB), true); err != nil {
		return "", err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	version := m.Schema
	if m.Schema == 1 {
		version = unifiedVersion // The offline replay above wrote the current recovery shape.
	}
	for _, t := range unifiedBaseTables(version) {
		table := t.carried()
		if _, err = tx.ExecContext(ctx, "INSERT OR IGNORE INTO "+table.name+" SELECT "+table.columnNames()+" FROM saved."+table.name); err != nil {
			return "", err
		}
	}
	if hasIdentityRefs {
		if _, err = tx.ExecContext(ctx, "INSERT INTO "+carriedIdentityRefs+" SELECT * FROM saved."+carriedIdentityRefs); err != nil {
			return "", err
		}
	}
	if err = tx.Commit(); err != nil {
		return "", err
	}
	return filepath.Join(recovery, "blobs"), nil
}
