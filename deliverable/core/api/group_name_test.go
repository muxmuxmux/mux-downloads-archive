package api

import (
	"context"
	"encoding/json"
	"testing"
)

func TestGroupLocalName(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := context.Background()
	first := groupConversation(t, c, "!first-group:example.com", "Garden Circle")
	second := groupConversation(t, c, "!second-group:example.com", "Neighbourhood")
	if _, err := c.people.Recompute(ctx); err != nil {
		t.Fatal(err)
	}

	setName := func(id int64, name string) {
		t.Helper()
		call(t, c, "group.set_name", map[string]any{"conversation_id": id, "name": name})
	}
	detail := func(id int64) GroupDetail {
		t.Helper()
		var d GroupDetail
		if err := json.Unmarshal(call(t, c, "group.get", map[string]any{"conversation_id": id}), &d); err != nil {
			t.Fatal(err)
		}
		return d
	}

	setName(first, "  Weekend plans  ")
	setName(second, "Nearby friends")
	if d := detail(first); d.Title != "Weekend plans" || d.CustomName != d.Title || d.Conversations[0].Title != "Garden Circle" {
		t.Fatalf("unexpected single group names: %+v", d)
	}
	if err := c.Store.SetConversationTitle(ctx, first, "Garden Circle updates"); err != nil {
		t.Fatal(err)
	}
	call(t, c, "groups.merge", map[string]any{"conversation_ids": []int64{first, second}})
	if d := detail(second); d.ID != first || !d.Merged || d.Title != "Weekend plans" {
		t.Fatalf("linked group did not use its anchor's local name: %+v", d)
	}

	setName(second, "Summer planning")
	if d := detail(first); d.Title != "Summer planning" || len(d.Conversations) != 2 {
		t.Fatalf("rename through a member did not update the linked group: %+v", d)
	}
	rows := hubSearch(t, c, map[string]any{"query": "Summer planning"})
	if len(rows) != 1 || rows[0].Chat == nil || rows[0].Chat.Title != "Summer planning" || len(rows[0].Chat.ConversationIDs) != 2 {
		t.Fatalf("wrong search result for a locally named group: %+v", rows)
	}

	setName(second, "")
	if d := detail(second); d.CustomName != "" || d.Title != "Garden Circle updates" {
		t.Fatalf("automatic name did not restore the current network title: %+v", d)
	}
	call(t, c, "groups.split", map[string]any{"conversation_id": second})
	if d := detail(second); d.Merged || d.Title != "Nearby friends" || d.Conversations[0].Title != "Neighbourhood" {
		t.Fatalf("unlink did not restore the other room's own local name: %+v", d)
	}
}
