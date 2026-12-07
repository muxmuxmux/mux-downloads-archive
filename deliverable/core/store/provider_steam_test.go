package store

import (
	"context"
	"testing"

	"most/core/knowledge"
)

func TestSteamProviderEvidenceFollowsMembershipAndRequests(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	const account = "steam/fixture"
	if err := s.UpsertAccount(ctx, &Account{ID: account, Network: "steam", Kind: "chat"}); err != nil {
		t.Fatal(err)
	}
	page := func(collection string) knowledge.RecordPage {
		t.Helper()
		data, err := s.ProviderSourceRecords(ctx, knowledge.RecordQuery{AccountID: account, Collection: collection})
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	const first = "alice-fixture"
	const sibling = "bob-fixture"
	entries := []DirectoryEntry{
		{Network: "steam", NativeID: first, Name: "Alice Fixture", Relation: "friend", Extra: map[string]string{"steam_avatar_expected": "known-hash"}},
		{Network: "steam", NativeID: sibling, Name: "Bob Fixture", Relation: "friend"},
	}
	roster := func(entries []DirectoryEntry) {
		t.Helper()
		if _, err := s.ReplaceDirectorySnapshot(ctx, account, entries); err != nil {
			t.Fatal(err)
		}
	}
	roster(entries)
	roster(entries)
	before := page(SteamRosterCollection)
	if before.Revision != 1 || len(before.Records) != 2 || !hasProviderFact(before.Records[0], "steam.avatar_hash", "text", "known-hash") {
		t.Fatalf("initial Steam evidence or repeated snapshot: %+v", before)
	}
	firstID := *before.Records[0].IdentityID
	const avatar = "mxc://most.local/fixture"
	if changed, err := s.SetSteamAvatar(ctx, firstID, account, "known-hash", "", avatar); err != nil || !changed {
		t.Fatalf("Steam avatar transaction: %v %v", changed, err)
	}
	roster([]DirectoryEntry{{Network: "steam", NativeID: first, Relation: "friend"}})
	after := page(SteamRosterCollection)
	if len(after.Records) != 1 || !hasProviderFact(after.Records[0], "contact.name", "text", "Alice Fixture") ||
		!hasProviderFact(after.Records[0], "contact.avatar_ref", "asset_ref", avatar) {
		t.Fatalf("omitted fields or removed membership: %+v", after)
	}
	entries[0].Extra["steam_avatar_expected"] = "default-hash"
	roster(entries[:1])
	if changed, err := s.SetSteamAvatar(ctx, firstID, account, "default-hash", avatar, ""); err != nil || !changed {
		t.Fatalf("Steam default avatar transaction: %v %v", changed, err)
	}
	if record := page(SteamRosterCollection).Records[0]; hasProviderFact(record, "contact.avatar_ref", "asset_ref", avatar) {
		t.Fatalf("explicit default kept cached avatar evidence: %+v", record)
	}
	requests := []*StoredRequest{{Kind: RequestFriend, NativeID: sibling, Name: "Bob Fixture", URL: "https://steamcommunity.com/"}}
	replaceRequests := func(records []*StoredRequest) {
		t.Helper()
		if _, _, err := s.ReplaceRequests(ctx, account, []string{RequestFriend}, records, true); err != nil {
			t.Fatal(err)
		}
	}
	replaceRequests(requests)
	if result := page(SteamRequestsCollection); len(result.Records) != 1 ||
		!hasProviderFact(result.Records[0], "request.state", "text", "pending") {
		t.Fatalf("Steam request evidence: %+v", result)
	}
	if err := s.AddIdentitySource(ctx, firstID, account, OriginChat, "", 0); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RemoveAccountSources(ctx, account, OriginDirectory); err != nil {
		t.Fatal(err)
	}
	if page(SteamRosterCollection).Revision != 0 || len(page(SteamRequestsCollection).Records) != 1 {
		t.Fatal("forget kept the roster or removed independent requests")
	}
	var remaining int
	if err := s.DB.QueryRow(`SELECT count(*) FROM most_identity_source WHERE identity_id=? AND account_id=? AND origin='chat'`, firstID, account).Scan(&remaining); err != nil || remaining != 1 {
		t.Fatalf("forget removed chat provenance: %d %v", remaining, err)
	}
	replaceRequests(nil)
	if expired := page(SteamRequestsCollection); expired.Revision != 2 || len(expired.Records) != 0 {
		t.Fatalf("authoritative empty request list did not expire pending proof: %+v", expired)
	}
}
