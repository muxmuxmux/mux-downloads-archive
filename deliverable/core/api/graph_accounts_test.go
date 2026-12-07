package api

import (
	"encoding/json"
	"maps"
	"slices"
	"testing"

	"most/core/graph"
	"most/core/store"
)

func TestGraphNetworkUsesExactAccounts(t *testing.T) {
	c, _ := newBareCore(t)
	alice, _ := netPerson(t, c, "telegram", "Alice Fixture", "alice", "Hello")
	bob, _ := netPerson(t, c, "telegram", "Bob Fixture", "bob", "Hello")

	const personal = "telegram:1"
	const work = "telegram:work-fixture"
	const lookup = "telegram:lookup-fixture"
	for _, id := range []string{work, lookup} {
		if err := c.Store.UpsertAccount(c.ctx, &store.Account{
			ID: id, Kind: "chat", Network: "telegram", RemoteName: "Test Account",
		}); err != nil {
			t.Fatal(err)
		}
	}
	directory := []store.DirectoryEntry{{Network: "telegram", NativeID: "bob", Name: "Bob Fixture"}}
	for _, source := range []struct{ id, origin string }{
		{work, store.OriginDirectory},
		{work, store.OriginCard},
		{lookup, store.OriginLookup},
		{lookup, store.OriginSearch},
	} {
		if _, err := c.Store.ImportIdentities(c.ctx, source.id, source.origin, 0, directory); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := c.people.Recompute(c.ctx); err != nil {
		t.Fatal(err)
	}
	c.graph.MainChanged()
	call(t, c, "account.set_prefs", map[string]any{"account_id": work, "label": "Work Telegram"})
	var profile store.Profile
	if err := json.Unmarshal(call(t, c, "profiles.create", map[string]any{"name": "Work"}), &profile); err != nil {
		t.Fatal(err)
	}
	call(t, c, "profiles.set_account", map[string]any{"profile_id": profile.ID, "account_id": work, "member": true})

	for _, scope := range []string{store.EverythingProfile, profile.ID, store.EverythingProfile} {
		var result graph.NetworkResult
		if err := json.Unmarshal(call(t, c, "graph.network", map[string]any{
			"unlinked": true, "profile_id": scope,
		}), &result); err != nil {
			t.Fatal(err)
		}
		names := make(map[string]string)
		for _, account := range result.Accounts {
			names[account.ID] = account.Name
		}
		wantAccounts := map[string]string{work: "Work Telegram"}
		mesh := map[int64][]string{bob: {work}}
		if scope != profile.ID {
			wantAccounts[personal] = names[personal]
			mesh[alice] = []string{personal}
			mesh[bob] = []string{personal, work}
		}
		if !maps.Equal(names, wantAccounts) {
			t.Fatalf("%s: wrong account choices: %v", scope, names)
		}
		for _, node := range result.Nodes {
			if expected, ok := mesh[node.Person.ID]; !ok || !slices.Equal(node.AccountIDs, expected) {
				t.Fatalf("%s: wrong account membership for %d: %v", scope, node.Person.ID, node.AccountIDs)
			}
			delete(mesh, node.Person.ID)
		}
		if len(mesh) != 0 {
			t.Fatalf("%s: missing Graph people: %v", scope, mesh)
		}
	}
}
