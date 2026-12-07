package main

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"most/core/api"
	"most/core/portablebackup"
	"most/core/store"
)

func TestBackupFDWriteVerifyAndFreshRestore(t *testing.T) {
	source := t.TempDir()
	live := filepath.Join(source, "most")
	if err := os.Mkdir(live, 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite3", filepath.Join(live, "most.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err = store.New(db).Upgrade(t.Context()); err != nil {
		db.Close()
		t.Fatal(err)
	}
	db.Close()
	code, err := portablebackup.GenerateRecoveryCode()
	if err != nil {
		t.Fatal(err)
	}
	docName := filepath.Join(t.TempDir(), "synthetic.age")
	doc, err := os.Create(docName)
	if err != nil {
		t.Fatal(err)
	}
	core, coreDataDir = &api.Core{}, live
	t.Cleanup(func() { core, coreDataDir = nil, "" })
	written, err := runBackup(backupRequest{Method: "write", Parent: source, FD: int(doc.Fd()), Code: code})
	if closeErr := doc.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		t.Fatal(err)
	}
	receipt := written.(backupResult)
	verify := func(digest string) error {
		input, err := os.Open(docName)
		if err != nil {
			return err
		}
		defer input.Close()
		_, err = runBackup(backupRequest{Method: "verify", Parent: source, FD: int(input.Fd()),
			Digest: digest, Bytes: receipt.Bytes})
		return err
	}
	if err = verify(receipt.Digest); err != nil {
		t.Fatal(err)
	}
	if err = verify("tampered receipt"); err == nil {
		t.Fatal("verification accepted the wrong digest")
	}

	target := t.TempDir()
	input, err := os.Open(docName)
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	stage := backupRequest{Method: "stage", Parent: target, FD: int(input.Fd()), Code: code, Space: 128 << 20}
	if _, err = runBackup(stage); err == nil {
		t.Fatal("restore accepted a running core")
	}
	core, coreDataDir = nil, ""
	offline, err := os.Create(filepath.Join(t.TempDir(), "offline.age"))
	if err != nil {
		t.Fatal(err)
	}
	_, offlineErr := runBackup(backupRequest{Method: "write", Parent: source, FD: int(offline.Fd()), Code: code})
	offline.Close()
	if offlineErr != nil || core != nil {
		t.Fatalf("offline backup failed or started Core: %v", offlineErr)
	}
	out, err := runBackup(stage)
	if err != nil {
		t.Fatal(err)
	}
	prepared := out.(backupResult)
	if _, err := os.Stat(filepath.Join(target, "most")); !os.IsNotExist(err) {
		t.Fatal("staging opened the store")
	}
	if _, err = runBackup(backupRequest{Method: "activate", Parent: target, Token: prepared.Token}); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(filepath.Join(target, "most", "most.db")); err != nil {
		t.Fatal(err)
	}
}
