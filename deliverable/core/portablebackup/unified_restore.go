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
	"strings"
	"time"

	"most/core/graph"
	"most/core/store"
)

const unifiedRecoveryDir = "portable-recovery"
const unifiedTokenPrefix = ".most-unified-"

type UnifiedRestore struct {
	Manifest         UnifiedManifest `json:"manifest"`
	Token            string          `json:"token"`
	SelectedRows     int64           `json:"selectedRows"`
	MaterializedRows int64           `json:"materializedRows"`
	RecoveryOnlyRows int64           `json:"recoveryOnlyRows"`
}

func validateSelection(m UnifiedManifest, selection UnifiedSelection) error {
	categories, networks := map[string]bool{}, map[string]bool{"local": true}
	for _, t := range unifiedTables {
		categories[t.category] = true
	}
	for _, row := range m.Coverage {
		networks[row.Network] = true
	}
	if len(selection.Categories) > len(categories) || len(selection.Networks) > 512 {
		return errInvalid
	}
	for _, category := range selection.Categories {
		if !categories[category] {
			return errInvalid
		}
	}
	for _, network := range selection.Networks {
		if !networks[network] {
			return errInvalid
		}
	}
	return nil
}

func includes(list []string, value string) bool {
	if list == nil {
		return true
	}
	for _, entry := range list {
		if entry == value {
			return true
		}
	}
	return false
}

func selectionNetworks(selection UnifiedSelection) (string, []any) {
	if selection.Networks == nil {
		return "1", nil
	}
	alternatives := []string{"network='local'"}
	var args []any
	for _, network := range selection.Networks {
		if network == "local" {
			continue
		}
		alternatives = append(alternatives, "network=?")
		args = append(args, network)
	}
	return "(" + strings.Join(alternatives, " OR ") + ")", args
}

func selectUnified(ctx context.Context, source, dest string, selection UnifiedSelection, original manifest) (manifest, error) {
	if err := validateSelection(*original.Unified, selection); err != nil {
		return manifest{}, err
	}
	db, err := openUnified(filepath.Join(dest, unifiedDB), false)
	if err != nil {
		return manifest{}, err
	}
	defer db.Close()
	if err = createUnified(ctx, db); err != nil {
		return manifest{}, err
	}
	if err = attachUnified(ctx, db, "archive", filepath.Join(source, unifiedDB), true); err != nil {
		return manifest{}, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return manifest{}, err
	}
	defer tx.Rollback()
	networkFilter, args := selectionNetworks(selection)
	for _, t := range unifiedSchemaTables(original.Schema) {
		if !includes(selection.Categories, t.category) {
			continue
		}
		query := "INSERT INTO " + t.name + " SELECT " + t.columnNames() + " FROM archive." + t.name + " WHERE " + networkFilter
		if _, err = tx.ExecContext(ctx, query, args...); err != nil {
			return manifest{}, err
		}
	}
	if original.Schema >= 3 && includes(selection.Categories, "contacts") {
		query := "WITH referenced(archive_id,identity_id) AS " + carriedIdentityReferences() +
			" INSERT INTO " + carriedIdentityRefs + " SELECT r.* FROM archive." + carriedIdentityRefs +
			" r WHERE " + networkFilter + " AND (r.archive_id,r.identity_id) IN (SELECT archive_id,identity_id FROM referenced)"
		if _, err = tx.ExecContext(ctx, query, args...); err != nil {
			return manifest{}, err
		}
	}
	if err = tx.Commit(); err != nil {
		return manifest{}, err
	}
	refs := map[string]bool{}
	for _, column := range unifiedSchemaBlobColumns(unifiedVersion) {
		values, err := unifiedBlobRefs(ctx, db, column)
		if err != nil {
			return manifest{}, err
		}
		for _, hash := range values {
			refs["blobs/"+hash[:2]+"/"+hash] = true
		}
	}
	if err = db.Close(); err != nil {
		return manifest{}, err
	}
	from, err := os.OpenRoot(source)
	if err != nil {
		return manifest{}, err
	}
	defer from.Close()
	to, err := os.OpenRoot(dest)
	if err != nil {
		return manifest{}, err
	}
	defer to.Close()
	var files []entry
	for _, file := range original.Files {
		if !refs[file.Name] && !(file.Name == "settings.json" && includes(selection.Categories, "preferences")) {
			continue
		}
		input, err := from.Open(file.Name)
		if err != nil {
			return manifest{}, err
		}
		err = stageEntry(ctx, to, input, file)
		input.Close()
		if err != nil {
			return manifest{}, err
		}
		if file.Name != "settings.json" {
			files = append(files, file)
		}
	}
	summary := *original.Unified
	summary.Version = unifiedVersion
	summary.Origin = nil
	return assembleUnified(ctx, dest, files, summary)
}

type materialization struct{ name, sql string }

var mainMaterialization = []materialization{
	{"people", `INSERT INTO most_person(id,display_name,avatar,is_self,include_groups,tier)
  SELECT id,name,` + `CASE WHEN avatar='' THEN '' ELSE 'mxc://most.local/' || avatar END,is_self,include_groups,tier FROM recovery.people`},
	{"identities", `INSERT INTO most_identity(id,network,native_id,display_name,avatar,extra)
  SELECT id,network,native_id,name,CASE WHEN avatar='' THEN '' ELSE 'mxc://most.local/' || avatar END,
  CASE WHEN face_photo IS NOT NULL AND EXISTS(SELECT 1 FROM recovery.google_photos p WHERE p.id=face_photo)
       THEN json_object('face_photo',face_photo) ELSE '{}' END FROM recovery.identities`},
	{"identity_keys", `INSERT INTO most_identity_key(identity_id,type,value)
  SELECT k.identity_id,k.kind,k.value FROM recovery.identity_keys k JOIN most_identity i ON i.id=k.identity_id`},
	{"person_identities", `INSERT INTO most_person_identity(person_id,identity_id,source,confidence)
  SELECT p.person_id,p.identity_id,p.source,p.confidence FROM recovery.person_identities p
   JOIN most_person a ON a.id=p.person_id JOIN most_identity b ON b.id=p.identity_id`},
	{"contact_decisions", `INSERT INTO most_merge_op(op_id,ts,kind,args)
		SELECT d.op_id,d.timestamp,d.kind,d.args FROM recovery.contact_decisions d
		WHERE NOT EXISTS (
			SELECT 1 FROM json_each(d.args->'$.identities') r
			WHERE NOT EXISTS (SELECT 1 FROM most_identity i WHERE i.network=r.value->>'$.network' AND i.native_id=r.value->>'$.native_id')
			UNION ALL SELECT 1 FROM json_each(d.args->'$.off') r
			WHERE NOT EXISTS (SELECT 1 FROM most_identity i WHERE i.network=r.value->>'$.network' AND i.native_id=r.value->>'$.native_id')
			UNION ALL SELECT 1 FROM json_each(d.args->'$.from') r
			WHERE NOT EXISTS (SELECT 1 FROM most_identity i WHERE i.network=r.value->>'$.network' AND i.native_id=r.value->>'$.native_id')
		)`},

	{"contact_details", `INSERT INTO most_pref(scope,key,value,updated_ts)
   SELECT scope,key,value,updated_ts FROM recovery.contact_details c
   WHERE key GLOB 'contact_detail:*' AND json_valid(value) AND json_type(value)='object'
   AND EXISTS (SELECT 1 FROM most_identity i WHERE c.scope='person:'||i.network||'/'||i.native_id)`},
	{"device_contact_details", `UPDATE most_identity AS i SET extra = json_set(extra, '$.contact_details', json(d.details))
   FROM recovery.device_contact_details d WHERE d.identity_id=i.id AND d.network=i.network
   AND i.network IN ('androidcontacts','maccontacts') AND json_valid(d.details) AND json_type(d.details)='array'`},
	{"google_photos", `INSERT INTO most_gphotos_photo(id,photo_key,title,taken_ts,size,media_path,city,region,country,lat1,lon1,updated_ts)
  SELECT id,photo_key,title,taken_ts,size,media_path,city,region,country,latitude,longitude,updated_ts FROM recovery.google_photos`},
	{"google_photo_tags", `INSERT INTO most_gphotos_tag(photo_id,name_key)
  SELECT t.photo_id,t.name_key FROM recovery.google_photo_tags t JOIN most_gphotos_photo p ON t.photo_id=p.id`},
	{"google_photo_media", `INSERT INTO most_gphotos_media(path,size) SELECT path,size FROM recovery.google_photo_media`},
	{"google_photo_imports", `INSERT INTO most_gphotos_part(id,name,size,origin,export_id,part_index,state,bytes,sidecars,photos,updated_ts,done_ts)
  SELECT id,name,size,origin,export_id,part_index,'done',bytes,sidecars,photos,updated_ts,done_ts FROM recovery.google_photo_imports`},
	{"photo_choices", `INSERT INTO most_pref(scope,key,value,updated_ts)
  SELECT p.scope,'photo',json_object('blob',CASE WHEN p.blob='' THEN '' ELSE 'mxc://most.local/' || p.blob END,
   'identity',p.identity,'logo',p.logo),p.updated_ts FROM recovery.photo_choices p
  WHERE EXISTS(SELECT 1 FROM most_identity i WHERE p.scope='person:'||i.network||'/'||i.native_id)
  AND (p.blob<>'' OR p.logo IN ('bimi','favicon','initials') OR EXISTS(
   SELECT 1 FROM most_identity i WHERE p.identity=i.network||'/'||i.native_id))`},
	{"default_channels", `INSERT INTO most_pref(scope,key,value,updated_ts)
  SELECT p.scope,'default_channel',json_object('address',p.address),p.updated_ts FROM recovery.default_channels p
  WHERE p.account_id='' AND p.conversation='' AND p.address<>'' AND EXISTS(
   SELECT 1 FROM most_identity i WHERE p.scope='person:'||i.network||'/'||i.native_id)`},
	{"pins", `INSERT INTO most_pin(thread_key,pinned,position,updated_ts)
  SELECT p.thread_key,p.pinned,p.position,p.updated_ts FROM recovery.pins p WHERE EXISTS(
   SELECT 1 FROM most_identity i WHERE p.thread_key='person:'||i.network||'/'||i.native_id)`},
	{"archived_threads", `INSERT INTO most_archive(thread_key,archived,archived_ts,updated_ts)
  SELECT p.thread_key,p.archived,p.archived_ts,p.updated_ts FROM recovery.archived_threads p WHERE EXISTS(
   SELECT 1 FROM most_identity i WHERE p.thread_key='person:'||i.network||'/'||i.native_id)`},
	{"drafts", `INSERT INTO most_draft(thread_key,text,updated_ts)
  SELECT p.thread_key,p.body,p.updated_ts FROM recovery.drafts p WHERE EXISTS(
   SELECT 1 FROM most_identity i WHERE p.thread_key='person:'||i.network||'/'||i.native_id)`},
	{"discovery_overrides", `INSERT INTO most_discovery_always_show(number) SELECT number FROM recovery.discovery_overrides`},

	{"labels", `INSERT INTO most_label(id,name,color,created_ts,updated_ts) SELECT id,name,color,created_ts,updated_ts FROM recovery.labels`},
	{"blast_groups", `INSERT INTO most_blast_group(id,name,revision,created_ts) SELECT id,name,revision,created_ts FROM recovery.blast_groups`},
	{"blast_templates", `INSERT INTO most_blast_template(id,name,body) SELECT id,name,body FROM recovery.blast_templates`},
}

var graphMaterialization = []materialization{
	{"graph_entities", `INSERT INTO g_entity(id,type,key,label) SELECT id,kind,key,label FROM recovery.graph_entities`},
	{"graph_observations", `INSERT INTO g_observation(id,source,source_ref,observed_ts,extractor,extractor_version,raw_hash)
  SELECT id,source,'portable:'||id,observed_ts,extractor,extractor_version,raw_hash FROM recovery.graph_observations`},
	{"graph_claims", `INSERT INTO g_claim(id,subject,predicate,object,value,qualifiers,valid_from,valid_to,method,confidence,status,created_ts)
  SELECT c.id,c.subject,c.predicate,o.id,c.value,c.qualifiers,c.valid_from,c.valid_to,c.method,c.confidence,c.status,c.created_ts
  FROM recovery.graph_claims c JOIN g_entity s ON s.id=c.subject LEFT JOIN g_entity o ON o.id=c.object`},
	{"graph_evidence", `INSERT INTO g_claim_evidence(claim_id,observation_id,role)
  SELECT e.claim_id,e.observation_id,e.role FROM recovery.graph_evidence e
  JOIN g_claim c ON c.id=e.claim_id JOIN g_observation o ON o.id=e.observation_id`},
	{"graph_claim_links", `INSERT INTO g_claim_link(from_claim,to_claim,kind)
  SELECT e.from_claim,e.to_claim,e.kind FROM recovery.graph_claim_links e JOIN g_claim c ON c.id=e.from_claim JOIN g_claim d ON d.id=e.to_claim`},
	{"graph_edits", `INSERT INTO g_user_op(op_id,ts,kind,args)
  SELECT id,timestamp,kind,args FROM recovery.graph_edits WHERE kind IN ('hide_person','show_person') AND json_valid(args)`},
}

func materializeRows(ctx context.Context, db *sql.DB, recovery string, statements []materialization) error {
	if err := attachUnified(ctx, db, "recovery", filepath.Join(recovery, unifiedDB), true); err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, statement := range statements {
		if _, err := tx.ExecContext(ctx, statement.sql); err != nil {
			return fmt.Errorf("restore %s: %w", statement.name, err)
		}
	}
	if err = checkSQLite(ctx, tx); err != nil {
		return err
	}
	return tx.Commit()
}

func materializeStore(ctx context.Context, stage, recovery string, m manifest) error {
	file := filepath.Join(stage, "most.db")
	if err := migratePreparedDB(ctx, file); err != nil {
		return err
	}
	options := url.Values{"_foreign_keys": {"on"}, "_journal_mode": {"delete"}}
	db, err := sql.Open("sqlite3", sqliteURI(file, options))
	if err != nil {
		return err
	}
	db.SetMaxOpenConns(1)
	defer db.Close()
	if err = materializeRows(ctx, db, recovery, mainMaterialization); err != nil {
		return err
	}
	// This account is a local index over already-ingested photos. It has no
	// provider session and no import work.
	for _, row := range m.Unified.Coverage {
		if row.Category == "photos" && row.Network == "gphotos" && row.Rows > row.CarriedRows {
			if err := store.New(db).UpsertAccount(ctx, &store.Account{ID: "gphotos:takeout", Kind: "photos", Network: "gphotos", LoginID: "takeout"}); err != nil {
				return err
			}
			break
		}
	}
	if err = db.Close(); err != nil {
		return err
	}
	for _, row := range m.Unified.Coverage {
		if row.Category != "graph" || row.Rows == row.CarriedRows {
			continue
		}
		g, err := graph.New(stage, nil)
		if err != nil {
			return err
		}
		g.Close()
		graphDB, err := sql.Open("sqlite3", sqliteURI(filepath.Join(stage, "graph.db"), options))
		if err != nil {
			return err
		}
		graphDB.SetMaxOpenConns(1)
		err = materializeRows(ctx, graphDB, recovery, graphMaterialization)
		closeErr := graphDB.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
		break
	}
	for _, file := range m.Files {
		switch {
		case file.Name == "settings.json":
			if _, err = snapshotSettings(filepath.Join(recovery, file.Name), filepath.Join(stage, file.Name)); err != nil {
				return err
			}
			settings, err := os.Open(filepath.Join(stage, file.Name))
			if err != nil {
				return err
			}
			syncErr := settings.Sync()
			closeErr := settings.Close()
			if syncErr != nil {
				return syncErr
			}
			if closeErr != nil {
				return closeErr
			}
		case strings.HasPrefix(file.Name, "blobs/"):
			dest := filepath.Join(stage, file.Name)
			if err = os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
				return err
			}
			if err = os.Link(filepath.Join(recovery, file.Name), dest); err != nil {
				return err
			}
		}
	}
	return nil
}

type UnifiedInputReceipt struct {
	Digest    string
	Bytes     int64
	Encrypted bool
}

func PrepareUnified(ctx context.Context, src io.Reader, parent, scratch, code string, selection UnifiedSelection, expected UnifiedInputReceipt) (UnifiedRestore, error) {
	if expected.Bytes <= 0 || expected.Bytes > maxUnifiedStream || !isDigest(expected.Digest) {
		return UnifiedRestore{}, errInvalid
	}
	digest := sha256.New()
	bounded := &io.LimitedReader{R: src, N: expected.Bytes + 1}
	source, original, err := verifyUnified(ctx, io.TeeReader(bounded, digest), scratch, code)
	if err != nil {
		return UnifiedRestore{}, err
	}
	defer os.RemoveAll(source)
	if bounded.N != 1 || hex.EncodeToString(digest.Sum(nil)) != expected.Digest || original.Unified.Encrypted != expected.Encrypted {
		return UnifiedRestore{}, errInvalid
	}
	return prepareUnifiedSnapshot(ctx, source, parent, selection, original)
}

func prepareUnifiedSnapshot(ctx context.Context, source, parent string, selection UnifiedSelection, original manifest) (UnifiedRestore, error) {
	stage, err := os.MkdirTemp(parent, unifiedTokenPrefix)
	if err != nil {
		return UnifiedRestore{}, err
	}
	complete := false
	defer func() {
		if !complete {
			os.RemoveAll(stage)
		}
	}()
	recovery := filepath.Join(stage, unifiedRecoveryDir)
	if err = os.Mkdir(recovery, 0o700); err != nil {
		return UnifiedRestore{}, err
	}
	selected, err := selectUnified(ctx, source, recovery, selection, original)
	if err != nil {
		return UnifiedRestore{}, err
	}
	if err = validateUnified(ctx, recovery, selected); err != nil {
		return UnifiedRestore{}, err
	}
	if err = materializeStore(ctx, stage, recovery, selected); err != nil {
		return UnifiedRestore{}, err
	}
	dormant, err := foldCarried(ctx, recovery, stage, unifiedArchiveID(original), selected)
	if err != nil {
		return UnifiedRestore{}, err
	}
	token := filepath.Base(stage)
	if err = os.WriteFile(filepath.Join(stage, generationMarker), []byte(token), 0o600); err != nil {
		return UnifiedRestore{}, err
	}
	for _, filename := range []string{generationMarker, "most.db", "graph.db", filepath.Join(unifiedRecoveryDir, unifiedDB), filepath.Join(unifiedRecoveryDir, manifestName)} {
		file, err := os.Open(filepath.Join(stage, filename))
		if errors.Is(err, os.ErrNotExist) && filename == "graph.db" {
			continue
		}
		if err != nil {
			return UnifiedRestore{}, err
		}
		syncErr := file.Sync()
		file.Close()
		if syncErr != nil {
			return UnifiedRestore{}, syncErr
		}
	}
	for _, dir := range append(stageDirectories(recovery, selected), stageDirectories(stage, selected)...) {
		if err = syncDir(dir); err != nil {
			return UnifiedRestore{}, err
		}
	}
	if err = syncDir(parent); err != nil {
		return UnifiedRestore{}, err
	}
	var total int64
	for _, row := range selected.Unified.Coverage {
		total += row.Rows
	}
	complete = true
	return UnifiedRestore{
		Manifest: *selected.Unified, Token: token, SelectedRows: total,
		MaterializedRows: total - dormant, RecoveryOnlyRows: dormant,
	}, nil
}

func validUnifiedToken(token string) bool {
	return strings.HasPrefix(token, unifiedTokenPrefix) && validStageID(".most-restore-"+strings.TrimPrefix(token, unifiedTokenPrefix))
}

func ActivateUnified(parent, token string) error {
	if !validUnifiedToken(token) {
		return errInvalid
	}
	stage := filepath.Join(parent, token)
	prepared, err := hasGeneration(stage, token)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if !prepared {
		active, err := hasGeneration(filepath.Join(parent, liveName), token)
		if err != nil {
			return err
		}
		if !active {
			return errInvalid
		}
		return syncDir(parent)
	}
	dir, err := os.Open(parent)
	if err != nil {
		return err
	}
	defer dir.Close()
	if err = installFreshDirectory(int(dir.Fd()), token, liveName); err != nil {
		return err
	}
	return dir.Sync()
}

func DiscardUnified(parent, token string) error {
	if !validUnifiedToken(token) {
		return errInvalid
	}
	stage := filepath.Join(parent, token)
	prepared, err := hasGeneration(stage, token)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if !prepared {
		if _, err = os.Lstat(stage); errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return errInvalid
	}
	if err = os.RemoveAll(stage); err != nil {
		return err
	}
	return syncDir(parent)
}

// CleanupUnified removes abandoned private staging. The host can retain a
// pending token when recovering its own activation confirmation.
func CleanupUnified(parent, retained string) error {
	if retained != "" && !validUnifiedToken(retained) {
		return errInvalid
	}
	root, err := os.OpenRoot(parent)
	if err != nil {
		return err
	}
	defer root.Close()
	dir, err := root.Open(".")
	if err != nil {
		return err
	}
	defer dir.Close()
	expired := time.Now().Add(-24 * time.Hour)
	for {
		entries, err := dir.ReadDir(128)
		for _, item := range entries {
			if !item.IsDir() || item.Name() == retained || !validUnifiedToken(item.Name()) {
				continue
			}
			info, err := item.Info()
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return err
			}
			if info.ModTime().Before(expired) {
				if err = root.RemoveAll(item.Name()); err != nil {
					return err
				}
			}
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}
