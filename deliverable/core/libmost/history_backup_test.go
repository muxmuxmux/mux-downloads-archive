package main

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"

	"most/core/api"
	"most/core/portablebackup"
	"most/core/store"
)

func TestHistoryNativeArchiveRemainsSeparateFromLiveStore(t *testing.T) {
	parent := t.TempDir()
	live := filepath.Join(parent, "most")
	media := []byte("synthetic local attachment")
	sum := sha256.Sum256(media)
	hash := hex.EncodeToString(sum[:])
	blobDir := filepath.Join(live, "blobs", hash[:2])
	if err := os.MkdirAll(blobDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(blobDir, hash), media, 0o600); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite3", filepath.Join(live, "most.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := store.New(db).Upgrade(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`
		INSERT INTO most_conversation (id,account_id,native_id,title)
			VALUES (1,'fixture','fixture-room','Fictional thread');
		INSERT INTO most_item (id,account_id,conversation_id,kind,native_id,ts,summary,blob_ref)
			VALUES (1,'fixture',1,'message','fixture-1',100,'A synthetic summary',?);
	`, hash); err != nil {
		t.Fatal(err)
	}
	core, coreDataDir = &api.Core{}, live
	t.Cleanup(func() {
		_ = closeHistory()
		core, coreDataDir = nil, ""
	})
	code, err := portablebackup.GenerateRecoveryCode()
	if err != nil {
		t.Fatal(err)
	}
	document, err := os.Create(filepath.Join(t.TempDir(), "history.age"))
	if err != nil {
		t.Fatal(err)
	}
	cache := t.TempDir()
	abandoned := filepath.Join(cache, historyExportScratch, ".most-history-export-3456")
	if err := os.MkdirAll(abandoned, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(abandoned, "synthetic-plaintext"), []byte("synthetic"), 0o600); err != nil {
		t.Fatal(err)
	}
	entry := backupRequest{Method: "history.write", Parent: parent, Scratch: cache, Code: code, FD: int(document.Fd())}
	if _, err = runBackup(entry); err != nil {
		document.Close()
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(cache, historyExportScratch)); !os.IsNotExist(err) {
		t.Fatalf("export stage remained after success: %v", err)
	}
	name := document.Name()
	if err = document.Close(); err != nil {
		t.Fatal(err)
	}
	input, err := os.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	response, err := runBackup(backupRequest{Method: "history.open", Parent: parent, Code: code,
		FD: int(input.Fd()), Space: 128 << 20})
	if err != nil {
		t.Fatal(err)
	}
	opened := response.(historyOpened)
	if opened.Stats.Items != 1 || opened.Stats.Attachments != 1 || opened.Page.Total != 1 {
		t.Fatalf("incorrect offline preview: %+v", opened.Stats)
	}
	page, err := runBackup(backupRequest{Method: "history.page", Parent: parent, Token: opened.Token, Query: "SYNTHETIC"})
	if err != nil || page.(historyPage).Total != 1 {
		t.Fatalf("offline search failed: %v", err)
	}
	if _, err = runBackup(backupRequest{Method: "history.page", Parent: parent, Token: "wrong-session"}); err == nil {
		t.Fatal("archive operations accepted an unrelated session")
	}
	copy, err := os.Create(filepath.Join(t.TempDir(), "attachment.bin"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = runBackup(backupRequest{Method: "history.attachment", Parent: parent, Token: opened.Token,
		FD: int(copy.Fd()), Digest: hash}); err != nil {
		copy.Close()
		t.Fatal(err)
	}
	copy.Close()
	if data, err := os.ReadFile(copy.Name()); err != nil || !bytes.Equal(data, media) {
		t.Fatalf("attachment copy: %v", err)
	}
	if _, err = runBackup(backupRequest{Method: "history.close", Parent: parent, Token: opened.Token}); err != nil {
		t.Fatal(err)
	}
	var count int
	if err = db.QueryRow("SELECT count(*) FROM most_item").Scan(&count); err != nil || count != 1 {
		t.Fatalf("live store changed: %v", err)
	}
	if children, err := os.ReadDir(filepath.Join(parent, historyScratch)); err != nil || len(children) != 0 {
		t.Fatalf("offline scratch remained after closing: %v", err)
	}
}

func TestHistoryCleanupAfterInterruptionLeavesActiveViewerAlone(t *testing.T) {
	parent := t.TempDir()
	cache := t.TempDir()
	preview := filepath.Join(parent, historyScratch, "active")
	unrelated := filepath.Join(parent, historyExportScratch+"-unrelated")
	for _, dir := range []string{
		preview,
		unrelated,
		filepath.Join(cache, historyExportScratch, ".most-history-export-2345"),
		filepath.Join(parent, historyExportScratch+"-1234"),
	} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "synthetic-plaintext"), []byte("synthetic"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// Only the Go process state is lost after a crash. Simulate a different
	// currently open viewer while sweeping abandoned export staging.
	activeHistory = &historySession{parent: parent}
	t.Cleanup(func() { activeHistory = nil })
	if _, err := runBackup(backupRequest{Method: "history.cleanup", Parent: parent, Scratch: cache}); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{preview, unrelated} {
		if _, err := os.Stat(filepath.Join(dir, "synthetic-plaintext")); err != nil {
			t.Fatalf("cleanup changed an unrelated or active directory: %v", err)
		}
	}
	for _, dir := range []string{filepath.Join(cache, historyExportScratch), filepath.Join(parent, historyExportScratch+"-1234")} {
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatalf("abandoned export directory remains: %v", err)
		}
	}
}
