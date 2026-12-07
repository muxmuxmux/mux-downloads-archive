package api

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"most/core/store"
)

type graphFeed struct {
	State    string `json:"state"`
	Sections []struct {
		Cards []struct {
			Key  string `json:"key"`
			Kind string `json:"kind"`
			Line string `json:"line"`
		} `json:"cards"`
	} `json:"sections"`
}

func graphToday(t *testing.T, c *Core) graphFeed {
	t.Helper()
	var f graphFeed
	if err := json.Unmarshal(call(t, c, "graph.today", nil), &f); err != nil {
		t.Fatal(err)
	}
	return f
}

func graphState(t *testing.T, c *Core) string {
	t.Helper()
	var st struct {
		State string `json:"state"`
	}
	_ = json.Unmarshal(call(t, c, "graph.status", nil), &st)
	return st.State
}

// TestGraphSeparation (graph.md "How the separation is kept"): Graph is on by default; turned off,
// a contacts sync creates no graph.db; once on again, card birthdays reach Today; deleting graph.db
// from under the core leaves the hub, search and people answering, and Graph reports itself off.
func TestGraphSeparation(t *testing.T) {
	c, events := newBareCore(t)
	birthday := time.Now().In(c.location()).AddDate(0, 0, 2)
	contacts := map[string]any{"network": "androidcontacts", "region": "SK", "contacts": []map[string]any{{
		"key": "nadja", "name": "Nadja Ford", "phones": []string{"+421900000001"},
		"events": []map[string]any{{"type": "birthday", "date": birthday.AddDate(-30, 0, 0).Format(time.DateOnly)}},
	}}}
	if s := graphState(t, c); s != "on" {
		t.Fatalf("default state %q", s)
	}
	call(t, c, "graph.set_state", map[string]any{"state": "off"})
	call(t, c, "contacts.device_sync", contacts)
	dbPath := filepath.Join(c.cfg.DataDir, "graph.db")
	if _, err := os.Stat(dbPath); !os.IsNotExist(err) {
		t.Fatal("graph.db created while Graph is off")
	}
	if f := graphToday(t, c); f.State != "off" || len(f.Sections) != 0 {
		t.Fatalf("today while off %+v", f)
	}

	call(t, c, "graph.set_state", map[string]any{"state": "on"})
	reread := false
	for _, e := range events() {
		if e["type"] == "graph.reread_contacts" {
			reread = true
		}
	}
	if !reread {
		t.Fatal("turning Graph on did not ask for the contacts again")
	}
	call(t, c, "contacts.device_sync", contacts)
	var key string
	for deadline := time.Now().Add(10 * time.Second); key == "" && time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		for _, s := range graphToday(t, c).Sections {
			for _, card := range s.Cards {
				if card.Kind == "birthday" && card.Line == "Birthday · turns 30" {
					key = card.Key
				}
			}
		}
	}
	if key == "" {
		t.Fatalf("no birthday card: %+v", graphToday(t, c))
	}
	call(t, c, "graph.act", map[string]any{"key": key, "action": "dismiss"})
	call(t, c, "graph.places", map[string]any{"query": ""})
	call(t, c, "graph.facts", map[string]any{"person_id": 1})
	call(t, c, "graph.decorate", nil)
	call(t, c, "graph.reconnect", nil)
	call(t, c, "graph.moments", map[string]any{"person_id": 1})
	call(t, c, "graph.notify.set", map[string]any{"on": true})
	call(t, c, "timers.tick", nil)
	call(t, c, "graph.nearby.set", map[string]any{"name": "Bratislava"})
	call(t, c, "graph.nearby", nil)
	call(t, c, "graph.circles", nil)
	call(t, c, "graph.connections", map[string]any{"person_id": 1})
	call(t, c, "graph.who", map[string]any{"query": "Stripe"})
	call(t, c, "graph.source.set", map[string]any{"id": "text.messages", "on": true})
	call(t, c, "graph.map", nil)
	call(t, c, "graph.map.search", map[string]any{"query": "Lisbon"})
	call(t, c, "graph.geocode.status", nil)
	call(t, c, "graph.map.photos", map[string]any{"on": true})
	call(t, c, "graph.geocode.answer", map[string]any{"on": true})
	call(t, c, "graph.geocode.pending", nil)
	call(t, c, "graph.geocode.put", map[string]any{"results": []any{}})
	call(t, c, "graph.life_events", map[string]any{"person_id": 1})
	call(t, c, "graph.stories", map[string]any{"person_id": 1})
	call(t, c, "graph.story_rings", nil)
	call(t, c, "graph.notify.set", map[string]any{"on": false, "kind": "in_town"})
	call(t, c, "timers.tick", nil)

	if err := os.Remove(dbPath); err != nil {
		t.Fatal(err)
	}
	call(t, c, "hub.list", map[string]any{"limit": 10})
	call(t, c, "search", map[string]any{"query": "Nadja", "limit": 10})
	call(t, c, "people.directory", map[string]any{"limit": 10})
	if s := graphState(t, c); s != "off" {
		t.Fatalf("state after graph.db was deleted %q", s)
	}
	if f := graphToday(t, c); f.State != "off" {
		t.Fatalf("today after delete %+v", f)
	}

	// Turning it on again starts empty; turning it off deletes the file.
	call(t, c, "graph.set_state", map[string]any{"state": "on"})
	call(t, c, "graph.set_state", map[string]any{"state": "off"})
	if _, err := os.Stat(dbPath); !os.IsNotExist(err) {
		t.Fatal("off did not delete graph.db")
	}
}

func TestCircleGroupRouteUsesTheSourceAndAllMergedScopes(t *testing.T) {
	anchor := int64(10)
	source := &store.Conversation{ID: 20, Kind: "group", Title: "Same", ThreadGroupID: &anchor}
	sibling := &store.Conversation{ID: anchor, Kind: "group", Title: "Same", ThreadGroupID: &anchor}
	profilesOf := func(c *store.Conversation) []string {
		if c.ID == source.ID {
			return []string{"work", "shared"}
		}
		return []string{"personal", "shared"}
	}
	convs := []*store.Conversation{sibling, source}
	route := circleGroupRouteOf(convs, source.ID, "Same", profilesOf)
	if route == nil || !route.Merged || len(route.Profiles) != 1 || route.Profiles[0] != "shared" {
		t.Fatalf("unexpected merged route %+v", route)
	}
	for _, id := range []int64{0, 123} {
		if got := circleGroupRouteOf(convs, id, "Same", profilesOf); got != nil {
			t.Fatalf("resolved a missing source by title: %+v", got)
		}
	}
	if got := circleGroupRouteOf(convs, source.ID, "Old title", profilesOf); got != nil {
		t.Fatalf("resolved a renamed source: %+v", got)
	}
	source.ThreadGroupID = nil
	if got := circleGroupRouteOf([]*store.Conversation{source}, source.ID, "Same", profilesOf); got == nil || got.Merged {
		t.Fatalf("standalone conversation should open directly: %+v", got)
	}
}
