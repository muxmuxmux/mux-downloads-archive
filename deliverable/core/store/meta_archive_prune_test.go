package store

import (
	"strings"
	"testing"
)

func TestNewCollectionSupersedesOnlyFailedCollectionsWithoutVerifiedParts(t *testing.T) {
	ctx := t.Context()
	s := openTest(t)
	owner := "messenger:prune-fixture"
	if err := s.UpsertAccount(ctx, &Account{ID: owner, Network: "messenger", Kind: "chat"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AcceptFileExport(ctx, owner); err != nil {
		t.Fatal(err)
	}
	manifest := strings.Repeat("b", 64)
	failed, progressed, fresh := strings.Repeat("1", 64), strings.Repeat("2", 64), strings.Repeat("3", 64)
	if _, err := s.MetaArchiveCollection(ctx, owner, progressed, manifest, 2); err != nil {
		t.Fatal(err)
	}
	receipt := MetaArchiveReceipt{CollectionKey: progressed, ManifestDigest: manifest, PartIndex: 1, PartCount: 2, ContentDigest: strings.Repeat("c", 64)}
	if _, _, err := s.ApplyReadyMetaArchive(ctx, owner, []DirectoryEntry{{Network: FacebookExportNetwork, NativeID: "fixture",
		Name: "Alice Example", Relation: "friend"}}, receipt, true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.MetaArchiveCollection(ctx, owner, failed, manifest, 2); err != nil {
		t.Fatal(err)
	}
	if err := s.SetMetaArchivePartIssue(ctx, owner, failed, manifest, 2, 1, "download"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.MetaArchiveCollection(ctx, owner, fresh, manifest, 2); err != nil {
		t.Fatal(err)
	}
	history, err := s.FileArchiveHistory(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	states := map[string]string{}
	for _, row := range history {
		states[row.Key] = row.State
	}
	if states[failed] != "superseded" || states[progressed] != "partial" || len(states) != 2 {
		t.Fatalf("history after a new selection: %v", states)
	}
	var parts string
	if err := s.DB.QueryRowContext(ctx, `SELECT json_extract(value,'$.parts[0].state') FROM most_source_state WHERE account_id=? AND key=?`,
		FileImportAccountID(owner), fileArchiveHistoryPrefix+failed).Scan(&parts); err != nil || parts != "download" {
		t.Fatalf("failure evidence lost: %q %v", parts, err)
	}
	// Reopening the same collection never prunes it or anything with progress.
	if _, err := s.MetaArchiveCollection(ctx, owner, fresh, manifest, 2); err != nil {
		t.Fatal(err)
	}
	if row, err := s.MetaArchiveCollection(ctx, owner, progressed, manifest, 2); err != nil || row.CompletedParts != 1 {
		t.Fatalf("progressed collection: %+v %v", row, err)
	}
}
