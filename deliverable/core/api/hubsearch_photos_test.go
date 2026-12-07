package api

import (
	"slices"
	"testing"

	"most/core/sources/gphotos"
	"most/core/store"
)

func TestHubSearchIncludesLocalPhotosPeopleInScope(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := c.ctx
	if err := gphotos.EnsureAccount(ctx, c.Store); err != nil {
		t.Fatal(err)
	}
	photoIdentity := func(native, name string) int64 {
		id, _, err := c.Store.EnsureIdentity(ctx, gphotos.Network, native, "")
		if err != nil {
			t.Fatal(err)
		}
		if err := c.Store.SetIdentityName(ctx, id, name); err != nil {
			t.Fatal(err)
		}
		return id
	}
	// These legacy identities have a display name but no provenance row.
	photo := photoIdentity("old-lake-name", "Mira Lake")
	alias := photoIdentity("old-field-name", "Rowan Field")
	if _, err := c.people.Recompute(ctx); err != nil {
		t.Fatal(err)
	}
	photoPerson := func(id int64) int64 {
		t.Helper()
		var personID int64
		if err := c.Store.DB.QueryRowContext(ctx, "SELECT person_id FROM most_person_identity WHERE identity_id = ?", id).Scan(&personID); err != nil {
			t.Fatal(err)
		}
		return personID
	}
	photoPersonID := photoPerson(photo)
	plainChat, _ := netPerson(t, c, "whatsapp", "Mira Lake", "mira-lake", "a fictional greeting")
	if photoPerson(photo) != photoPersonID || photoPersonID == plainChat {
		t.Fatal("a Photos name was merged into a same-name chat")
	}
	checkPhoto := func(profile string, rail map[string]any, want bool) {
		t.Helper()
		params := map[string]any{"query": "mira lake", "profile_id": profile}
		if rail != nil {
			params["rail"] = rail
		}
		seen := 0
		for _, r := range hubSearch(t, c, params) {
			if r.Person != nil && r.Person.ID == photoPersonID {
				seen++
				if r.Chat != nil || r.Reason != photoSearchReason {
					t.Fatalf("Photos result = %+v", r)
				}
			}
		}
		if want && seen != 1 || !want && seen != 0 {
			t.Fatalf("profile %s, rail %v: Photos results = %d, want match %t", profile, rail, seen, want)
		}
	}
	checkPhoto(store.GlobalProfile, nil, true)
	checkPhoto(store.EverythingProfile, map[string]any{"networks": []string{"whatsapp"}}, false)
	checkPhoto(store.GlobalProfile, map[string]any{"account_ids": []string{gphotos.AccountID}}, true)

	profile, err := c.Store.CreateProfile(ctx, "Photo archive", "folder", "")
	if err != nil {
		t.Fatal(err)
	}
	checkPhoto(profile.ID, nil, false)
	if err := c.Store.SetAccountMember(ctx, profile.ID, gphotos.AccountID, true); err != nil {
		t.Fatal(err)
	}
	checkPhoto(profile.ID, nil, true)
	checkPhoto(store.GlobalProfile, nil, false)

	chat, wa := netPerson(t, c, "whatsapp", "Robin Marsh", "robin-wa", "first channel")
	second, tg := netPerson(t, c, "telegram", "Robin Reed", "robin-tg", "second channel")
	mergedID, _, err := c.people.Merge(ctx, []int64{chat, second, photoPerson(alias)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	call(t, c, "people.rename", map[string]any{"person_id": mergedID, "name": "Robin Example"})
	rs := hubSearch(t, c, map[string]any{"query": "rowan field", "profile_id": store.EverythingProfile})
	if len(rs) != 1 || rs[0].Person == nil || rs[0].Person.ID != mergedID || rs[0].Reason != photoSearchReason ||
		rs[0].Chat == nil || len(rs[0].Chat.ConversationIDs) != 2 ||
		!slices.Contains(rs[0].Chat.ConversationIDs, wa) || !slices.Contains(rs[0].Chat.ConversationIDs, tg) {
		t.Fatalf("Photos alias should open the existing merged thread: %+v", rs)
	}
	if _, err := c.Store.SetAccountState(ctx, gphotos.AccountID, "LOGGED_OUT", "", "", ""); err != nil {
		t.Fatal(err)
	}
	checkPhoto(store.EverythingProfile, nil, false)
	if rs := hubSearch(t, c, map[string]any{"query": "rowan field", "profile_id": store.EverythingProfile}); len(rs) != 0 {
		t.Fatalf("disabled Photos alias still matched: %+v", rs)
	}
}
