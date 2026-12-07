package api

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"most/core/graph"
	"most/core/knowledge"
	"most/core/store"
)

type providerDataFake struct {
	profile, account string
	records          knowledge.RecordQuery
	people           knowledge.AccountPeopleQuery
}

func (r *providerDataFake) ProviderSourceCoverage(_ context.Context, profileID, accountID string) ([]knowledge.Coverage, error) {
	r.profile, r.account = profileID, accountID
	return []knowledge.Coverage{{AccountID: accountID, Records: 7}}, nil
}

func (r *providerDataFake) ProviderSourceRecords(_ context.Context, query knowledge.RecordQuery) (knowledge.RecordPage, error) {
	r.records = query
	return knowledge.RecordPage{}, knowledge.ErrSourceChanged
}

func (r *providerDataFake) AccountPeople(_ context.Context, query knowledge.AccountPeopleQuery) (knowledge.AccountPeoplePage, error) {
	r.people = query
	return knowledge.AccountPeoplePage{Total: 4}, nil
}

func TestProviderDataRoutesUseTypedReader(t *testing.T) {
	ctx := context.Background()
	reader := &providerDataFake{}
	coverage, err := handleProviderData(ctx, reader, "data.source_coverage", json.RawMessage(`{"profile_id":"work","account_id":"fixture"}`))
	if err != nil || reader.profile != "work" || reader.account != "fixture" || coverage.([]knowledge.Coverage)[0].Records != 7 {
		t.Fatalf("coverage route parameters or reply: %+v %+v %v", reader, coverage, err)
	}
	_, err = handleProviderData(ctx, reader, "data.source_records", json.RawMessage(`{"collection":"fixture.contacts","after":"cursor"}`))
	if !errors.Is(err, knowledge.ErrSourceChanged) || reader.records.Collection != "fixture.contacts" || reader.records.After != "cursor" {
		t.Fatalf("records route parameters or typed error: %+v %v", reader.records, err)
	}
	people, err := handleProviderData(ctx, reader, "data.account_people", json.RawMessage(`{"account_ids":["fixture"],"limit":2}`))
	if err != nil || !slices.Equal(reader.people.AccountIDs, []string{"fixture"}) || reader.people.Limit != 2 || people.(knowledge.AccountPeoplePage).Total != 4 {
		t.Fatalf("people route parameters or reply: %+v %+v %v", reader.people, people, err)
	}
}

func TestProviderDataRemainsAvailableWithGraphOff(t *testing.T) {
	c, _ := newBareCore(t)
	const account = "linkedin:provider-fixture"
	if err := c.Store.UpsertAccount(c.ctx, &store.Account{ID: account, Network: "linkedin", Kind: "chat"}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "Connections.csv")
	if err := os.WriteFile(path, []byte("First Name,Last Name,URL,Connected On\n"+
		"Alice,Example,https://www.linkedin.com/in/alice-example,11 Feb 2024\n"), 0600); err != nil {
		t.Fatal(err)
	}
	call(t, c, "graph.set_state", map[string]any{"state": "off"})
	call(t, c, "directory.import", map[string]any{"account_id": account, "path": path})
	if _, err := c.people.Recompute(c.ctx); err != nil {
		t.Fatal(err)
	}
	var sources []knowledge.Coverage
	if err := json.Unmarshal(call(t, c, "data.source_coverage", map[string]any{"account_id": account}), &sources); err != nil ||
		len(sources) != 1 || sources[0].Accepted != 1 || sources[0].Records != 1 || sources[0].Identities != 1 || sources[0].People != 1 {
		t.Fatalf("coverage: %+v %v", sources, err)
	}
	var page knowledge.RecordPage
	if err := json.Unmarshal(call(t, c, "data.source_records", map[string]any{"account_id": account,
		"collection": store.LinkedInConnectionCollection}), &page); err != nil || len(page.Records) != 1 || page.Records[0].IdentityID == nil {
		t.Fatalf("record page: %+v %v", page, err)
	}
}

func TestAccountPeopleShadowGraphAndSearch(t *testing.T) {
	c, _ := newBareCore(t)
	const work, personal, workspace = "linkedin:work-fixture", "linkedin:personal-fixture", "slack:directory-fixture"
	for id, network := range map[string]string{work: "linkedin", personal: "linkedin", workspace: "slack"} {
		if err := c.Store.UpsertAccount(c.ctx, &store.Account{ID: id, Network: network, Kind: "chat"}); err != nil {
			t.Fatal(err)
		}
	}
	var profile store.Profile
	if err := json.Unmarshal(call(t, c, "profiles.create", map[string]any{"name": "Work"}), &profile); err != nil {
		t.Fatal(err)
	}
	call(t, c, "profiles.set_account", map[string]any{"profile_id": profile.ID, "account_id": work, "member": true})
	call(t, c, "profiles.set_account", map[string]any{"profile_id": profile.ID, "account_id": workspace, "member": true})
	shared := [][2]string{{"email", "alice@example.com"}}
	for _, owner := range []string{work, personal} {
		entries := []store.DirectoryEntry{
			{Network: "linkedin", NativeID: "owner/" + owner + "/alice", Name: "Alice Example", Keys: shared, Relation: "connection"},
			{Network: "linkedin", NativeID: "owner/" + owner + "/only", Name: "Only " + owner, Relation: "connection"},
		}
		if _, err := c.Store.ReplaceFileImport(c.ctx, owner, entries); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := c.Store.ImportIdentities(c.ctx, work, store.OriginDirectory, 1, []store.DirectoryEntry{
		{Network: "linkedin", NativeID: "alice-live", Name: "Alice Example", Keys: shared, Relation: "connection"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Store.ImportIdentities(c.ctx, work, store.OriginSearch, 1, []store.DirectoryEntry{
		{Network: "linkedin", NativeID: "search-only", Name: "Search Only"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Store.ImportIdentities(c.ctx, workspace, store.OriginDirectory, 1, []store.DirectoryEntry{
		{Network: "slack", NativeID: "directory-only", Name: "Slack Directory Only", Relation: "member"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.people.Recompute(c.ctx); err != nil {
		t.Fatal(err)
	}
	c.graph.MainChanged()

	accountPeople := func(profileID string, accountIDs []string, limit int) knowledge.AccountPeoplePage {
		t.Helper()
		var reply knowledge.AccountPeoplePage
		if err := json.Unmarshal(call(t, c, "data.account_people", knowledge.AccountPeopleQuery{
			ProfileID: profileID, AccountIDs: accountIDs, Limit: limit,
		}), &reply); err != nil {
			t.Fatal(err)
		}
		return reply
	}
	searchIDs := func(accountID string) []int64 {
		t.Helper()
		var reply SearchResponse
		if err := json.Unmarshal(call(t, c, "search.query", searchQueryParams{
			Scope: "hub", ProfileID: profile.ID, Rail: &store.HubFilter{AccountIDs: []string{accountID}},
		}), &reply); err != nil {
			t.Fatal(err)
		}
		var ids []int64
		for _, result := range reply.Results {
			if result.Person != nil {
				ids = append(ids, result.Person.ID)
			}
		}
		slices.Sort(ids)
		return ids
	}
	var graphResult graph.NetworkResult
	if err := json.Unmarshal(call(t, c, "graph.network", map[string]any{
		"unlinked": true, "profile_id": profile.ID,
	}), &graphResult); err != nil {
		t.Fatal(err)
	}
	graphIDs := map[string][]int64{}
	for _, node := range graphResult.Nodes {
		for _, account := range node.AccountIDs {
			graphIDs[account] = append(graphIDs[account], node.Person.ID)
		}
	}
	for _, ids := range graphIDs {
		slices.Sort(ids)
	}
	workPage := accountPeople(profile.ID, []string{work}, 50)
	var workIDs []int64
	var hasTwoWorkIdentities bool
	for _, person := range workPage.People {
		workIDs = append(workIDs, person.PersonID)
		if len(person.Evidence) == 2 {
			hasTwoWorkIdentities = person.Evidence[0].IdentityID != person.Evidence[1].IdentityID
		}
		for _, evidence := range person.Evidence {
			if evidence.AccountID != work || evidence.SourceAccountID != work && evidence.SourceAccountID != store.FileImportAccountID(work) {
				t.Fatalf("same-network evidence crossed accounts: %+v", evidence)
			}
		}
	}
	if workPage.Total != 2 || !hasTwoWorkIdentities || !slices.Equal(workIDs, searchIDs(work)) || !slices.Equal(workIDs, graphIDs[work]) {
		t.Fatalf("work shadow mismatch: %+v search=%v graph=%v", workPage, searchIDs(work), graphIDs[work])
	}
	all := accountPeople(store.EverythingProfile, []string{work, personal}, 1)
	if all.Total != 3 || len(all.People) != 1 || all.NextAfterPersonID == 0 || len(all.Accounts) != 2 ||
		all.Accounts[0].People != 2 || all.Accounts[1].People != 2 {
		t.Fatalf("shared person inflated population or page counts: %+v", all)
	}
	if outside := accountPeople(profile.ID, []string{personal}, 50); outside.Total != 0 {
		t.Fatalf("profile includes another account: %+v", outside)
	}
	slack := accountPeople(profile.ID, []string{workspace}, 50)
	if slack.Total != 1 || !slices.Equal(searchIDs(workspace), []int64{slack.People[0].PersonID}) ||
		len(graphIDs[workspace]) != 0 {
		t.Fatalf("directory-only coverage comparison: %+v search=%v graph=%v", slack, searchIDs(workspace), graphIDs[workspace])
	}
	checkExcluded := func(personID int64, unlinked bool) {
		t.Helper()
		var result graph.NetworkResult
		if err := json.Unmarshal(call(t, c, "graph.network", map[string]any{
			"unlinked": unlinked, "profile_id": profile.ID,
		}), &result); err != nil {
			t.Fatal(err)
		}
		for _, node := range result.Nodes {
			if node.Person.ID == personID {
				t.Fatalf("person %d was shown in the wrong Graph view (unlinked=%v)", personID, unlinked)
			}
		}
	}
	checkExcluded(slack.People[0].PersonID, true)
	checkExcluded(workIDs[0], false)
	call(t, c, "graph.hide_person", map[string]int64{"person_id": workIDs[0]})
	checkExcluded(workIDs[0], true)
	if !slices.Equal(searchIDs(work), workIDs) {
		t.Fatal("hiding a contact from Graph changed its Search eligibility")
	}
}
