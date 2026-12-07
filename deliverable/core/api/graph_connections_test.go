package api

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"most/core/graph"
	"most/core/store"
)

func TestGraphShowsOwnedLinkedInImportsAsUnlinkedPeople(t *testing.T) {
	c, _ := newBareCore(t)
	owner := "linkedin:archive-fixture"
	if err := c.Store.UpsertAccount(c.ctx, &store.Account{ID: owner, Network: "linkedin", Kind: "chat"}); err != nil {
		t.Fatal(err)
	}
	var work store.Profile
	if err := json.Unmarshal(call(t, c, "profiles.create", map[string]any{"name": "Work"}), &work); err != nil {
		t.Fatal(err)
	}
	call(t, c, "profiles.set_account", map[string]any{"profile_id": work.ID, "account_id": owner, "member": true})
	path := filepath.Join(t.TempDir(), "Connections.csv")
	if err := os.WriteFile(path, []byte("First Name,Last Name,URL,Email Address,Company,Position,Connected On\n"+
		"Alice,Fixture,https://www.linkedin.com/in/test-alice,,,Engineer,11 Feb 2024\n"+
		"Bob,Fixture,https://www.linkedin.com/in/test-bob,,,Engineer,12 Feb 2024\n"), 0600); err != nil {
		t.Fatal(err)
	}
	call(t, c, "directory.import", map[string]any{"account_id": owner, "path": path})
	if _, err := c.Store.ImportIdentities(c.ctx, owner, store.OriginSearch, 0, []store.DirectoryEntry{
		{Network: "linkedin", NativeID: "search-only", Name: "Search Fixture"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.people.Recompute(c.ctx); err != nil {
		t.Fatal(err)
	}
	c.graph.MainChanged()
	network := func(unlinked bool) graph.NetworkResult {
		t.Helper()
		var result graph.NetworkResult
		if err := json.Unmarshal(call(t, c, "graph.network", map[string]any{"unlinked": unlinked}), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	if linked := network(false); len(linked.Nodes) != 0 {
		t.Fatalf("linked-only Graph has %d nodes", len(linked.Nodes))
	}
	all := network(true)
	if len(all.Nodes) != 2 || len(all.Links) != 0 {
		t.Fatalf("unlinked Graph has %d nodes and %d links: %+v", len(all.Nodes), len(all.Links), all.Nodes)
	}
	for _, node := range all.Nodes {
		if node.Circle != graph.UnlinkedCircle || !slices.Equal(node.Networks, []string{"linkedin"}) ||
			!slices.Contains(node.Profiles, work.ID) || slices.Contains(node.Profiles, store.GlobalProfile) ||
			!slices.Equal(node.AccountIDs, []string{owner}) {
			t.Fatalf("wrong circle, network or profile for archive node: %+v", node)
		}
	}
	if len(all.Accounts) != 1 || all.Accounts[0].ID != owner {
		t.Fatalf("file import must use the owner's account: %+v", all.Accounts)
	}
	call(t, c, "people.merge", map[string]any{"person_ids": []int64{all.Nodes[0].Person.ID, all.Nodes[1].Person.ID}})
	if merged := network(true); len(merged.Nodes) != 1 || !slices.Contains(merged.Nodes[0].Profiles, work.ID) {
		t.Fatalf("expected one merged archive node in Work, got %d nodes", len(merged.Nodes))
	}
	call(t, c, "directory.remove_import", map[string]any{"account_id": owner})
	if _, err := c.people.Recompute(c.ctx); err != nil {
		t.Fatal(err)
	}
	if after := network(true); len(after.Nodes) != 0 {
		t.Fatalf("forgotten import left %d graph nodes", len(after.Nodes))
	}
}

func TestGraphProfileManualConnectionScope(t *testing.T) {
	c, _ := newBareCore(t)
	alice, _ := netPerson(t, c, "telegram", "Alice Example", "alice", "Hello")
	bob, _ := netPerson(t, c, "telegram", "Bob Example", "bob", "Hello")
	charlie, _ := netPerson(t, c, "whatsapp", "Charlie Example", "charlie", "Hello")
	var work store.Profile
	if err := json.Unmarshal(call(t, c, "profiles.create", map[string]any{"name": "Work"}), &work); err != nil {
		t.Fatal(err)
	}
	call(t, c, "profiles.set_account", map[string]any{"profile_id": work.ID, "account_id": "telegram:1", "member": true})
	if err := c.setGraphConnection(manualConnectionParams{ProfileID: work.ID, PersonID: alice, OtherID: charlie, Label: "Friends"}, false); err == nil {
		t.Fatal("out-of-profile contact was linked")
	}
	call(t, c, "graph.connection.save", map[string]any{"profile_id": work.ID, "person_id": alice, "other_id": bob, "label": "Colleagues"})
	rowsFor := func(person int64, profile string) []graph.Connection {
		t.Helper()
		var rows []graph.Connection
		if err := json.Unmarshal(call(t, c, "graph.connections", map[string]any{
			"profile_id": profile, "person_id": person, "limit": 14,
		}), &rows); err != nil {
			t.Fatal(err)
		}
		return rows
	}
	rows := rowsFor(bob, work.ID)
	if len(rows) != 1 || rows[0].Person.ID != alice || len(rows[0].Manual) != 1 || len(rows[0].Why) != 1 ||
		rows[0].Manual[0].Label != "Colleagues" || rows[0].Why[0].Source != graph.SourceManualConnection {
		t.Fatal("manual source on the reverse profile graph is missing")
	}
	id := rows[0].Manual[0].ID
	networkFor := func(profile string, circleSize int) graph.NetworkResult {
		t.Helper()
		var result graph.NetworkResult
		if err := json.Unmarshal(call(t, c, "graph.network", map[string]any{"profile_id": profile, "circle_size": circleSize}), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	network := networkFor(work.ID, 0)
	if len(network.Links) != 1 || len(network.Nodes) != 2 || !network.Links[0].Manual ||
		network.Links[0].A != alice || network.Links[0].B != bob {
		t.Fatal("manual connection did not appear in its main Graph")
	}
	if len(networkFor(store.EverythingProfile, 20).Links) != 0 {
		t.Fatal("main Graph leaked a manual connection into another profile")
	}
	regrouped := networkFor(work.ID, -20)
	if !slices.Equal(regrouped.Links, network.Links) || len(regrouped.Nodes) != len(network.Nodes) {
		t.Fatal("regrouping changed manual links or their scope")
	}
	if len(rowsFor(alice, store.EverythingProfile)) != 0 {
		t.Fatal("profile-specific relationship was shown in Everything")
	}
	remove := map[string]any{"profile_id": work.ID, "person_id": bob, "other_id": alice, "id": id}
	call(t, c, "graph.connection.remove", remove)
	if len(rowsFor(alice, work.ID)) != 0 || len(networkFor(work.ID, 20).Links) != 0 {
		t.Fatal("removed relationship was still visible")
	}
}
