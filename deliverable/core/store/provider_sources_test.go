package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"most/core/knowledge"
)

func TestProviderSourceLinkedInArchive(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	const work, personal = "linkedin:work", "linkedin:personal"
	for _, owner := range []string{work, personal} {
		if err := s.UpsertAccount(ctx, &Account{ID: owner, Network: "linkedin", Kind: "chat"}); err != nil {
			t.Fatal(err)
		}
	}
	profile, err := s.CreateProfile(ctx, "Work", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.SetAccountMember(ctx, profile.ID, work, true); err != nil {
		t.Fatal(err)
	}
	connections := []DirectoryEntry{
		{Network: "linkedin", NativeID: "owner/13:linkedin:work/alice", Name: "Alice Example", Relation: "connection",
			Extra: map[string]string{"export_position": "Designer"}, Keys: [][2]string{{"email", "alice@example.com"}}},
		{Network: "linkedin", NativeID: "owner/13:linkedin:work/bob", Name: "Bob Fixture", Relation: "connection"},
	}
	history := map[string][]LinkedInArchiveEntry{
		LinkedInArchiveMessage: {{Timestamp: 1000, Conversation: "thread-a", Text: "Archive text is kept in its original row."}},
	}
	first := LinkedInArchiveReceipt{ContentHash: strings.Repeat("a", 64)}
	if _, changed, err := s.ReplaceLinkedInArchive(ctx, work, connections, history, nil, first); err != nil || !changed {
		t.Fatalf("first import: changed=%v err=%v", changed, err)
	}
	personalEntry := DirectoryEntry{Network: "linkedin", NativeID: "owner/17:linkedin:personal/alice", Name: "Alice Example", Relation: "connection"}
	if _, err = s.ReplaceFileImport(ctx, personal, []DirectoryEntry{personalEntry}); err != nil {
		t.Fatal(err)
	}
	coverage, err := s.ProviderSourceCoverage(ctx, profile.ID, "")
	if err != nil || len(coverage) != 2 || coverage[0].AccountID != work || coverage[0].Records != 2 || coverage[0].Identities != 2 {
		t.Fatalf("work coverage: %+v %v", coverage, err)
	}
	page, err := s.ProviderSourceRecords(ctx, knowledge.RecordQuery{ProfileID: profile.ID, AccountID: work, Collection: LinkedInConnectionCollection, After: "", Limit: 1})
	if err != nil || len(page.Records) != 1 || page.Next == "" || page.Revision != 1 {
		t.Fatalf("first page: %+v %v", page, err)
	}
	if !hasProviderFact(page.Records[0], "contact.email", "email", "alice@example.com") ||
		!hasProviderFact(page.Records[0], "employment.title", "text", "Designer") {
		t.Fatalf("typed facts: %+v", page.Records[0])
	}
	next, err := s.ProviderSourceRecords(ctx, knowledge.RecordQuery{ProfileID: profile.ID, AccountID: work, Collection: LinkedInConnectionCollection, After: page.Next, Limit: 1})
	if err != nil || len(next.Records) != 1 || next.Next != "" || next.Records[0].NativeKey != connections[1].NativeID {
		t.Fatalf("second page: %+v %v", next, err)
	}
	if scoped, err := s.ProviderSourceRecords(ctx, knowledge.RecordQuery{ProfileID: profile.ID, AccountID: personal, Collection: LinkedInConnectionCollection, After: "", Limit: 1}); err != nil || len(scoped.Records) != 0 {
		t.Fatalf("personal account appeared in Work: %+v %v", scoped, err)
	}
	if _, changed, err := s.ReplaceLinkedInArchive(ctx, work, connections, history, nil, first); err != nil || changed {
		t.Fatalf("same receipt replayed: changed=%v err=%v", changed, err)
	}
	invites := map[string][]LinkedInArchiveEntry{LinkedInArchiveInvitation: {{Timestamp: 2000, Direction: "INCOMING"}}}
	if _, _, err = s.ReplaceLinkedInArchive(ctx, work, nil, invites, nil, LinkedInArchiveReceipt{ContentHash: strings.Repeat("b", 64)}); err != nil {
		t.Fatal(err)
	}
	message, err := s.ProviderSourceRecords(ctx, knowledge.RecordQuery{ProfileID: profile.ID, AccountID: work, Collection: LinkedInMessageCollection, After: "", Limit: 1})
	if err != nil || message.Revision != 1 || len(message.Records) != 1 || *message.Records[0].ArchiveOrdinal != 0 ||
		!hasProviderFact(message.Records[0], "message.conversation", "source_key", "thread-a") {
		t.Fatalf("uncovered message section changed: %+v %v", message, err)
	}
	invitation, err := s.ProviderSourceRecords(ctx, knowledge.RecordQuery{ProfileID: profile.ID, AccountID: work, Collection: LinkedInInvitationCollection, After: "", Limit: 1})
	if err != nil || len(invitation.Records) != 1 || !hasProviderFact(invitation.Records[0], "request.actionability", "text", "historical") {
		t.Fatalf("historical invitation: %+v %v", invitation, err)
	}
	if _, err = s.ReplaceFileImport(ctx, work, connections[:1]); err != nil {
		t.Fatal(err)
	}
	if _, err = s.ProviderSourceRecords(ctx, knowledge.RecordQuery{ProfileID: profile.ID, AccountID: work, Collection: LinkedInConnectionCollection, After: page.Next, Limit: 1}); err == nil {
		t.Fatal("a cursor survived snapshot replacement")
	}
	if _, err = s.ReplaceFileImport(ctx, work, nil); err != nil {
		t.Fatal(err)
	}
	remaining, err := s.ProviderSourceCoverage(ctx, EverythingProfile, "")
	if err != nil || len(remaining) != 1 || remaining[0].AccountID != personal {
		t.Fatalf("forget deleted the wrong coverage: %+v %v", remaining, err)
	}
}

func TestProviderSourceBatchKeepsPriorSnapshotOnPartialAndRollback(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	const owner, collection = "telegram:fixture", "telegram.contacts"
	if err := s.UpsertAccount(ctx, &Account{ID: owner, Network: "telegram", Kind: "chat"}); err != nil {
		t.Fatal(err)
	}
	commit := func(coverage, cursor string, records []knowledge.Record) error {
		t.Helper()
		tx, err := s.DB.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()
		if err = applyProviderBatch(ctx, tx, knowledge.Batch{AccountID: owner, Collection: collection, Coverage: coverage,
			SchemaVersion: 1, Cursor: cursor, Records: records}); err != nil {
			return err
		}
		return tx.Commit()
	}
	first := knowledge.Record{NativeKey: "telegram-a", Kind: "identity"}
	addProviderFact(&first, "contact.name", "Alice Fixture")
	second := knowledge.Record{NativeKey: "telegram-b", Kind: "identity"}
	addProviderFact(&second, "contact.name", "Bob Fixture")
	if err := commit(knowledge.Snapshot, "first", []knowledge.Record{first, second}); err != nil {
		t.Fatal(err)
	}
	first.Facts[0].Value = "Alice Updated"
	if err := commit(knowledge.Partial, "page", []knowledge.Record{first}); err != nil {
		t.Fatal(err)
	}
	bad := knowledge.Record{NativeKey: "telegram-bad", Kind: "identity", Facts: []knowledge.Fact{{Predicate: "contact.email", ValueType: "text", Value: "invalid"}}}
	if err := commit(knowledge.Delta, "bad", []knowledge.Record{bad}); err == nil {
		t.Fatal("invalid typed fact committed")
	}
	page, err := s.ProviderSourceRecords(ctx, knowledge.RecordQuery{ProfileID: GlobalProfile, AccountID: owner, Collection: collection, After: "", Limit: 10})
	if err != nil || page.Revision != 2 || len(page.Records) != 2 ||
		!hasProviderFact(page.Records[0], "contact.name", "text", "Alice Updated") || page.Records[1].Revision != 1 {
		t.Fatalf("partial/failure changed another record: %+v %v", page, err)
	}
	var cursor string
	if err = s.DB.QueryRow(`SELECT cursor FROM most_provider_stream WHERE account_id=? AND collection=?`, owner, collection).Scan(&cursor); err != nil || cursor != "page" {
		t.Fatalf("failed batch advanced cursor: %q %v", cursor, err)
	}
}

func TestProviderSourceCursorCannotFollowRecreatedStream(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	const owner = "linkedin:recreated-fixture"
	if err := s.UpsertAccount(ctx, &Account{ID: owner, Network: "linkedin", Kind: "chat"}); err != nil {
		t.Fatal(err)
	}
	rows := []DirectoryEntry{
		{Network: "linkedin", NativeID: "owner/recreated-fixture/alice", Name: "Alice Fixture", Relation: "connection"},
		{Network: "linkedin", NativeID: "owner/recreated-fixture/bob", Name: "Bob Fixture", Relation: "connection"},
	}
	if _, err := s.ReplaceFileImport(ctx, owner, rows); err != nil {
		t.Fatal(err)
	}
	query := knowledge.RecordQuery{AccountID: owner, Collection: LinkedInConnectionCollection, Limit: 1}
	page, err := s.ProviderSourceRecords(ctx, query)
	if err != nil || page.Revision != 1 || page.Next == "" {
		t.Fatalf("first stream: %+v %v", page, err)
	}
	if _, err = s.ReplaceFileImport(ctx, owner, nil); err != nil {
		t.Fatal(err)
	}
	if _, err = s.ReplaceFileImport(ctx, owner, rows); err != nil {
		t.Fatal(err)
	}
	query.After = page.Next
	if _, err = s.ProviderSourceRecords(ctx, query); !errors.Is(err, knowledge.ErrSourceChanged) {
		t.Fatalf("old cursor followed the recreated stream: %v", err)
	}
}

func TestProviderSourceMigrationBackfillsKnownEvidence(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite3", "file:"+filepath.Join(t.TempDir(), "before.db")+"?_foreign_keys=on")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := New(db)
	if err = s.upgradeTo(ctx, 45); err != nil {
		t.Fatal(err)
	}
	const owner = "linkedin:migration"
	if err = s.UpsertAccount(ctx, &Account{ID: owner, Network: "linkedin", Kind: "chat"}); err != nil {
		t.Fatal(err)
	}
	entry := DirectoryEntry{Network: "linkedin", NativeID: "owner/18:linkedin:migration/alice", Name: "Alice Fixture",
		Relation: "connection", Extra: map[string]string{"export_position": "Designer"}, Keys: [][2]string{{"email", "alice@example.com"}}}
	if _, err = s.ImportIdentities(ctx, FileImportAccountID(owner), OriginDirectory, 1, []DirectoryEntry{entry}); err != nil {
		t.Fatal(err)
	}
	const data = `{"timestamp":1000,"conversation":"archive-thread","text":"Retained fixture"}`
	if _, err = db.Exec(`INSERT INTO most_linkedin_archive(account_id,kind,ordinal,ts,data) VALUES (?,'message',0,1000,?)`, owner, data); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err = s.Upgrade(ctx); err != nil {
			t.Fatal(err)
		}
	}
	coverage, err := s.ProviderSourceCoverage(ctx, EverythingProfile, owner)
	if err != nil || len(coverage) != 2 || coverage[0].Records != 1 || coverage[0].Coverage != "legacy" || coverage[0].SchemaVersion != 0 {
		t.Fatalf("legacy coverage: %+v %v", coverage, err)
	}
	page, err := s.ProviderSourceRecords(ctx, knowledge.RecordQuery{ProfileID: EverythingProfile, AccountID: owner, Collection: LinkedInConnectionCollection, After: "", Limit: 10})
	if err != nil || len(page.Records) != 1 || !hasProviderFact(page.Records[0], "employment.title", "text", "Designer") {
		t.Fatalf("legacy facts: %+v %v", page, err)
	}
	var retained, integrity string
	if err = db.QueryRow(`SELECT data FROM most_linkedin_archive WHERE account_id=? AND ordinal=0`, owner).Scan(&retained); err != nil || retained != data {
		t.Fatalf("canonical archive changed: %q %v", retained, err)
	}
	if err = db.QueryRow(`PRAGMA integrity_check`).Scan(&integrity); err != nil || integrity != "ok" {
		t.Fatalf("database integrity: %q %v", integrity, err)
	}
}

func TestProviderSourceMonthlyInstagramRetainsFieldEvidence(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	const owner = "instagram:fixture"
	if err := s.UpsertAccount(ctx, &Account{ID: owner, Network: "instagram", Kind: "chat"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AcceptFileExport(ctx, owner); err != nil {
		t.Fatal(err)
	}
	alice := DirectoryEntry{Network: InstagramExportNetwork, NativeID: "owner/instagram-fixture/alice", Name: "Alice Fixture",
		Relation: "following", Extra: map[string]string{"export_following_on": "2026-01-15", "export_url": "https://www.instagram.com/alice-example/"}}
	bob := DirectoryEntry{Network: InstagramExportNetwork, NativeID: "owner/instagram-fixture/bob", Name: "Bob Fixture", Relation: "follower"}
	if _, err := s.ReplaceFileImport(ctx, owner, []DirectoryEntry{alice, bob}); err != nil {
		t.Fatal(err)
	}
	alice.Relation, alice.Extra = "follower", map[string]string{"export_followed_on": "2026-02-05"}
	if _, err := s.MergeMetaFileImport(ctx, owner, []DirectoryEntry{alice}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.ExecContext(ctx, `UPDATE most_version SET version=46`); err != nil {
		t.Fatal(err)
	}
	if err := s.Upgrade(ctx); err != nil {
		t.Fatal(err)
	}
	query := knowledge.RecordQuery{AccountID: owner, Collection: InstagramRelationshipCollection}
	page, err := s.ProviderSourceRecords(ctx, query)
	if err != nil || page.Revision != 2 || len(page.Records) != 2 || page.Records[1].Revision != 1 {
		t.Fatalf("monthly/replay removed an unseen person: %+v %v", page, err)
	}
	observed := map[string]int64{}
	for _, fact := range page.Records[0].Facts {
		observed[fact.Predicate] = fact.ObservedRevision
	}
	if observed["relationship.follows_you"] != 2 || observed["connection.followed_on"] != 2 ||
		observed["relationship.you_follow"] != 1 || observed["connection.following_on"] != 1 || observed["contact.profile_url"] != 1 ||
		!hasProviderFact(page.Records[0], "connection.following_on", "date", "2026-01-15") {
		t.Fatalf("monthly import or migration replay lost or re-attributed field evidence: %+v", page.Records[0].Facts)
	}
	coverage, err := s.ProviderSourceCoverage(ctx, EverythingProfile, owner)
	if err != nil || len(coverage) != 1 || coverage[0].Coverage != knowledge.Partial || coverage[0].Accepted != 1 || coverage[0].Records != 2 {
		t.Fatalf("monthly coverage: %+v %v", coverage, err)
	}
	if _, err = s.MergeMetaFileImport(ctx, owner, []DirectoryEntry{}); err != nil {
		t.Fatal(err)
	}
	if empty, err := s.ProviderSourceCoverage(ctx, EverythingProfile, owner); err != nil || len(empty) != 1 ||
		empty[0].Revision != 3 || empty[0].Accepted != 0 || empty[0].Records != 2 {
		t.Fatalf("empty monthly coverage: %+v %v", empty, err)
	}
	if _, err = s.ReplaceFileImport(ctx, owner, []DirectoryEntry{alice}); err != nil {
		t.Fatal(err)
	}
	page, err = s.ProviderSourceRecords(ctx, query)
	if err != nil || page.Revision != 4 || len(page.Records) != 1 || hasProviderFact(page.Records[0], "relationship.you_follow", "boolean", "true") {
		t.Fatalf("full snapshot failed to replace prior directions: %+v %v", page, err)
	}
	if _, err = s.ReplaceFileImport(ctx, owner, nil); err != nil {
		t.Fatal(err)
	}
	if page, err = s.ProviderSourceRecords(ctx, query); err != nil || len(page.Records) != 0 || page.Revision != 0 {
		t.Fatalf("forgotten evidence remains: %+v %v", page, err)
	}
}

func TestProviderSourceMigrationBackfillsMeta(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite3", "file:"+filepath.Join(t.TempDir(), "before-meta.db")+"?_foreign_keys=on")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := New(db)
	if err = s.upgradeTo(ctx, 46); err != nil {
		t.Fatal(err)
	}
	const owner = "messenger:legacy"
	if err = s.UpsertAccount(ctx, &Account{ID: owner, Network: "messenger", Kind: "chat"}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.ImportIdentities(ctx, FileImportAccountID(owner), OriginDirectory, 1, []DirectoryEntry{{
		Network: FacebookExportNetwork, NativeID: "owner/friend-fixture", Name: "Friend Fixture", Relation: "friend",
		Extra: map[string]string{"export_date": "2026-02-20"},
	}}); err != nil {
		t.Fatal(err)
	}
	if err = s.Upgrade(ctx); err != nil {
		t.Fatal(err)
	}
	page, err := s.ProviderSourceRecords(ctx, knowledge.RecordQuery{AccountID: owner, Collection: FacebookFriendCollection})
	if err != nil || page.Revision != 1 || len(page.Records) != 1 ||
		!hasProviderFact(page.Records[0], "connection.date", "date", "2026-02-20") {
		t.Fatalf("legacy Meta evidence: %+v %v", page, err)
	}
}

func hasProviderFact(record knowledge.Record, predicate, valueType, value string) bool {
	for _, fact := range record.Facts {
		if fact.Predicate == predicate && fact.ValueType == valueType && fact.Value == value {
			return true
		}
	}
	return false
}
