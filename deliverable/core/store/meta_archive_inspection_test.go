package store

import (
	"fmt"
	"reflect"
	"testing"
)

func archiveTestKey(n int) string { return fmt.Sprintf("%064x", n) }

func TestMetaCollectionReadOnlyPreviewNeverRecordsAnAttempt(t *testing.T) {
	ctx := t.Context()
	s := openTest(t)
	owner := "instagram:readonly-fixture"
	if err := s.UpsertAccount(ctx, &Account{ID: owner, Network: "instagram", Kind: "chat"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ConnectFileExport(ctx, owner); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetFileExportProgress(ctx, owner, FileExportReauthRequired, archiveTestKey(900), ""); err != nil {
		t.Fatal(err)
	}
	before, err := s.FileImportStatus(ctx, FileImportAccountID(owner))
	if err != nil {
		t.Fatal(err)
	}
	var beforeRows int
	if err = s.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM most_source_state WHERE account_id=?", FileImportAccountID(owner)).Scan(&beforeRows); err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{1, 1, 2, 3} {
		row, err := s.InspectMetaArchiveCollection(ctx, owner, archiveTestKey(n), archiveTestKey(100), 1)
		if err != nil || row.State != "ready" || row.PartCount != 1 || row.CompletedParts != 0 || row.ImportedAt != 0 || len(row.Parts) != 1 || row.Parts[0].State != "pending" {
			t.Fatalf("readonly descriptor: %+v %v", row, err)
		}
	}
	after, err := s.FileImportStatus(ctx, FileImportAccountID(owner))
	if err != nil || after != before {
		t.Fatalf("inspection changed existing status: before=%+v after=%+v %v", before, after, err)
	}
	var afterRows int
	if err = s.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM most_source_state WHERE account_id=?", FileImportAccountID(owner)).Scan(&afterRows); err != nil || afterRows != beforeRows {
		t.Fatalf("inspection created rows: %d -> %d, %v", beforeRows, afterRows, err)
	}
	if history, err := s.FileArchiveHistory(ctx, owner); err != nil || len(history) != 0 {
		t.Fatalf("inspection became history: %+v %v", history, err)
	}
	// A real verified file handoff can still initialize the same one-file descriptor.
	key, manifest := archiveTestKey(1), archiveTestKey(100)
	if _, err = s.MetaArchiveCollection(ctx, owner, key, manifest, 1); err != nil {
		t.Fatal(err)
	}
	receipt := MetaArchiveReceipt{CollectionKey: key, ManifestDigest: manifest, PartIndex: 1, PartCount: 1, ContentDigest: archiveTestKey(200)}
	if _, _, err = s.ApplyReadyMetaArchive(ctx, owner, []DirectoryEntry{}, receipt, true); err != nil {
		t.Fatal(err)
	}
	row, err := s.InspectMetaArchiveCollection(ctx, owner, key, manifest, 1)
	if err != nil || row.State != "complete" || row.CompletedParts != 1 || row.ImportedAt == 0 || row.Parts[0].State != "checked" {
		t.Fatalf("successful empty one-file receipt lost: %+v %v", row, err)
	}
	if _, err = s.InspectMetaArchiveCollection(ctx, owner, key, archiveTestKey(101), 1); err != ErrMetaArchiveCollection {
		t.Fatalf("readonly accepted a changed manifest: %v", err)
	}
}

func TestArchiveHistoryExcludesPendingGhostsBeforeLimitAndKeepsRealEvidence(t *testing.T) {
	ctx := t.Context()
	s := openTest(t)
	owner := "messenger:history-fixture"
	if err := s.UpsertAccount(ctx, &Account{ID: owner, Network: "messenger", Kind: "chat"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ConnectFileExport(ctx, owner); err != nil {
		t.Fatal(err)
	}
	manifest := archiveTestKey(1000)
	// These legacy placeholders sort ahead of real rows and exceed the public history limit.
	for n := 1; n <= 125; n++ {
		if _, err := s.MetaArchiveCollection(ctx, owner, archiveTestKey(n), manifest, 1); err != nil {
			t.Fatal(err)
		}
	}
	ready, partial, empty, failed, legacy := archiveTestKey(2000), archiveTestKey(2001), archiveTestKey(2002), archiveTestKey(2003), archiveTestKey(2004)
	if err := s.ObserveFileArchive(ctx, owner, FileArchiveHistory{Key: ready, State: "ready", Requested: "2026-01-01"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.MetaArchiveCollection(ctx, owner, partial, manifest, 2); err != nil {
		t.Fatal(err)
	}
	receipt := MetaArchiveReceipt{CollectionKey: partial, ManifestDigest: manifest, PartIndex: 1, PartCount: 2, ContentDigest: archiveTestKey(3000)}
	if _, _, err := s.ApplyReadyMetaArchive(ctx, owner, []DirectoryEntry{}, receipt, true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.MetaArchiveCollection(ctx, owner, empty, manifest, 1); err != nil {
		t.Fatal(err)
	}
	receipt.CollectionKey, receipt.PartCount, receipt.ContentDigest = empty, 1, archiveTestKey(3001)
	if _, _, err := s.ApplyReadyMetaArchive(ctx, owner, []DirectoryEntry{}, receipt, true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.MetaArchiveCollection(ctx, owner, failed, manifest, 1); err != nil {
		t.Fatal(err)
	}
	if err := s.SetMetaArchivePartIssue(ctx, owner, failed, manifest, 1, 1, "link_origin"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetMetaArchivePartIssue(ctx, owner, empty, manifest, 1, 1, "link_origin"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.ApplyReadyMetaArchive(ctx, owner, []DirectoryEntry{}, MetaArchiveReceipt{Key: legacy, ContentDigest: archiveTestKey(3002)}, true); err != nil {
		t.Fatal(err)
	}
	rows, err := s.FileArchiveHistory(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]FileArchiveHistory{}
	for _, row := range rows {
		got[row.Key] = row
	}
	if len(got) != 5 {
		t.Fatalf("ghosts crowd out real history or survive filtering: visible=%d", len(got))
	}
	for _, key := range []string{ready, partial, empty, failed, legacy} {
		if _, ok := got[key]; !ok {
			t.Fatalf("lost real history %s", key)
		}
	}
	if got[ready].PartCount != 0 || got[ready].Requested != "2026-01-01" || got[partial].CompletedParts != 1 || got[partial].ImportedAt != 0 || got[empty].ImportedAt == 0 || got[empty].Parts[0].State != "checked" || got[failed].Parts[0].State != "link_origin" || got[failed].Parts[0].ImportedAt != 0 || got[failed].ImportedAt != 0 || got[legacy].ImportedAt == 0 {
		t.Fatal("history evidence changed")
	}
	var stored int
	if err = s.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM most_source_state WHERE account_id=? AND key GLOB ?", FileImportAccountID(owner), fileArchiveHistoryPrefix+"*").Scan(&stored); err != nil || stored != 130 {
		t.Fatalf("history filtering deleted data: stored=%d %v", stored, err)
	}
	before := got[partial]
	inspected, err := s.InspectMetaArchiveCollection(ctx, owner, partial, manifest, 2)
	if err != nil || !reflect.DeepEqual(before, inspected) {
		t.Fatalf("readonly changed a real partial receipt: %+v %+v %v", before, inspected, err)
	}
}
