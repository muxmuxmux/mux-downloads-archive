package graph

import (
	"fmt"
	"strings"
	"testing"

	"most/core/store"
)

func archiveRecord(table string, id int, data string) store.CurrentArchiveGraphRecord {
	return store.CurrentArchiveGraphRecord{Table: table, Key: fmt.Sprintf("[%d]", id), Data: data}
}

func applyArchiveGraph(t *testing.T, f *fixture, archive, profile string, records ...store.CurrentArchiveGraphRecord) {
	t.Helper()
	_, err := f.st.ApplyCurrentArchive(f.ctx, profile, store.CurrentArchiveImport{
		ID: strings.Repeat(archive, 64), Graph: func(yield func(store.CurrentArchiveGraphRecord, error) bool) {
			for _, row := range records {
				if !yield(row, nil) {
					return
				}
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestArchivedGraphAndMapReadAlreadyAppliedRowsInOriginalProfile(t *testing.T) {
	f := newFixture(t)
	work, err := f.st.CreateProfile(f.ctx, "Work", "", "")
	if err != nil {
		t.Fatal(err)
	}
	// Commit the legacy rows before opening Graph. No re-import or projection transaction.
	applyArchiveGraph(t, f, "a", work.ID,
		archiveRecord("graph_entities", 1, `{"id":1,"kind":"identity","label":"Alice Fixture","key":"linkedin/alice"}`),
		archiveRecord("graph_entities", 2, `{"id":2,"kind":"identity","label":"Alice Fixture","key":"linkedin/namesake"}`),
		archiveRecord("graph_claims", 1, `{"id":1,"subject":1,"object":2,"predicate":"friend","status":"active"}`),
		archiveRecord("graph_claims", 2, `{"id":2,"subject":1,"predicate":"located_in","status":"active","confidence":0.8,"value":"{\"city\":\"Ottawa\",\"region\":\"Ontario\",\"country\":\"CA\",\"precision\":\"city\"}"}`),
		archiveRecord("graph_claims", 3, `{"id":3,"subject":2,"predicate":"lives_in","status":"retracted","value":"{\"city\":\"Toronto\",\"country\":\"CA\"}"}`),
	)
	f.on()
	for _, scope := range []string{work.ID, store.EverythingProfile, store.GlobalProfile, ""} {
		net, err := f.g.NetworkWithProfile(f.ctx, 10, false, scope)
		if err != nil {
			t.Fatal(err)
		}
		markers, err := f.g.MapMarkers(f.ctx, MapMarkerQuery{ProfileID: scope})
		if err != nil {
			t.Fatal(err)
		}
		if scope == store.GlobalProfile || scope == "" {
			if len(net.Nodes) != 0 || len(markers.Markers) != 0 {
				t.Fatalf("archive escaped scope %q: %+v, %+v", scope, net, markers)
			}
			continue
		}
		if len(net.Nodes) != 2 || len(net.Links) != 1 || !net.Links[0].Archived || net.Nodes[0].Person.ID == net.Nodes[1].Person.ID {
			t.Fatalf("scoped graph = %+v", net)
		}
		for _, n := range net.Nodes {
			if !n.Person.Archived || len(n.Profiles) != 1 || n.Profiles[0] != work.ID {
				t.Fatalf("archive provenance = %+v", n)
			}
		}
		if len(markers.Markers) != 1 || !markers.Markers[0].Archived || markers.Markers[0].City != "Ottawa" {
			t.Fatalf("scoped map = %+v", markers)
		}
		p, places, err := f.g.FocusArchiveMapPerson(f.ctx, markers.Markers[0].ID, scope)
		if err != nil || p == nil || !p.Archived || len(places) != 1 || places[0].Source != "mux_archive" {
			t.Fatalf("archived focus = %+v, %+v, %v", p, places, err)
		}
	}
	db, err := f.g.conn(false)
	if err != nil {
		t.Fatal(err)
	}
	var rows int
	if err := db.QueryRow(`SELECT count(*) FROM g_claim`).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("read modified Graph database: %d, %v", rows, err)
	}
}

func TestArchivedGraphReusesExactPeopleAndDoesNotIncreaseLiveEdge(t *testing.T) {
	f := newFixture(t)
	f.on()
	alice := f.person("Current Alice", "card", "androidcontacts/alice")
	bob := f.person("Current Bob", "card", "androidcontacts/bob")
	archive := []store.CurrentArchiveGraphRecord{
		archiveRecord("graph_entities", 1, `{"id":1,"kind":"identity","key":"androidcontacts/alice","label":"Old Alice"}`),
		archiveRecord("graph_entities", 2, `{"id":2,"kind":"identity","key":"androidcontacts/bob","label":"Old Bob"}`),
		archiveRecord("graph_claims", 1, `{"id":1,"subject":1,"object":2,"predicate":"friend","status":"active"}`),
	}
	applyArchiveGraph(t, f, "b", store.GlobalProfile, archive...)
	applyArchiveGraph(t, f, "c", store.GlobalProfile, archive...)
	projected, err := f.g.NetworkWithProfile(f.ctx, 0, false, store.EverythingProfile)
	if err != nil || len(projected.Nodes) != 2 || len(projected.Links) != 1 ||
		projected.Links[0].A != alice || projected.Links[0].B != bob || !projected.Links[0].Archived {
		t.Fatalf("archive exact match = %+v (%v)", projected, err)
	}
	key := pairOf(alice, bob)
	current := &edge{a: key.a, b: key.b, weight: 9}
	live := &network{persons: map[int64]*Person{}, edges: map[pair]*edge{key: current}, adj: map[int64][]*edge{alice: {current}, bob: {current}}}
	overlay, err := f.g.archiveProjection(f.ctx, store.EverythingProfile, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	result := withArchiveNetwork(live, overlay)
	if len(result.edges) != 1 || result.edges[key] != current || result.edges[key].weight != 9 || len(result.adj[alice]) != 1 {
		t.Fatal("archive duplicated or changed the live relationship")
	}
}

func TestArchivedLocationChoiceResolvesOnlyRetainedExactContact(t *testing.T) {
	f := newFixture(t)
	_, err := f.st.ApplyCurrentArchive(f.ctx, store.GlobalProfile, store.CurrentArchiveImport{
		ID: strings.Repeat("e", 64),
		Contacts: func(yield func(store.CurrentArchiveContact, error) bool) {
			yield(store.CurrentArchiveContact{SourceID: 1, Name: "Alice Fixture", Identities: []store.CurrentArchiveIdentity{
				{SourceID: 1, Network: "linkedin", NativeID: "fixture"},
			}}, nil)
		},
		Graph: func(yield func(store.CurrentArchiveGraphRecord, error) bool) {
			yield(archiveRecord("graph_edits", 1, `{"id":1,"kind":"location","args":"{\"identities\":[\"linkedin/fixture\"],\"key\":\"custom\",\"precision\":\"city\",\"place\":{\"label\":\"Ottawa\",\"lat\":45.42,\"lon\":-75.70}}"}`), nil)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	f.on()
	markers, err := f.g.MapMarkers(f.ctx, MapMarkerQuery{})
	if err != nil || len(markers.Markers) != 1 || markers.Markers[0].Name != "Alice Fixture" ||
		!markers.Markers[0].Archived || markers.Markers[0].City != "Ottawa" {
		t.Fatalf("retained location edit on exact archive contact = %+v, %v", markers, err)
	}
}
