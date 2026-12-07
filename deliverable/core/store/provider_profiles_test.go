package store

import (
	"context"
	"testing"

	"most/core/knowledge"
)

func TestObservedDirectoryProfileExactScopeAndRemoval(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	const home, work = "slack:home", "slack:work"
	for _, account := range []string{home, work} {
		if err := s.UpsertAccount(ctx, &Account{ID: account, Network: "slack", Kind: "chat"}); err != nil {
			t.Fatal(err)
		}
	}
	const native = "team-user"
	putPage := func(account string, gen int64, facts ...knowledge.Fact) int64 {
		t.Helper()
		ids, err := s.ImportIdentities(ctx, account, OriginDirectory, gen, []DirectoryEntry{
			{Network: "slack", NativeID: native, Name: "Alex Example", ProfileFacts: facts},
		})
		if err != nil || len(ids) != 1 {
			t.Fatalf("directory page: %v %v", ids, err)
		}
		return ids[0]
	}
	workFacts := []knowledge.Fact{
		{Predicate: "employment.title", ValueType: "text", Value: "Designer"},
		{Predicate: "contact.phone", ValueType: "phone", Value: "+16135550101"},
		{Predicate: "contact.pronouns", ValueType: "text", Value: "they/them"},
		{Predicate: "profile.username", ValueType: "text", Value: "alex"},
		{Predicate: "profile.timezone", ValueType: "text", Value: "America/Toronto"},
		{Predicate: "profile.workspace", ValueType: "text", Value: "Example Studio"},
	}
	workID := putPage(work, 1, workFacts...)
	if homeID := putPage(home, 1, knowledge.Fact{Predicate: "employment.title", ValueType: "text", Value: "Volunteer"}); workID != homeID {
		t.Fatalf("provider identity duplicated for the same workspace user: %d %d", workID, homeID)
	}
	putPage(work, 2, knowledge.Fact{Predicate: "contact.name", ValueType: "text", Value: "Alex E."})
	read := func(account string) knowledge.RecordPage {
		t.Helper()
		page, err := s.ProviderSourceRecords(ctx, knowledge.RecordQuery{ProfileID: EverythingProfile,
			AccountID: account, Collection: "slack.profile", Scope: OriginDirectory})
		if err != nil {
			t.Fatal(err)
		}
		return page
	}
	if page := read(work); len(page.Records) != 1 || *page.Records[0].IdentityID != workID ||
		!hasProviderFact(page.Records[0], "employment.title", "text", "Designer") ||
		!hasProviderFact(page.Records[0], "contact.name", "text", "Alex E.") {
		t.Fatalf("work profile omitted or contaminated: %+v", page)
	}
	for _, fact := range workFacts {
		if page := read(work); !hasProviderFact(page.Records[0], fact.Predicate, fact.ValueType, fact.Value) {
			t.Fatalf("partial work profile omitted %s", fact.Predicate)
		}
	}
	if page := read(home); len(page.Records) != 1 || !hasProviderFact(page.Records[0], "employment.title", "text", "Volunteer") {
		t.Fatalf("home profile contaminated: %+v", page)
	}
	if _, err := s.FinishDirectoryPass(ctx, work, 3); err != nil {
		t.Fatal(err)
	}
	if page := read(work); len(page.Records) != 0 || page.Revision != 3 {
		t.Fatalf("finished directory kept an unseen profile: %+v", page)
	}
	if _, err := s.RemoveAccountSources(ctx, home, OriginDirectory); err != nil {
		t.Fatal(err)
	}
	if page := read(home); len(page.Records) != 0 || page.Revision != 0 {
		t.Fatalf("forget left the profile stream behind: %+v", page)
	}
}

func TestObservedProfileRefreshRequiresExactAccountEvidence(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	const owner, other = "googlechat:work", "googlechat:other"
	for _, account := range []string{owner, other} {
		if err := s.UpsertAccount(ctx, &Account{ID: account, Network: "googlechat", Kind: "chat"}); err != nil {
			t.Fatal(err)
		}
	}
	const native = "fixture-user"
	if _, err := s.ImportIdentities(ctx, owner, OriginChat, 0, []DirectoryEntry{{Network: "googlechat", NativeID: native}}); err != nil {
		t.Fatal(err)
	}
	facts := []knowledge.Fact{{Predicate: "contact.email", ValueType: "email", Value: "alex@example.com"}}
	if wrote, err := s.RecordProviderProfile(ctx, other, "googlechat", native, facts); err != nil || wrote {
		t.Fatalf("different account wrote profile evidence: %t %v", wrote, err)
	}
	if wrote, err := s.RecordProviderProfile(ctx, owner, "googlechat", native, facts); err != nil || !wrote {
		t.Fatalf("known source could not write profile: %t %v", wrote, err)
	}
	page, err := s.ProviderSourceRecords(ctx, knowledge.RecordQuery{ProfileID: EverythingProfile,
		AccountID: owner, Collection: "googlechat.profile", Scope: "refresh"})
	if err != nil || len(page.Records) != 1 || !hasProviderFact(page.Records[0], "contact.email", "email", "alex@example.com") {
		t.Fatalf("typed owner profile missing: %+v %v", page, err)
	}
}
