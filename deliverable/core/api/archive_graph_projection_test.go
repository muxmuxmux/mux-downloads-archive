package api

import (
	"encoding/json"
	"strings"
	"testing"

	"most/core/graph"
	"most/core/store"
)

func TestArchiveGraphThroughOrdinaryGraphAndMapAPI(t *testing.T) {
	c, _ := newBareCore(t)
	work, err := c.Store.CreateProfile(c.ctx, "Fixture", "", "")
	if err != nil {
		t.Fatal(err)
	}
	// Use the shipped Store writer, independently of the archive RPC redesign.
	_, err = c.Store.ApplyCurrentArchive(c.ctx, work.ID, store.CurrentArchiveImport{
		ID: strings.Repeat("d", 64),
		Graph: archiveRows(
			store.CurrentArchiveGraphRecord{Table: "graph_entities", Key: "[1]", Data: `{"id":1,"kind":"identity","key":"linkedin/erin","label":"Erin Fixture"}`},
			store.CurrentArchiveGraphRecord{Table: "graph_entities", Key: "[2]", Data: `{"id":2,"kind":"identity","key":"linkedin/no-place","label":"Avery Fixture"}`},
			store.CurrentArchiveGraphRecord{Table: "graph_edits", Key: "[1]", Data: `{"id":1,"kind":"manual_connection","args":"{\"a\":[\"linkedin/erin\"],\"b\":[\"linkedin/no-place\"],\"label\":\"Friend\"}"}`},
			store.CurrentArchiveGraphRecord{Table: "graph_edits", Key: "[2]", Data: `{"id":2,"kind":"location","args":"{\"identities\":[\"linkedin/erin\"],\"key\":\"custom\",\"precision\":\"city\",\"place\":{\"label\":\"Ottawa\",\"country\":\"CA\",\"lat\":45.42,\"lon\":-75.70}}"}`},
		),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.graph.SetState(c.ctx, graph.StateOn); err != nil {
		t.Fatal(err)
	}
	args := map[string]any{"profile_id": work.ID}
	var network graph.NetworkResult
	if err := json.Unmarshal(call(t, c, "graph.network", args), &network); err != nil || len(network.Nodes) != 2 ||
		len(network.Links) != 1 || !network.Links[0].Archived || network.Links[0].Manual {
		t.Fatalf("ordinary Graph = %+v, %v", network, err)
	}
	var page graph.MapMarkerPage
	if err := json.Unmarshal(call(t, c, "graph.map.markers", args), &page); err != nil || len(page.Markers) != 1 ||
		page.Markers[0].City != "Ottawa" || !page.Markers[0].Archived {
		t.Fatalf("ordinary Map = %+v, %v", page, err)
	}
	var search struct{ People []mapPersonMatch }
	if err := json.Unmarshal(call(t, c, "graph.map.search_people", map[string]any{"profile_id": work.ID, "query": "Erin"}), &search); err != nil ||
		len(search.People) != 1 || search.People[0].PersonID != page.Markers[0].ID {
		t.Fatalf("ordinary Map search = %+v, %v", search, err)
	}
	var focus mapFocusResult
	if err := json.Unmarshal(call(t, c, "graph.map.person", map[string]any{"profile_id": work.ID, "person_id": page.Markers[0].ID}), &focus); err != nil ||
		!focus.Archived || len(focus.Places) != 1 || focus.Places[0].Label != "Ottawa" || len(focus.Photos) != 0 {
		t.Fatalf("ordinary Map focus = %+v, %v", focus, err)
	}
	var other graph.MapMarkerPage
	if err := json.Unmarshal(call(t, c, "graph.map.markers", map[string]any{"profile_id": store.GlobalProfile, "revision": page.Revision}), &other); err != nil ||
		!other.Restart || len(other.Markers) != 0 {
		t.Fatalf("cross-profile Map page = %+v, %v", other, err)
	}
}
