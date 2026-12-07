package api

import (
	"encoding/json"
	"testing"

	"most/core/graph"
)

func TestChosenAvatarRefreshesCachedGraph(t *testing.T) {
	c, events := newBareCore(t)
	id, _, err := c.Store.EnsureIdentity(c.ctx, "androidcontacts", "avatar-fixture", "")
	if err != nil {
		t.Fatal(err)
	}
	hash, err := c.blobs.Put([]byte("contact photo fixture"))
	if err != nil {
		t.Fatal(err)
	}
	picture := string(c.blobs.URI(hash))
	if _, err = c.Store.DB.Exec(`UPDATE most_identity SET display_name = 'Alice', avatar = ? WHERE id = ?`, picture, id); err != nil {
		t.Fatal(err)
	}
	if _, err = c.people.Recompute(c.ctx); err != nil {
		t.Fatal(err)
	}
	pid, _, avatar, err := c.Store.PersonOfIdentity(c.ctx, id)
	if err != nil || pid == 0 || avatar != picture {
		t.Fatalf("fixture's canonical person: %d, %q, %v", pid, avatar, err)
	}
	// The startup prefetch can cache the empty store before this fixture writes its card.
	c.graph.MainChanged()
	graphAvatar := func() string {
		t.Helper()
		var result graph.NetworkResult
		if err := json.Unmarshal(call(t, c, "graph.network", map[string]bool{"unlinked": true}), &result); err != nil {
			t.Fatal(err)
		}
		for _, node := range result.Nodes {
			if node.Person.ID == pid {
				return node.Person.Avatar
			}
		}
		t.Fatal("fixture person missing from Graph")
		return ""
	}
	if got := graphAvatar(); got != picture {
		t.Fatalf("cached automatic avatar: %q", got)
	}

	countUpdates := func() int {
		t.Helper()
		count := 0
		for _, event := range events() {
			if event["type"] != "person.avatars_changed" {
				continue
			}
			ids, ok := event["person_ids"].([]any)
			if !ok || len(ids) != 1 || ids[0] != float64(pid) {
				t.Fatalf("unexpected avatar event: %+v", event)
			}
			count++
		}
		return count
	}
	choose := func(logo string) {
		t.Helper()
		call(t, c, "person.set_photo", map[string]any{"person_id": pid, "logo": logo})
	}
	choose("initials")
	if got := graphAvatar(); got != "" || countUpdates() != 1 {
		t.Fatalf("Graph should use initials and emit one update: %q", got)
	}
	choose("initials")
	if countUpdates() != 1 {
		t.Fatal("unchanged avatar emitted another update")
	}
	choose("")
	if got := graphAvatar(); got != picture || countUpdates() != 2 {
		t.Fatalf("Automatic should restore the avatar and emit an update: %q", got)
	}
}
