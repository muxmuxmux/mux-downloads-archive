package portablebackup

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"path/filepath"
	"testing"

	"most/core/people"
	"most/core/store"
)

func TestPortableManualContactMergeAndSplit(t *testing.T) {
	ctx := t.Context()
	source := t.TempDir()
	db, err := sql.Open("sqlite3", filepath.Join(source, "most.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	library := store.New(db)
	if err = library.Upgrade(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`
		INSERT INTO most_identity(id,network,native_id,display_name) VALUES
			(1,'telegram','first','Alice Example'),
			(2,'messenger','second','Alice Example'),
			(3,'signal','distinct','Alice Example');
	`); err != nil {
		t.Fatal(err)
	}
	engine := people.NewEngine(library)
	if _, err = engine.Recompute(ctx); err != nil {
		t.Fatal(err)
	}
	merged, _, err := engine.Merge(ctx, nil, []int64{1, 2})
	if err != nil {
		t.Fatal(err)
	}
	key, err := recoveryCode()
	if err != nil {
		t.Fatal(err)
	}
	_, signer, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	export := func(live string, origin ed25519.PrivateKey) []byte {
		t.Helper()
		var archive bytes.Buffer
		if err := WriteTransfer(ctx, &archive, live, t.TempDir(), key, origin); err != nil {
			t.Fatal(err)
		}
		return archive.Bytes()
	}
	beforeSplit := export(source, signer)
	if _, _, err = engine.Split(ctx, merged, []int64{2}); err != nil {
		t.Fatal(err)
	}
	afterSplit := export(source, signer)

	freshParent := t.TempDir()
	fresh, err := PrepareUnified(ctx, bytes.NewReader(afterSplit), freshParent, t.TempDir(), key,
		UnifiedSelection{Categories: []string{"contacts"}}, inputReceipt(afterSplit, true))
	if err != nil {
		t.Fatal(err)
	}
	freshDB, err := sql.Open("sqlite3", filepath.Join(freshParent, fresh.Token, "most.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer freshDB.Close()
	var freshOps int
	if err := freshDB.QueryRow("SELECT count(*) FROM most_merge_op WHERE kind IN ('merge','split')").Scan(&freshOps); err != nil || freshOps != 2 {
		t.Fatalf("fresh restore decision rows=%d: %v", freshOps, err)
	}

	targetRoot := t.TempDir()
	target, err := sql.Open("sqlite3", filepath.Join(targetRoot, "most.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()
	destination := store.New(target)
	if err := destination.Upgrade(ctx); err != nil {
		t.Fatal(err)
	}
	profile, err := destination.CreateProfile(ctx, "Work", "", "")
	if err != nil {
		t.Fatal(err)
	}
	wantConflicts := int64(0)
	apply := func(encoded []byte, wantContacts, wantDecisions, wantNew int64) {
		t.Helper()
		stage := t.TempDir()
		review, err := StageUnified(ctx, bytes.NewReader(encoded), stage, key, nil)
		if err != nil {
			t.Fatal(err)
		}
		err = WithTransferArchive(ctx, stage, review.StageToken, inputReceipt(encoded, true),
			UnifiedSelection{Categories: []string{"contacts"}}, func(preview CurrentArchivePreview, archive store.CurrentArchiveImport) error {
				if preview.Contacts != wantContacts || preview.ContactDecisions != wantDecisions {
					t.Fatalf("preview contacts=%d decisions=%d", preview.Contacts, preview.ContactDecisions)
				}
				conflicts, err := destination.ArchiveContactConflictCount(ctx, archive)
				if err != nil || conflicts != wantConflicts {
					t.Fatalf("preview conflicts=%d want %d: %v", conflicts, wantConflicts, err)
				}
				receipt, err := destination.ApplyCurrentArchive(ctx, profile.ID, archive)
				if err != nil {
					return err
				}
				if receipt.ContactDecisionConflicts != wantConflicts {
					t.Fatalf("apply conflicts=%d want %d", receipt.ContactDecisionConflicts, wantConflicts)
				}
				if receipt.ContactDecisionsAdded != wantNew {
					t.Fatalf("decision receipts added=%d want %d", receipt.ContactDecisionsAdded, wantNew)
				}
				return nil
			})
		if err != nil {
			t.Fatal(err)
		}
	}
	visible := func(want int) {
		t.Helper()
		var got int
		err := target.QueryRow(`SELECT count(*) FROM most_person p
			WHERE NOT (`+store.ArchivePersonSupersededSQL+`) AND EXISTS (
				SELECT 1 FROM most_archive_person a WHERE a.person_id=p.id AND a.profile_id=?)`, profile.ID).Scan(&got)
		if err != nil || got != want {
			t.Fatalf("visible archive contacts=%d want %d: %v", got, want, err)
		}
	}
	apply(beforeSplit, 2, 1, 1)
	visible(2)
	apply(afterSplit, 3, 2, 1)
	visible(3)
	apply(afterSplit, 3, 2, 0)
	visible(3)
	apply(beforeSplit, 2, 1, 0)
	visible(3)

	var localOps int
	if err := target.QueryRow("SELECT count(*) FROM most_merge_op").Scan(&localOps); err != nil || localOps != 0 {
		t.Fatalf("profile archive contaminated global grouping ops: %d %v", localOps, err)
	}
	_, secondSigner, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	relayed := export(targetRoot, secondSigner)
	third, err := store.SchemaTemplate(ctx, 60)
	if err != nil {
		t.Fatal(err)
	}
	defer third.Close()
	destination = store.New(third)
	for range 2 {
		if err := destination.Upgrade(ctx); err != nil {
			t.Fatal(err)
		}
	}
	var integrity string
	if err := third.QueryRow("PRAGMA integrity_check").Scan(&integrity); err != nil || integrity != "ok" {
		t.Fatalf("v60 upgrade integrity=%q: %v", integrity, err)
	}
	profile, err = destination.CreateProfile(ctx, "Third device", "", "")
	if err != nil {
		t.Fatal(err)
	}
	apply(relayed, 3, 3, 2)

	// A separate target already has two live contacts. Import retains the
	// source merge evidence but never reassigns either live identity.
	if _, err = third.Exec(`
		INSERT INTO most_person(id,display_name) VALUES (100,'Current first'),(101,'Current second');
		INSERT INTO most_identity(id,network,native_id,display_name) VALUES
			(100,'telegram','first','Current first'),(101,'messenger','second','Current second');
		INSERT INTO most_person_identity(person_id,identity_id,source) VALUES (100,100,'manual'),(101,101,'manual');
	`); err != nil {
		t.Fatal(err)
	}
	wantConflicts = 1
	apply(beforeSplit, 2, 1, 0)
	var untouched int
	err = third.QueryRow(`SELECT count(*) FROM most_person_identity WHERE person_id=identity_id AND person_id IN (100,101)`).Scan(&untouched)
	if err != nil || untouched != 2 {
		t.Fatalf("live identity links changed: %d %v", untouched, err)
	}
}
