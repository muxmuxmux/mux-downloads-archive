package api

import (
	"encoding/json"
	"testing"
	"time"

	"most/core/directory"
	"most/core/store"
)

func TestProfileRefreshUsesExactProfileAccountsAndCooldowns(t *testing.T) {
	c, _ := newBareCore(t)
	personID, _ := netPerson(t, c, "telegram", "Alice Fixture", "alice", "Hello")
	const personal = "telegram:1"
	const work = "telegram:work-fixture"
	const other = "telegram:other-fixture"
	for _, id := range []string{work, other} {
		if err := c.Store.UpsertAccount(c.ctx, &store.Account{ID: id, Kind: "chat", Network: "telegram"}); err != nil {
			t.Fatal(err)
		}
	}
	entry := store.DirectoryEntry{Network: "telegram", NativeID: "alice", Name: "Alice Fixture"}
	for _, origin := range []string{store.OriginDirectory, store.OriginLookup} {
		if _, err := c.Store.ImportIdentities(c.ctx, work, origin, 0, []store.DirectoryEntry{entry}); err != nil {
			t.Fatal(err)
		}
	}
	var profile store.Profile
	if err := json.Unmarshal(call(t, c, "profiles.create", map[string]any{"name": "Work"}), &profile); err != nil {
		t.Fatal(err)
	}
	call(t, c, "profiles.set_account", map[string]any{"profile_id": profile.ID, "account_id": work, "member": true})
	call(t, c, "profiles.set_account", map[string]any{"profile_id": profile.ID, "account_id": other, "member": true})
	personalTarget := &bridgeTarget{network: "telegram", accountID: personal}
	workTarget := &bridgeTarget{network: "telegram", accountID: work}
	targets := []directory.Target{personalTarget, workTarget, &bridgeTarget{network: "telegram", accountID: other}}
	for _, tc := range []struct {
		name, profileID, accountID string
		targets                    []directory.Target
		want                       *bridgeTarget
	}{
		{"work profile", profile.ID, "", targets, workTarget},
		{"global profile", store.GlobalProfile, "", targets, personalTarget},
		{"different profile", "profile-without-members", "", targets, nil},
		{"explicit personal", store.EverythingProfile, personal, targets, personalTarget},
		{"personal outside work", profile.ID, personal, targets, nil},
		{"known to another account", profile.ID, other, targets, nil},
		{"disconnected work account", profile.ID, work, targets[:1], nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := c.profileRefreshes(personID, tc.profileID, tc.accountID, tc.targets)
			if tc.want == nil && len(got) != 0 || tc.want != nil && (len(got) != 1 || got[0].target != tc.want || got[0].userID != "alice") {
				t.Fatalf("unexpected profile refreshes: %+v", got)
			}
		})
	}
	workRefresh := profileRefresh{workTarget, "alice"}
	personalRefresh := profileRefresh{personalTarget, "alice"}
	now := time.Date(2026, time.November, 27, 19, 0, 0, 0, time.UTC)
	if !c.claimProfileRefresh(workRefresh, now) || !c.claimProfileRefresh(personalRefresh, now) {
		t.Fatal("one account's refresh suppressed the other account")
	}
	if c.claimProfileRefresh(workRefresh, now.Add(time.Hour)) || c.claimProfileRefresh(personalRefresh, now.Add(time.Hour)) {
		t.Fatal("a refresh bypassed its account's cooldown")
	}
	if !c.claimProfileRefresh(workRefresh, now.Add(7*24*time.Hour)) {
		t.Fatal("the account remained in cooldown after seven days")
	}
}
