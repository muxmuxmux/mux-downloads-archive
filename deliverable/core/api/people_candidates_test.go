package api

import (
	"encoding/json"
	"fmt"
	"testing"

	"most/core/people"
	"most/core/store"
)

func TestPeopleSearchAppliesProfileBeforeResultLimit(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := c.ctx
	profile, err := c.Store.CreateProfile(ctx, "Work", "", "")
	if err != nil {
		t.Fatal(err)
	}
	const name = "Alice Example"
	personID, conversationID := netPerson(t, c, "telegram", name, "in-profile", "Hello")
	if err = c.Store.SetAccountMember(ctx, profile.ID, "telegram:1", true); err != nil {
		t.Fatal(err)
	}
	if _, err = c.Store.DB.ExecContext(ctx, "UPDATE most_conversation SET last_activity_ts = 1 WHERE id = ?", conversationID); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 8; i++ {
		netPerson(t, c, "whatsapp", name, fmt.Sprintf("outside-profile-%d", i), "Hello")
	}

	for _, query := range []string{"", name} {
		t.Run("query="+query, func(t *testing.T) {
			var result []*people.PersonSummary
			params := map[string]any{"profile_id": store.EverythingProfile, "query": query, "limit": 1}
			if err := json.Unmarshal(call(t, c, "people.search", params), &result); err != nil {
				t.Fatal(err)
			}
			if len(result) != 1 || result[0].ID == personID {
				t.Fatalf("fixture did not rank an outside person above the in-profile result: %+v", result)
			}
			params["profile_id"] = profile.ID
			if err := json.Unmarshal(call(t, c, "people.search", params), &result); err != nil {
				t.Fatal(err)
			}
			if len(result) != 1 || result[0].ID != personID {
				t.Fatalf("eligible person %d missing: %+v", personID, result)
			}
		})
	}
}

func TestPeopleSearchFindsSavedIdentityHandle(t *testing.T) {
	c, _ := newBareCore(t)
	personID, _ := netPerson(t, c, "telegram", "Alice Example", "123456", "Hello")
	identityID, _, err := c.Store.EnsureIdentity(c.ctx, "telegram", "123456", "")
	if err != nil {
		t.Fatal(err)
	}
	if err = c.Store.SetIdentityHandle(c.ctx, identityID, "mountaintraveler"); err != nil {
		t.Fatal(err)
	}
	var result []*people.PersonSummary
	if err = json.Unmarshal(call(t, c, "people.search", map[string]any{"query": "mountaintraveler"}), &result); err != nil {
		t.Fatal(err)
	}
	if len(result) != 1 || result[0].ID != personID {
		t.Fatalf("saved handle did not resolve person %d: %+v", personID, result)
	}
}

func TestPeopleSearchRanksExactPrefixThenScopedNameTypo(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := c.ctx
	profile, err := c.Store.CreateProfile(ctx, "Work", "", "")
	if err != nil {
		t.Fatal(err)
	}
	exact, _ := netPerson(t, c, "whatsapp", "Nadja Vega", "profile-one", "Hello")
	prefix, _ := netPerson(t, c, "whatsapp", "Nadja Vega Silva", "profile-two", "Hello")
	// Only the identity has this spelling. The person's chosen name differs.
	fuzzy, _ := netPerson(t, c, "telegram", "Saved contact", "profile-three", "Hello")
	identity, _, err := c.Store.EnsureIdentity(ctx, "telegram", "profile-three", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Store.DB.ExecContext(ctx, "UPDATE most_identity SET display_name = ? WHERE id = ?", "Ndaja Vega", identity); err != nil {
		t.Fatal(err)
	}
	if err := c.Store.SetAccountMember(ctx, profile.ID, "telegram:1", true); err != nil {
		t.Fatal(err)
	}
	result := func(query, scope string, limit int) []*people.PersonSummary {
		t.Helper()
		var result []*people.PersonSummary
		if err := json.Unmarshal(call(t, c, "people.search", map[string]any{
			"profile_id": scope, "query": query, "limit": limit,
		}), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	rows := result("nadja vega", store.EverythingProfile, 3)
	if len(rows) != 3 || rows[0].ID != exact || rows[1].ID != prefix || rows[2].ID != fuzzy {
		t.Fatalf("exact, prefix and typo did not rank in that order: %+v", rows)
	}
	if rows := result("nadja vega", profile.ID, 1); len(rows) != 1 || rows[0].ID != fuzzy {
		t.Fatalf("out-of-profile names hid the eligible local typo match: %+v", rows)
	}
	netPerson(t, c, "telegram", "riverwatch@example.com", "profile-four", "Hello")
	if rows := result("rivreatch", profile.ID, 20); len(rows) != 0 {
		t.Fatalf("converted an address spelling into a person hit: %+v", rows)
	}
}
