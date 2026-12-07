package portablebackup

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"most/core/graph"
	"most/core/store"
)

func TestCurrentArchiveCountsLargeContactDirectory(t *testing.T) {
	path := filepath.Join(t.TempDir(), unifiedDB)
	db, err := openUnified(path, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := createUnified(t.Context(), db); err != nil {
		db.Close()
		t.Fatal(err)
	}
	_, err = db.ExecContext(t.Context(), `
		WITH RECURSIVE seq(n) AS (VALUES (1) UNION ALL SELECT n+1 FROM seq WHERE n<3750)
		INSERT INTO people SELECT 'local',n,'Person '||n,'',0,0,'' FROM seq;
		INSERT INTO identities
			SELECT 'signal',id,'fixture-'||id,name,'',NULL FROM people WHERE id<=3000;
		INSERT INTO identities VALUES
			('signal',3001,'standalone','Standalone Fixture','',NULL),
			('signal',3002,'','Missing Source Fixture','',NULL);
		INSERT INTO person_identities
			SELECT 'signal',CASE WHEN id=2 THEN 1 ELSE id END,id,'fixture',1 FROM identities WHERE id<=3000;
		INSERT INTO person_identities VALUES
			('signal',3749,1,'fixture',1),
			('signal',3001,3002,'fixture',1);
	`)
	closeErr := db.Close()
	if err != nil || closeErr != nil {
		t.Fatalf("could not seed archive directory: %v, %v", err, closeErr)
	}
	db, err = openUnified(path, true)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var count, unmatched int
	err = db.QueryRowContext(ctx, currentArchiveContactCounts).Scan(&count, &unmatched)
	if err != nil || count != 3000 || unmatched != 751 {
		t.Fatalf("contact projection = %d contacts, %d unseated people, %v", count, unmatched, err)
	}
	var applied int
	var merged, standalone bool
	for contact, err := range currentArchiveContacts(ctx, db, unifiedVersion) {
		if err != nil {
			t.Fatal(err)
		}
		applied++
		switch contact.SourceID {
		case 1:
			merged = len(contact.Identities) == 2 && contact.Identities[0].SourceID == 1 && contact.Identities[1].SourceID == 2
		case -3001:
			standalone = len(contact.Identities) == 1 && contact.Identities[0].SourceID == 3001
		}
	}
	if applied != count || !merged || !standalone {
		t.Fatalf("projected %d contacts, merged=%v, standalone=%v", applied, merged, standalone)
	}
}

func TestVerifiedArchiveProjectsPortableGraphWithoutConnectorData(t *testing.T) {
	ctx := t.Context()
	live, scratch, reviewDir := t.TempDir(), t.TempDir(), t.TempDir()
	main, err := sql.Open("sqlite3", filepath.Join(live, "most.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer main.Close()
	if err = store.New(main).Upgrade(ctx); err != nil {
		t.Fatal(err)
	}
	g, err := graph.New(live, main)
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	graphDB, err := sql.Open("sqlite3", filepath.Join(live, "graph.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer graphDB.Close()
	if _, err = graphDB.ExecContext(ctx, `
		INSERT INTO g_entity(id,type,key,label) VALUES
		  (1,'identity','signal/example-first','Alice'),(2,'identity','linkedin/example-second','Bob');
		INSERT INTO g_observation(id,source,source_ref,pointer_url,observed_ts,extractor,extractor_version,raw,raw_hash)
		  VALUES(1,'synthetic','source-ref','https://example.com/private',1,'fixture',1,'{"discard":"secret-fixture"}','hash');
		INSERT INTO g_claim(id,subject,predicate,object,method,created_ts) VALUES
		  (1,1,'knows',2,'user',1),(2,2,'knows',1,'user',2);
		INSERT INTO g_claim_evidence(claim_id,observation_id) VALUES(1,1);
		INSERT INTO g_claim_link(from_claim,to_claim,kind) VALUES(1,2,'supports');
		INSERT INTO g_user_op(op_id,ts,kind,args) VALUES(1,1,'synthetic','{}');
	`); err != nil {
		t.Fatal(err)
	}
	var exported bytes.Buffer
	_, code, err := WriteUnified(ctx, &exported, live, scratch, true, "")
	if err != nil {
		t.Fatal(err)
	}
	review, err := StageUnified(ctx, &exported, reviewDir, code, nil)
	if err != nil {
		t.Fatal(err)
	}
	receipt := UnifiedInputReceipt{Digest: review.Digest, Bytes: review.Bytes, Encrypted: true}
	desktop, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "desktop.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer desktop.Close()
	library := store.New(desktop)
	if err = library.Upgrade(ctx); err != nil {
		t.Fatal(err)
	}
	err = WithCurrentArchive(ctx, reviewDir, review.StageToken, receipt, UnifiedSelection{Categories: []string{"graph"}},
		func(preview CurrentArchivePreview, archive store.CurrentArchiveImport) error {
			counts := map[string]int{}
			for record, err := range archive.Graph {
				if err != nil {
					return err
				}
				counts[record.Table]++
				if record.Origin != "" || !json.Valid([]byte(record.Key)) || !json.Valid([]byte(record.Data)) ||
					strings.Contains(record.Data, "secret-fixture") || strings.Contains(record.Data, "example.com/private") {
					t.Fatal("Graph projection crossed the portable boundary")
				}
			}
			if preview.GraphRows != 8 || len(counts) != 6 || counts["graph_entities"] != 2 || counts["graph_claims"] != 2 {
				t.Fatalf("coverage = %d, types = %v, want all 8 Graph rows", preview.GraphRows, counts)
			}
			if archive.Contacts != nil || archive.Items != nil || archive.Conversations != nil {
				t.Fatal("Graph selection exposed unselected categories")
			}
			for _, wanted := range []int64{8, 0} {
				applied, err := library.ApplyCurrentArchive(ctx, store.GlobalProfile, archive)
				if err != nil || applied.GraphRowsAdded != wanted {
					t.Fatalf("archive applied = %+v, %v; want %d Graph rows", applied, err, wanted)
				}
			}
			return nil
		})
	if err != nil {
		t.Fatal(err)
	}
	entities, err := library.CurrentArchiveGraph(ctx, store.GlobalProfile, 0, 1, "")
	if err != nil || len(entities.Rows) != 1 || entities.Rows[0].Name != "Alice" || entities.Next == 0 {
		t.Fatalf("offline node page = %+v, %v", entities, err)
	}
	facts, err := library.CurrentArchiveGraphFacts(ctx, store.GlobalProfile, entities.Rows[0].ID, 0, 1)
	if err != nil || len(facts.Rows) != 1 || facts.Rows[0].Related != "Bob" || facts.Rows[0].Predicate != "knows" {
		t.Fatalf("offline graph connection = %+v, %v", facts, err)
	}
	hidden, err := library.CurrentArchiveGraphFacts(ctx, "other-profile", entities.Rows[0].ID, 0, 1)
	if err != nil || len(hidden.Rows) != 0 {
		t.Fatalf("other profile graph leaked = %+v, %v", hidden, err)
	}
	var accounts int
	if err = desktop.QueryRowContext(ctx, "SELECT count(*) FROM most_account").Scan(&accounts); err != nil || accounts != 0 {
		t.Fatalf("archive wrote a live account: %d, %v", accounts, err)
	}
}

func TestUnifiedArchiveHeaderDiagnostics(t *testing.T) {
	for _, fixture := range []struct {
		name  string
		input string
		want  error
	}{
		{"empty file", "", ErrUnifiedEmpty},
		{"truncated encrypted header", "age-encryption.org/v1", ErrUnifiedIncomplete},
		{"header without archive body", unifiedPlainMagic, ErrUnifiedIncomplete},
		{"unsupported file", "PK\x03\x04", ErrUnifiedUnsupported},
		{"encrypted file", "age-encryption.org/v1\n->", ErrUnifiedCodeRequired},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			_, err := VerifyUnified(t.Context(), strings.NewReader(fixture.input), t.TempDir(), "")
			if !errors.Is(err, fixture.want) {
				t.Fatalf("verify error = %v, want %v", err, fixture.want)
			}
		})
	}
}

func TestUnifiedRoundTripAndFreshActivation(t *testing.T) {
	ctx := t.Context()
	live := t.TempDir()
	scratch := t.TempDir()
	main, err := sql.Open("sqlite3", sqliteURI(filepath.Join(live, "most.db"), url.Values{"_journal_mode": {"wal"}}))
	if err != nil {
		t.Fatal(err)
	}
	defer main.Close()
	if err = store.New(main).Upgrade(ctx); err != nil {
		t.Fatal(err)
	}
	crop := []byte("synthetic face crop")
	sum := sha256.Sum256(crop)
	hash := hex.EncodeToString(sum[:])
	bucket := filepath.Join(live, "blobs", hash[:2])
	if err = os.MkdirAll(bucket, 0o700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(bucket, hash), crop, 0o600); err != nil {
		t.Fatal(err)
	}
	attachment := []byte("synthetic message attachment")
	attachmentDigest := sha256.Sum256(attachment)
	attachmentHash := hex.EncodeToString(attachmentDigest[:])
	attachmentBucket := filepath.Join(live, "blobs", attachmentHash[:2])
	if err = os.MkdirAll(attachmentBucket, 0o700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(attachmentBucket, attachmentHash), attachment, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = main.ExecContext(ctx, `
  INSERT INTO most_account(id,kind,network,login_id,created_ts,updated_ts) VALUES
    ('a','chat','messenger','provider-user',1,1),('b','chat','signal','second-user',1,1);
  INSERT INTO most_identity(id,network,native_id,display_name,avatar) VALUES
    (2,'messenger','friend','Alice',?), (3,'signal','separate-peer','Bob','');
  INSERT INTO most_person(id,display_name) VALUES(4,'Alice');
  INSERT INTO most_person_identity(person_id,identity_id,source) VALUES(4,2,'user');
  INSERT INTO most_identity_source(identity_id,account_id,origin,relation,first_seen,last_seen,sync_gen)
    VALUES(2,'a','directory','friend',1,2,7);
  INSERT INTO most_conversation(id,account_id,native_id,title) VALUES(5,'a','sample-room','Sample Room');
  INSERT INTO most_conversation_identity(conversation_id,identity_id) VALUES(5,3);
  INSERT INTO most_item(id,account_id,conversation_id,kind,native_id,ts,summary,payload,send_status,blob_ref,sender_identity_id)
    VALUES(6,'a',5,'message','settled-message',10,'Hello','{"private":"synthetic-secret"}','sent',?,2),
          (7,'a',5,'message','queued-message',11,'Never export this','{}','queued','',NULL);
  INSERT INTO most_item_identity(item_id,identity_id,role) VALUES(6,2,'from');
  INSERT INTO most_gphotos_photo(id,photo_key,title,taken_ts,local_uri,updated_ts)
    VALUES(8,'photo-key','Example',10,'content://private-device/grant',10);
  INSERT INTO most_blast_group(id,name,created_ts) VALUES(9,'Book Club',10);
  INSERT INTO most_blast_member(group_id,position,thread_key,conversation_key)
    VALUES(9,0,'person:messenger/friend','conv:sample-room');
  INSERT INTO most_pref(scope,key,value,updated_ts) VALUES('person:messenger/friend','default_channel','{"address":"alice@example.com","account":"a"}',10);
  INSERT INTO most_pref(scope,key,value,updated_ts) VALUES('person:messenger/friend','photo','{"conversation":"sample-room","members":true,"logo":"initials"}',10);
  INSERT INTO most_pref(scope,key,value,updated_ts)
    VALUES('person:messenger/friend','contact_detail:synthetic','{"kind":"website","value":"https://example.com"}',10);
  CREATE TABLE connector_session(secret TEXT);
  INSERT INTO connector_session VALUES('synthetic-secret');
 `, localBlobPrefix+hash, localBlobPrefix+attachmentHash)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(live, "settings.json"), []byte(`{"incognito":true,"device_name":"synthetic-secret"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	g, err := graph.New(live, main)
	if err != nil {
		t.Fatal(err)
	}
	if err = g.HidePerson(ctx, 4); err != nil {
		t.Fatal(err)
	}
	graphSource, err := sql.Open("sqlite3", filepath.Join(live, "graph.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = graphSource.ExecContext(ctx, `INSERT INTO g_observation(id,source,account_id,source_ref,observed_ts,extractor,extractor_version,raw_hash)
  VALUES(1,'synthetic','a','message:sample-ref',10,'synthetic',1,'observation-hash')`); err != nil {
		t.Fatal(err)
	}
	if err = graphSource.Close(); err != nil {
		t.Fatal(err)
	}

	defer g.Close()

	plaintext := new(bytes.Buffer)
	summary, code, err := WriteUnified(ctx, plaintext, live, scratch, false, "")
	if err != nil || code != "" || !bytes.HasPrefix(plaintext.Bytes(), []byte(unifiedPlainMagic)) {
		t.Fatalf("write plaintext: %v", err)
	}
	for _, secret := range []string{"synthetic-secret", "private-device", "Never export this"} {
		if bytes.Contains(plaintext.Bytes(), []byte(secret)) {
			t.Fatalf("archive contains excluded field %q", secret)
		}
	}
	verified, err := VerifyUnified(ctx, bytes.NewReader(plaintext.Bytes()), scratch, "")
	if err != nil || !reflect.DeepEqual(summary, verified) {
		t.Fatalf("verify plaintext: %v", err)
	}
	if _, err = VerifyUnified(ctx, bytes.NewReader(append(bytes.Clone(plaintext.Bytes()), 1)), scratch, ""); err == nil {
		t.Fatal("accepted extra bytes")
	}
	for _, suffix := range []string{".most", ".mux"} {
		t.Run("restore plaintext "+suffix, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "backup"+suffix)
			if err := os.WriteFile(path, plaintext.Bytes(), 0o600); err != nil {
				t.Fatal(err)
			}
			source, err := os.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer source.Close()
			parent := t.TempDir()
			prepared, err := PrepareUnified(t.Context(), source, parent, scratch, "",
				UnifiedSelection{Categories: []string{"contacts"}, Networks: []string{"messenger"}},
				inputReceipt(plaintext.Bytes(), false))
			if err != nil || prepared.MaterializedRows == 0 {
				t.Fatalf("prepare plaintext: materialized=%d, err=%v", prepared.MaterializedRows, err)
			}
			if err := ActivateUnified(parent, prepared.Token); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(parent, liveName, "most.db")); err != nil {
				t.Fatal(err)
			}
		})
	}
	t.Run("provisional counts and private staged receipt", func(t *testing.T) {
		reviewParent := t.TempDir()
		reader := bytes.NewReader(plaintext.Bytes())
		reported := 0
		review, err := StageUnified(ctx, reader, reviewParent, "", func(provisional UnifiedManifest) error {
			reported++
			if reader.Len() == 0 || !reflect.DeepEqual(provisional, summary) {
				t.Fatal("manifest was not reported early with the validated coverage")
			}
			return nil
		})
		if err != nil || reported != 1 || reader.Len() != 0 {
			t.Fatalf("stage = %v, count events = %d", err, reported)
		}
		expect := UnifiedInputReceipt{Digest: review.Digest, Bytes: review.Bytes, Encrypted: review.Manifest.Encrypted}
		err = WithCurrentArchive(ctx, reviewParent, review.StageToken, expect,
			UnifiedSelection{Categories: []string{"contacts", "history", "graph"}}, func(preview CurrentArchivePreview, archive store.CurrentArchiveImport) error {
				want := map[string]int64{"account_records": 2, "directory_links": 1,
					"photos": 2, "preferences": 2, "blasts": 2}
				if !reflect.DeepEqual(preview.Unsupported, want) {
					t.Fatalf("archive-only coverage = %v, want %v", preview.Unsupported, want)
				}
				if preview.Contacts != 2 || preview.Conversations != 1 || preview.Items != 1 || preview.Attachments != 1 ||
					preview.Members != 1 || preview.Participants != 1 {
					t.Fatalf("importable coverage = %+v", preview)
				}
				return nil
			})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := PrepareUnifiedStaged(ctx, t.TempDir(), review.StageToken, UnifiedSelection{}, expect); err == nil {
			t.Fatal("stage token crossed its private session")
		}
		db := filepath.Join(reviewParent, unifiedReviewDir, review.StageToken, unifiedDB)
		contents, err := os.ReadFile(db)
		if err != nil {
			t.Fatal(err)
		}
		contents[len(contents)-1] ^= 1
		if err = os.WriteFile(db, contents, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := PrepareUnifiedStaged(ctx, reviewParent, review.StageToken, UnifiedSelection{}, expect); err == nil {
			t.Fatal("used changed private data")
		}
		reported = 0
		truncated := bytes.NewReader(plaintext.Bytes()[:plaintext.Len()/2])
		if _, err = StageUnified(ctx, truncated, reviewParent, "", func(UnifiedManifest) error { reported++; return nil }); err == nil || reported != 1 {
			t.Fatalf("truncated input verification = %v, count events = %d", err, reported)
		}
		if _, err = os.Stat(filepath.Join(reviewParent, unifiedReviewDir)); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("left a usable or partial review after a failed verification")
		}
	})
	encrypted := new(bytes.Buffer)
	_, code, err = WriteUnified(ctx, encrypted, live, scratch, true, "")
	if err != nil || code == "" {
		t.Fatalf("write encrypted: %v", err)
	}
	if _, err = VerifyUnified(ctx, bytes.NewReader(encrypted.Bytes()), scratch, ""); !errors.Is(err, ErrUnifiedCodeRequired) {
		t.Fatalf("missing code: %v", err)
	}
	wrong, err := GenerateRecoveryCode()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = VerifyUnified(ctx, bytes.NewReader(encrypted.Bytes()), scratch, wrong); err == nil {
		t.Fatal("accepted wrong recovery code")
	}
	if _, reused, err := WriteUnified(ctx, new(bytes.Buffer), live, scratch, true, code); err != nil || reused != code {
		t.Fatalf("reuse generated code: %v", err)
	}
	target := t.TempDir()
	selection := UnifiedSelection{Categories: []string{"contacts", "history", "graph", "photos", "preferences", "blasts"}, Networks: []string{"messenger"}}
	// A different valid document with identical coverage and encoded size
	// cannot substitute for the verified input used in the preview.
	if _, err = main.ExecContext(ctx, "UPDATE most_item SET summary='Howdy' WHERE id=6"); err != nil {
		t.Fatal(err)
	}
	substituted := new(bytes.Buffer)
	substitutedManifest, _, err := WriteUnified(ctx, substituted, live, scratch, true, code)
	if err != nil {
		t.Fatal(err)
	}
	originalManifest, err := VerifyUnified(ctx, bytes.NewReader(encrypted.Bytes()), scratch, code)
	if err != nil || !reflect.DeepEqual(originalManifest.Coverage, substitutedManifest.Coverage) || substituted.Len() != encrypted.Len() {
		t.Fatalf("substitute does not match the preview coverage and size: %v", err)
	}
	if _, err = PrepareUnified(ctx, bytes.NewReader(substituted.Bytes()), target, scratch, code, selection, inputReceipt(encrypted.Bytes(), true)); err == nil {
		t.Fatal("prepared a substituted valid document")
	}
	if _, err = PrepareUnified(ctx, bytes.NewReader(encrypted.Bytes()), target, scratch, code, selection, inputReceipt(encrypted.Bytes(), false)); err == nil {
		t.Fatal("prepared a document with the wrong verified encryption mode")
	}
	prepared, err := PrepareUnified(ctx, bytes.NewReader(encrypted.Bytes()), target, scratch, code, selection, inputReceipt(encrypted.Bytes(), true))
	if err != nil {
		t.Fatal(err)
	}
	if prepared.MaterializedRows == 0 || prepared.RecoveryOnlyRows == 0 {
		t.Fatalf("invalid activation counts: %+v", prepared)
	}
	for _, row := range prepared.Manifest.Coverage {
		if row.Network != "local" && row.Network != "messenger" {
			t.Fatalf("unexpected coverage: %+v", row)
		}
	}
	destination := filepath.Join(target, liveName)
	if err = os.Mkdir(destination, 0o700); err != nil {
		t.Fatal(err)
	}
	if err = ActivateUnified(target, prepared.Token); err == nil {
		t.Fatal("overwrote an existing store")
	}
	if err = os.Remove(destination); err != nil {
		t.Fatal(err)
	}
	if err = ActivateUnified(target, prepared.Token); err != nil {
		t.Fatal(err)
	}
	if err = ActivateUnified(target, prepared.Token); err != nil {
		t.Fatal("activation retry:", err)
	}
	assertCount := func(db *sql.DB, query string, want int) {
		t.Helper()
		var n int
		if err := db.QueryRowContext(ctx, query).Scan(&n); err != nil || n != want {
			t.Fatalf("%s = %d, want %d: %v", query, n, want, err)
		}
	}
	restored, err := sql.Open("sqlite3", sqliteURI(filepath.Join(destination, "most.db"), url.Values{"mode": {"ro"}}))
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	assertCount(restored, "SELECT count(*) FROM most_identity WHERE native_id='friend'", 1)
	assertCount(restored, "SELECT count(*) FROM most_identity WHERE native_id='separate-peer'", 0)
	assertCount(restored, "SELECT count(*) FROM most_pref WHERE key='contact_detail:synthetic' AND json_extract(value,'$.value')='https://example.com'", 1)
	assertCount(restored, "SELECT count(*) FROM most_account", 0)
	assertCount(restored, "SELECT count(*) FROM most_item", 0)
	assertCount(restored, "SELECT count(*) FROM most_gphotos_photo", 0)
	archive, err := openUnified(filepath.Join(destination, unifiedRecoveryDir, unifiedDB), true)
	if err != nil {
		t.Fatal(err)
	}
	defer archive.Close()
	assertCount(archive, "SELECT count(*) FROM carried_messages WHERE native_id='settled-message'", 1)
	assertCount(archive, "SELECT count(*) FROM carried_messages WHERE native_id='queued-message'", 0)
	assertCount(archive, "SELECT count(*) FROM carried_directory_links WHERE relation='friend'", 1)
	assertCount(archive, "SELECT count(*) FROM carried_default_channels WHERE account_id='a'", 1)
	graphDB, err := sql.Open("sqlite3", sqliteURI(filepath.Join(destination, "graph.db"), url.Values{"mode": {"ro"}}))
	if err != nil {
		t.Fatal(err)
	}
	defer graphDB.Close()
	assertCount(graphDB, "SELECT count(*) FROM g_user_op WHERE kind='hide_person'", 1)
	assertCount(archive, "SELECT count(*) FROM carried_identities", 0)
	assertCount(archive, "SELECT count(*) FROM carried_identity_refs WHERE network='messenger' AND native_id='friend'", 1)
	assertCount(archive, "SELECT count(*) FROM carried_identity_refs WHERE network='signal'", 0)
	assertCount(archive, "SELECT count(*) FROM carried_graph_observations WHERE account_id='a' AND source_ref='message:sample-ref'", 1)
	assertCount(archive, "SELECT count(*) FROM carried_photo_choices WHERE conversation='sample-room' AND members=1", 1)
	assertCount(restored, `SELECT count(*) FROM most_pref WHERE key='photo' AND json_extract(value,'$.logo')='initials' AND json_extract(value,'$.conversation') IS NULL`, 1)
	assertCount(graphDB, "SELECT count(*) FROM g_observation WHERE id=1 AND source_ref='portable:1' AND account_id=''", 1)
	if err = os.Remove(filepath.Join(destination, "blobs", attachmentHash[:2], attachmentHash)); err != nil {
		t.Fatal(err)
	}
	next := new(bytes.Buffer)
	nextManifest, _, err := WriteUnified(ctx, next, destination, scratch, true, code)
	if err != nil {
		t.Fatal(err)
	}
	var carried int64
	for _, row := range nextManifest.Coverage {
		carried += row.CarriedRows
	}
	if carried != prepared.RecoveryOnlyRows {
		t.Fatalf("re-export carried %d rows, want %d", carried, prepared.RecoveryOnlyRows)
	}
	nextStage, nextIndex, err := verifyUnified(ctx, bytes.NewReader(next.Bytes()), scratch, code)
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(nextStage)
	nextDB, err := openUnified(filepath.Join(nextStage, unifiedDB), true)
	if err != nil {
		t.Fatal(err)
	}
	defer nextDB.Close()
	assertCount(nextDB, "SELECT count(*) FROM identities WHERE native_id='friend'", 1)
	assertCount(nextDB, "SELECT count(*) FROM carried_identities", 0)
	assertCount(nextDB, "SELECT count(*) FROM carried_messages WHERE native_id='settled-message' AND summary='Hello'", 1)
	var namespaces int
	if err = nextDB.QueryRowContext(ctx, "SELECT count(*) FROM carried_messages m JOIN carried_conversations c ON m.archive_id=c.archive_id AND m.conversation_id=c.id").Scan(&namespaces); err != nil || namespaces != 1 {
		t.Fatalf("lost carried reference: %d, %v", namespaces, err)
	}
	reviewDir := t.TempDir()
	review, err := StageUnified(ctx, bytes.NewReader(next.Bytes()), reviewDir, code, nil)
	if err != nil {
		t.Fatal(err)
	}
	err = WithCurrentArchive(ctx, reviewDir, review.StageToken, inputReceipt(next.Bytes(), true),
		UnifiedSelection{Categories: []string{"contacts", "history", "graph"}}, func(preview CurrentArchivePreview, archive store.CurrentArchiveImport) error {
			if preview.Unsupported["carried_contacts"] != 2 || preview.Unsupported["carried_history"] != 4 || preview.Items != 0 {
				t.Fatalf("prior restore coverage was mislabeled: %+v", preview)
			}
			if preview.GraphRows == 0 {
				t.Fatalf("recorded Graph from prior restore disappeared: %+v", preview)
			}
			return nil
		})
	if err != nil {
		t.Fatal(err)
	}
	if bytes, err := os.ReadFile(filepath.Join(nextStage, "blobs", attachmentHash[:2], attachmentHash)); err != nil || string(bytes) != string(attachment) {
		t.Fatalf("lost recovery-only attachment: %v", err)
	}
	filtered := filepath.Join(t.TempDir(), "selection")
	if err = os.Mkdir(filtered, 0o700); err != nil {
		t.Fatal(err)
	}
	selection = UnifiedSelection{Categories: []string{"history"}, Networks: []string{}}
	selected, err := selectUnified(ctx, nextStage, filtered, selection, nextIndex)
	if err != nil {
		t.Fatal(err)
	}
	if len(selected.Unified.Coverage) != 0 {
		t.Fatalf("excluded carried network survived: %+v", selected.Unified.Coverage)
	}

	secondTarget := t.TempDir()
	selectedAgain, err := PrepareUnified(ctx, bytes.NewReader(next.Bytes()), secondTarget, scratch, code,
		UnifiedSelection{Categories: []string{"history"}, Networks: []string{"messenger"}}, inputReceipt(next.Bytes(), true))
	if err != nil {
		t.Fatal(err)
	}
	if selectedAgain.MaterializedRows != 0 || selectedAgain.RecoveryOnlyRows != 4 {
		t.Fatalf("carried-only history activated live rows: %+v", selectedAgain)
	}
	if err = ActivateUnified(secondTarget, selectedAgain.Token); err != nil {
		t.Fatal(err)
	}
	again := new(bytes.Buffer)
	againManifest, _, err := WriteUnified(ctx, again, filepath.Join(secondTarget, liveName), scratch, false, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(againManifest.Coverage) != 1 || againManifest.Coverage[0].CarriedRows != selectedAgain.RecoveryOnlyRows {
		t.Fatalf("second re-export lost carried rows: %+v", againManifest.Coverage)
	}

	secondArchive, err := openUnified(filepath.Join(secondTarget, liveName, unifiedRecoveryDir, unifiedDB), true)
	if err != nil {
		t.Fatal(err)
	}
	defer secondArchive.Close()
	assertCount(secondArchive, "SELECT count(*) FROM carried_identity_refs", 0)

	fullTarget := t.TempDir()
	full, err := PrepareUnified(ctx, bytes.NewReader(next.Bytes()), fullTarget, scratch, code,
		UnifiedSelection{Categories: []string{"contacts", "history", "graph", "photos"}, Networks: []string{"messenger"}}, inputReceipt(next.Bytes(), true))
	if err != nil {
		t.Fatal(err)
	}
	if err = ActivateUnified(fullTarget, full.Token); err != nil {
		t.Fatal(err)
	}
	fullExport := new(bytes.Buffer)
	if _, _, err = WriteUnified(ctx, fullExport, filepath.Join(fullTarget, liveName), scratch, false, ""); err != nil {
		t.Fatal(err)
	}
	fullStage, _, err := verifyUnified(ctx, bytes.NewReader(fullExport.Bytes()), scratch, "")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(fullStage)
	fullArchive, err := openUnified(filepath.Join(fullStage, unifiedDB), true)
	if err != nil {
		t.Fatal(err)
	}
	defer fullArchive.Close()
	assertCount(fullArchive, "SELECT count(*) FROM carried_photo_choices WHERE conversation='sample-room' AND members=1", 1)
	assertCount(fullArchive, "SELECT count(*) FROM carried_photo_choices", 1)
	assertCount(fullArchive, "SELECT count(*) FROM carried_graph_observations WHERE account_id='a' AND source_ref='message:sample-ref'", 1)
	assertCount(fullArchive, "SELECT count(*) FROM carried_graph_observations", 1)
	assertCount(fullArchive, "SELECT count(*) FROM carried_identity_refs", 1)
	assertCount(fullArchive, "SELECT count(*) FROM carried_messages m JOIN carried_identity_refs r ON r.archive_id=m.archive_id AND r.identity_id=m.sender_id AND r.native_id='friend'", 1)

}

func inputReceipt(data []byte, encrypted bool) UnifiedInputReceipt {
	digest := sha256.Sum256(data)
	return UnifiedInputReceipt{Digest: hex.EncodeToString(digest[:]), Bytes: int64(len(data)), Encrypted: encrypted}
}
