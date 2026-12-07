package store

import (
	"strings"
	"testing"
)

func TestMetaCollectionPersistsPartialDeduplicatesAndCompletesOnlyAllParts(t *testing.T) {
	ctx := t.Context()
	s := openTest(t)
	owner := "messenger:collection-fixture"
	if err := s.UpsertAccount(ctx, &Account{ID: owner, Network: "messenger", Kind: "chat"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AcceptFileExport(ctx, owner); err != nil {
		t.Fatal(err)
	}
	entry := func(id string) DirectoryEntry {
		return DirectoryEntry{Network: FacebookExportNetwork, NativeID: id, Name: "Alice Example", Relation: "friend"}
	}
	if _, err := s.MergeMetaFileImport(ctx, owner, []DirectoryEntry{entry("old-fixture")}); err != nil {
		t.Fatal(err)
	}
	key, manifest := strings.Repeat("a", 64), strings.Repeat("b", 64)
	collection, err := s.MetaArchiveCollection(ctx, owner, key, manifest, 2)
	if err != nil || collection.State != "partial" || collection.ImportedAt != 0 || len(collection.Parts) != 2 {
		t.Fatalf("begin: %+v %v", collection, err)
	}
	status, err := s.FileImportStatus(ctx, FileImportAccountID(owner))
	if err != nil || status.ExportState != FileExportWaiting || status.People != 1 {
		t.Fatalf("begin status: %+v %v", status, err)
	}
	receipt := MetaArchiveReceipt{CollectionKey: key, ManifestDigest: manifest, PartIndex: 1, PartCount: 2, ContentDigest: strings.Repeat("c", 64)}
	status, changed, err := s.ApplyReadyMetaArchive(ctx, owner, []DirectoryEntry{entry("new-fixture")}, receipt, true)
	if err != nil || !changed || status.People != 2 || status.ExportState != FileExportWaiting || status.ExportArchiveKey != key {
		t.Fatalf("first: %+v %v %v", status, changed, err)
	}
	collection, err = s.MetaArchiveCollection(ctx, owner, key, manifest, 2)
	if err != nil || collection.ImportedAt != 0 || collection.CompletedParts != 1 || collection.Parts[0].State != "imported" {
		t.Fatalf("partial: %+v %v", collection, err)
	}
	replay, changed, err := s.ApplyReadyMetaArchive(ctx, owner, []DirectoryEntry{entry("new-fixture")}, receipt, true)
	if err != nil || changed || replay != status {
		t.Fatalf("duplicate: %+v %v %v", replay, changed, err)
	}
	receipt.ContentDigest = strings.Repeat("d", 64)
	if _, _, err = s.ApplyReadyMetaArchive(ctx, owner, []DirectoryEntry{entry("replacement-fixture")}, receipt, true); err == nil {
		t.Fatal("accepted changed part contents")
	}
	if _, err = s.MetaArchiveCollection(ctx, owner, key, strings.Repeat("e", 64), 2); err == nil {
		t.Fatal("accepted changed file list")
	}
	receipt.PartIndex, receipt.ContentDigest = 2, strings.Repeat("c", 64)
	if _, _, err = s.ApplyReadyMetaArchive(ctx, owner, []DirectoryEntry{}, receipt, true); err == nil {
		t.Fatal("duplicate callback assigned the same contents to another part")
	}
	receipt.PartIndex, receipt.ContentDigest = 2, strings.Repeat("f", 64)
	// A valid media-only ZIP uses a non-nil empty parsed list. It must retain earlier people.
	status, _, err = s.ApplyReadyMetaArchive(ctx, owner, []DirectoryEntry{}, receipt, true)
	if err != nil || status.People != 2 || status.ExportState != FileExportComplete {
		t.Fatalf("empty final part: %+v %v", status, err)
	}
	collection, err = s.MetaArchiveCollection(ctx, owner, key, manifest, 2)
	if err != nil || collection.CompletedParts != 2 || collection.ImportedAt == 0 || collection.State != "complete" || collection.Parts[1].State != "checked" {
		t.Fatalf("complete: %+v %v", collection, err)
	}
	rows, err := s.FileArchiveHistory(ctx, owner)
	if err != nil || len(rows) != 1 || rows[0].CompletedParts != 2 {
		t.Fatalf("durable history: %+v %v", rows, err)
	}
}

func TestMetaCollectionRejectsUnacceptedUnknownAndUnboundParts(t *testing.T) {
	ctx := t.Context()
	s := openTest(t)
	owner := "instagram:collection-fixture"
	if err := s.UpsertAccount(ctx, &Account{ID: owner, Network: "instagram", Kind: "chat"}); err != nil {
		t.Fatal(err)
	}
	key, manifest := strings.Repeat("a", 64), strings.Repeat("b", 64)
	if _, err := s.MetaArchiveCollection(ctx, owner, key, manifest, 2); err == nil {
		t.Fatal("collection without accepted setup")
	}
	if _, err := s.AcceptFileExport(ctx, owner); err != nil {
		t.Fatal(err)
	}
	receipt := MetaArchiveReceipt{CollectionKey: key, ManifestDigest: manifest, PartIndex: 1, PartCount: 2, ContentDigest: strings.Repeat("c", 64)}
	if _, _, err := s.ApplyReadyMetaArchive(ctx, owner, []DirectoryEntry{}, receipt, true); err == nil {
		t.Fatal("unbound part created collection")
	}
	if _, err := s.MetaArchiveCollection(ctx, owner, key, manifest, 2); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.ApplyReadyMetaArchive(ctx, owner, []DirectoryEntry{}, receipt, false); err == nil {
		t.Fatal("replacement permitted for partial collection")
	}
	receipt.PartIndex = 3
	if _, _, err := s.ApplyReadyMetaArchive(ctx, owner, []DirectoryEntry{}, receipt, true); err == nil {
		t.Fatal("out of range part")
	}
	receipt.PartIndex = 1
	receipt.PartCount = 3
	if _, _, err := s.ApplyReadyMetaArchive(ctx, owner, []DirectoryEntry{}, receipt, true); err == nil {
		t.Fatal("changed count")
	}
	row, err := s.InspectMetaArchiveCollection(ctx, owner, key, manifest, 2)
	if err != nil || row.CompletedParts != 0 || row.ImportedAt != 0 || len(row.Parts) != 2 {
		t.Fatalf("failed part recorded receipt: %+v %v", row, err)
	}
	rows, err := s.FileArchiveHistory(ctx, owner)
	if err != nil || len(rows) != 0 {
		t.Fatalf("unattempted collection became public import history: %+v %v", rows, err)
	}
}
