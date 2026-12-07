package store

import (
	"strings"
	"testing"
)

func TestArchiveTransferUpgradeV59ExposesPriorImport(t *testing.T) {
	ctx := t.Context()
	db, err := SchemaTemplate(ctx, 59)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	library := New(db)
	profile, err := library.CreateProfile(ctx, "Work", "", "")
	if err != nil {
		t.Fatal(err)
	}
	const liveAccount = "telegram:fixture"
	if err := library.UpsertAccount(ctx, &Account{ID: liveAccount, Network: "telegram", LoginID: "fixture", Kind: "chat"}); err != nil {
		t.Fatal(err)
	}
	if err := library.SetAccountMember(ctx, profile.ID, liveAccount, true); err != nil {
		t.Fatal(err)
	}
	liveChat, _, err := library.EnsureConversation(ctx, "fixture-chat", liveAccount, "group")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := library.InsertItem(ctx, &Item{AccountID: liveAccount, ConversationID: liveChat, NativeID: "duplicate",
		Kind: "message", Summary: "Current copy", TS: 2000}, true); err != nil {
		t.Fatal(err)
	}
	if _, err := library.ApplyCurrentArchive(ctx, profile.ID, CurrentArchiveImport{
		ID: strings.Repeat("a", 64),
		Contacts: currentArchiveFixtureRows(CurrentArchiveContact{SourceID: 1, Name: "Alice Example", Identities: []CurrentArchiveIdentity{
			{SourceID: 3, Network: "email", NativeID: "alice@example.com", Name: "Alice Example"},
		}}),
		Conversations: currentArchiveFixtureRows(CurrentArchiveConversation{SourceID: 1, Network: "telegram",
			AccountID: liveAccount, ProviderID: "fixture", NativeID: "fixture-chat", Kind: "group", Title: "Historical copy"}),
		Items: currentArchiveFixtureRows(
			CurrentArchiveItem{SourceID: 1, ConversationSourceID: 1, NativeID: "duplicate",
				Kind: "message", Summary: "Older duplicate", Timestamp: 2000},
			CurrentArchiveItem{SourceID: 2, ConversationSourceID: 1, NativeID: "only-archive",
				Kind: "message", Summary: "Preserved history", Timestamp: 1000}),
	}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := library.Upgrade(ctx); err != nil {
			t.Fatal(err)
		}
	}
	items, err := library.ChannelTimeline(ctx, liveChat, TimelineQuery{ArchiveProfile: profile.ID})
	if err != nil || len(items) != 2 || items[0].Summary != "Preserved history" || items[1].Summary != "Current copy" {
		t.Fatalf("matched timeline = %+v, %v", items, err)
	}
	items, err = library.ChannelTimeline(ctx, liveChat, TimelineQuery{ArchiveProfile: GlobalProfile})
	if err != nil || len(items) != 1 || items[0].Summary != "Current copy" {
		t.Fatalf("archive visibility escaped profile: %+v, %v", items, err)
	}
	threads, err := library.ListThreads(ctx, HubFilter{ProfileID: profile.ID})
	if err != nil || len(threads) != 1 || threads[0].ConversationID != liveChat {
		t.Fatalf("live Inbox preference: %+v, %v", threads, err)
	}
	var contacts, stores int
	var integrity string
	err = db.QueryRow(`SELECT (SELECT count(*) FROM most_archive_person WHERE profile_id=?),
		(SELECT count(*) FROM most_account),(SELECT integrity_check FROM pragma_integrity_check)`, profile.ID).Scan(&contacts, &stores, &integrity)
	if err != nil || contacts != 1 || stores != 1 || integrity != "ok" {
		t.Fatalf("migration integrity: %d/%d/%s, %v", contacts, stores, integrity, err)
	}
}

func currentArchiveFixtureRows[T any](values ...T) func(func(T, error) bool) {
	return func(yield func(T, error) bool) {
		for _, value := range values {
			if !yield(value, nil) {
				return
			}
		}
	}
}
