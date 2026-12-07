package store

import (
	"context"
	"strings"
	"testing"
)

func TestFileExportFolderIssuePreservesProviderState(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	owner := "linkedin:folder-test"
	if err := s.UpsertAccount(ctx, &Account{ID: owner, Network: "linkedin", Kind: "chat"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AcceptFileExport(ctx, owner); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetFileExportState(ctx, owner, FileExportSignIn, ""); err != nil {
		t.Fatal(err)
	}
	status, changed, err := s.SetFileExportFolderIssue(ctx, owner, FileExportFolderAccess)
	if err != nil || !changed || status.ExportState != FileExportWaiting || status.ExportIssue != FileExportSignIn ||
		status.FolderIssue != FileExportFolderAccess {
		t.Fatalf("report folder failure: %+v changed=%v err=%v", status, changed, err)
	}
	status, changed, err = s.SetFileExportFolderIssue(ctx, owner, "")
	if err != nil || !changed || status.ExportState != FileExportWaiting || status.ExportIssue != FileExportSignIn || status.FolderIssue != "" {
		t.Fatalf("clear folder failure: %+v changed=%v err=%v", status, changed, err)
	}
	if _, changed, err = s.SetFileExportFolderIssue(ctx, owner, ""); err != nil || changed {
		t.Fatalf("unchanged folder status: changed=%v err=%v", changed, err)
	}
	if _, _, err = s.SetFileExportFolderIssue(ctx, "linkedin:missing", FileExportFolderUnreadable); err == nil {
		t.Fatal("accepted a folder issue for a missing account")
	}
}

func TestFileImportReplacementAndOwnerRemoval(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	const first, second = "linkedin:example-1", "linkedin:example-2"
	for _, owner := range []string{first, second} {
		if err := s.UpsertAccount(ctx, &Account{ID: owner, Network: "linkedin", Kind: "chat"}); err != nil {
			t.Fatal(err)
		}
	}
	row := func(native, email string) DirectoryEntry {
		return DirectoryEntry{Network: LinkedInExportNetwork, NativeID: native, Relation: "connection", Name: "Alice Example",
			Keys: [][2]string{{"email", email}}, Extra: map[string]string{"export_company": "Acme Example"}}
	}
	if _, err := s.ReplaceFileImport(ctx, first, []DirectoryEntry{row("first-a", "alice@example.com"), row("first-b", "bob@example.com")}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReplaceFileImport(ctx, second, []DirectoryEntry{row("second-a", "alice@example.com")}); err != nil {
		t.Fatal(err)
	}
	var originalID int64
	if err := s.DB.QueryRow(`SELECT id FROM most_identity WHERE native_id = 'first-a'`).Scan(&originalID); err != nil {
		t.Fatal(err)
	}
	reimport := row("first-a", "alice-new@example.com")
	reimport.Extra = nil
	if result, err := s.ReplaceFileImport(ctx, first, []DirectoryEntry{reimport}); err != nil || result.People != 1 || result.At == 0 {
		t.Fatalf("replacement: %+v, %v", result, err)
	}
	var id int64
	var oldFields int
	if err := s.DB.QueryRow(`SELECT id,
		EXISTS (SELECT 1 FROM most_identity_key WHERE identity_id = i.id AND value = 'alice@example.com')
			OR json_extract(i.extra, '$.export_company') IS NOT NULL
		FROM most_identity i WHERE native_id = 'first-a'`).Scan(&id, &oldFields); err != nil || id != originalID || oldFields != 0 {
		t.Fatalf("replacement: id=%d old fields=%d %v", id, oldFields, err)
	}
	var rows int
	if err := s.DB.QueryRow(`SELECT COUNT(*) FROM most_identity WHERE network = ?`, LinkedInExportNetwork).Scan(&rows); err != nil || rows != 2 {
		t.Fatalf("preserved export rows: %d %v", rows, err)
	}
	if err := s.DeleteAccountData(ctx, first); err != nil {
		t.Fatal(err)
	}
	if status, err := s.FileImportStatus(ctx, FileImportAccountID(first)); err != nil || status.At != 0 {
		t.Fatalf("removed account import status: %+v %v", status, err)
	}
	if status, err := s.FileImportStatus(ctx, FileImportAccountID(second)); err != nil || status.People != 1 {
		t.Fatalf("other account import status: %+v %v", status, err)
	}
	if err := s.DB.QueryRow(`SELECT COUNT(*) FROM most_identity WHERE network = ?`, LinkedInExportNetwork).Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("remaining export rows: %d %v", rows, err)
	}
}

func TestMonthlyInstagramImportKeepsPreviousPeopleAndFollowDirections(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	owner := "instagram:monthly-fixture"
	if err := s.UpsertAccount(ctx, &Account{ID: owner, Network: "instagram", Kind: "chat"}); err != nil {
		t.Fatal(err)
	}
	row := func(handle, relation string) DirectoryEntry {
		return DirectoryEntry{Network: InstagramExportNetwork, NativeID: handle, Name: handle, Relation: relation}
	}
	if _, err := s.MergeMetaFileImport(ctx, owner, []DirectoryEntry{row("alice", "following")}); err == nil {
		t.Fatal("monthly import accepted without setup")
	}
	if _, err := s.AcceptFileExport(ctx, owner); err != nil {
		t.Fatal(err)
	}
	_, err := s.ReplaceFileImport(ctx, owner, []DirectoryEntry{row("alice", "following"), row("bob", "follower")})
	if err != nil {
		t.Fatal(err)
	}
	monthly := []DirectoryEntry{row("alice", "follower"), row("carol", "following")}
	for range 2 {
		status, err := s.MergeMetaFileImport(ctx, owner, monthly)
		if err != nil || status.People != 3 || status.ExportState != FileExportComplete {
			t.Fatalf("monthly import: %+v %v", status, err)
		}
	}
	var relation string
	err = s.DB.QueryRow(`SELECT s.relation FROM most_identity_source s JOIN most_identity i ON i.id = s.identity_id
		WHERE s.account_id = ? AND i.native_id = 'alice'`, FileImportAccountID(owner)).Scan(&relation)
	if err != nil || relation != "mutual_follow" {
		t.Fatalf("both follow directions: %q %v", relation, err)
	}
}

func TestLinkedInArchiveReceiptAndExportConsent(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	const owner, other = "linkedin:example-1", "linkedin:example-2"
	for _, id := range []string{owner, other} {
		if err := s.UpsertAccount(ctx, &Account{ID: id, Network: "linkedin", Kind: "chat"}); err != nil {
			t.Fatal(err)
		}
	}
	status, err := s.SetFileExportState(ctx, owner, FileExportSignIn, "")
	if err != nil || status.ExportState != "" || status.ExportIssue != FileExportSignIn {
		t.Fatalf("issue before consent: %+v %v", status, err)
	}
	if offers, err := s.ActiveFileExports(ctx); err != nil || len(offers) != 1 ||
		offers[0].AccountID != owner || offers[0].State != "" || offers[0].Issue != FileExportSignIn {
		t.Fatalf("status of unaccepted owner: %+v %v", offers, err)
	}
	if status, err = s.AcceptFileExport(ctx, owner); err != nil || status.ExportState != FileExportWaiting || status.ExportIssue != "" {
		t.Fatalf("accepted setup: %+v %v", status, err)
	}

	partial := LinkedInArchiveReceipt{ArchiveKey: strings.Repeat("a", 64), ContentHash: strings.Repeat("1", 64), KeepWaiting: true}
	status, changed, err := s.ReplaceLinkedInArchive(ctx, owner, nil, map[string][]LinkedInArchiveEntry{
		LinkedInArchiveInvitation: {{Timestamp: 1, From: "Alice Example"}},
	}, nil, partial)
	if err != nil || !changed || status.ExportState != FileExportWaiting || status.Invitations != 1 {
		t.Fatalf("partial import: %+v changed=%v err=%v", status, changed, err)
	}
	if imported, err := s.LinkedInArchiveImported(ctx, other, partial.ArchiveKey); err != nil || imported {
		t.Fatalf("receipt leaked to another account: %v %v", imported, err)
	}
	if imported, err := s.LinkedInArchiveImported(ctx, owner, partial.ArchiveKey); err != nil || !imported {
		t.Fatalf("missing receipt after partial import: %v %v", imported, err)
	}
	if _, _, err = s.ReplaceLinkedInArchive(ctx, other, nil, map[string][]LinkedInArchiveEntry{
		LinkedInArchiveInvitation: {},
	}, nil, partial); err == nil {
		t.Fatal("accepted a partial import without consent")
	}

	full := LinkedInArchiveReceipt{ArchiveKey: strings.Repeat("b", 64), ContentHash: strings.Repeat("2", 64)}
	if _, err = s.SetFileExportState(ctx, owner, FileExportComplete, full.ArchiveKey); err == nil {
		t.Fatal("completed an archive before the receipt existed")
	}
	status, changed, err = s.ReplaceLinkedInArchive(ctx, owner, nil, map[string][]LinkedInArchiveEntry{
		LinkedInArchiveMessage: {{Timestamp: 2, From: "Bob Example"}},
	}, nil, full)
	if err != nil || !changed || status.ExportState != FileExportComplete || status.Invitations != 1 || status.Messages != 1 {
		t.Fatalf("completed import: %+v changed=%v err=%v", status, changed, err)
	}
	duplicate := LinkedInArchiveReceipt{ContentHash: partial.ContentHash}
	res, changed, err := s.ReplaceLinkedInArchive(ctx, owner, nil, map[string][]LinkedInArchiveEntry{
		LinkedInArchiveInvitation: {},
	}, nil, duplicate)
	if err != nil || changed || res != status {
		t.Fatalf("duplicate reverted newer status: %+v changed=%v err=%v", res, changed, err)
	}
	if _, err = s.ReplaceFileImport(ctx, owner, nil); err != nil {
		t.Fatal(err)
	}
	if imported, err := s.LinkedInArchiveImported(ctx, owner, full.ArchiveKey); err != nil || imported {
		t.Fatalf("receipt after forget: %v %v", imported, err)
	}
	if res, err := s.FileImportStatus(ctx, FileImportAccountID(owner)); err != nil || res != (FileImportStatus{}) {
		t.Fatalf("consent after forget: %+v %v", res, err)
	}
}

func TestMetaReadyImportBindsChallengeAndReceiptToTheSameAccount(t *testing.T) {
	ctx := t.Context()
	s := openTest(t)
	const owner, other = "messenger:fixture-one", "messenger:fixture-two"
	for _, id := range []string{owner, other} {
		if err := s.UpsertAccount(ctx, &Account{ID: id, Network: "messenger", Kind: "chat"}); err != nil {
			t.Fatal(err)
		}
	}
	key := strings.Repeat("a", 64)
	receipt := MetaArchiveReceipt{Key: key, ContentDigest: strings.Repeat("b", 64)}
	entries := []DirectoryEntry{{Network: FacebookExportNetwork, NativeID: "fixture-alice", Relation: "friend", Name: "Alice Example"}}
	if _, _, err := s.ApplyReadyMetaArchive(ctx, other, entries, receipt, true); err == nil {
		t.Fatal("imported a ready archive without that account’s consent")
	}
	if _, err := s.AcceptFileExport(ctx, owner); err != nil {
		t.Fatal(err)
	}
	observation := FileArchiveHistory{Key: key, State: "ready", Requested: "2026-02-28"}
	if err := s.ObserveFileArchive(ctx, owner, observation); err != nil {
		t.Fatal(err)
	}
	held, err := s.SetFileExportProgress(ctx, owner, FileExportReauthRequired, key, "")
	if err != nil || held.ExportIssue != FileExportReauthRequired || held.ExportArchiveKey != key || held.At != 0 {
		t.Fatalf("hold: %+v, %v", held, err)
	}
	imported, changed, err := s.ApplyReadyMetaArchive(ctx, owner, entries, receipt, true)
	if err != nil || !changed || imported.At == 0 || imported.People != 1 || imported.ExportIssue != "" || imported.ExportArchiveKey != "" {
		t.Fatalf("import: %+v, changed=%v, %v", imported, changed, err)
	}
	observation.State = "unavailable"
	if err = s.ObserveFileArchive(ctx, owner, observation); err != nil {
		t.Fatal(err)
	}
	history, err := s.FileArchiveHistory(ctx, owner)
	if err != nil || len(history) != 1 || history[0].State != "unavailable" ||
		history[0].ImportedAt != imported.At || history[0].ContentDigest != receipt.ContentDigest {
		t.Fatalf("verified import lost when download became unavailable: %+v, %v", history, err)
	}
	if replay, _, err := s.ApplyReadyMetaArchive(ctx, owner, entries, receipt, true); err != nil || replay.At != imported.At {
		t.Fatalf("replayed receipt changed import time: %+v, %v", replay, err)
	}
	if otherHistory, err := s.FileArchiveHistory(ctx, other); err != nil || len(otherHistory) != 0 {
		t.Fatal("archive history crossed accounts")
	}
}

func TestFileExportConnectionDoesNotClaimARequestWasSubmitted(t *testing.T) {
	ctx := t.Context()
	s := openTest(t)
	const owner = "linkedin:fixture"
	if err := s.UpsertAccount(ctx, &Account{ID: owner, Network: "linkedin", Kind: "chat"}); err != nil {
		t.Fatal(err)
	}
	connected, err := s.ConnectFileExport(ctx, owner)
	if err != nil || connected.ExportState != FileExportConnected || connected.At != 0 {
		t.Fatalf("connected: %+v, %v", connected, err)
	}
	pickups, err := s.LinkedInExportPickups(ctx)
	if err != nil || len(pickups) != 1 || pickups[0].Waiting || pickups[0].Completed {
		t.Fatalf("ready-only eligibility: %+v, %v", pickups, err)
	}
	waiting, err := s.AcceptFileExport(ctx, owner)
	if err != nil || waiting.ExportState != FileExportWaiting {
		t.Fatalf("waiting for a verified request: %+v, %v", waiting, err)
	}
	failed, err := s.SetFileExportProgress(ctx, owner, FileExportError, "", "link_timeout")
	if err != nil || failed.ExportIssue != FileExportError || failed.ExportDetail != "link_timeout" {
		t.Fatalf("download handoff error: %+v, %v", failed, err)
	}
	again, err := s.ConnectFileExport(ctx, owner)
	if err != nil || again != waiting {
		t.Fatalf("connecting again lost existing pending state: %+v, %v", again, err)
	}
}
