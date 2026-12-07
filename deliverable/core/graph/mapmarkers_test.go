package graph

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"testing"
	"time"
)

func TestMapMarkerPagesPrioritizeViewportAndRestartOnGenerationChange(t *testing.T) {
	f := newFixture(t)
	first := f.person("Alice Example", "card", "androidcontacts/device/a")
	second := f.person("Bob Example", "card", "androidcontacts/device/b")
	f.on()
	f.ingest(
		ContactCard{NativeID: "device/a", Addresses: []CardAddress{{City: "Lisbon", Country: "Portugal"}}},
		ContactCard{NativeID: "device/b", Addresses: []CardAddress{{City: "Ottawa", Country: "Canada"}}},
	)
	bounds := &MapMarkerBounds{South: 44, North: 46, West: -77, East: -74}
	preview, err := f.g.MapMarkers(f.ctx, MapMarkerQuery{Bounds: bounds, Limit: 1})
	if err != nil || len(preview.Markers) != 1 || preview.Markers[0].ID != second || preview.Next == nil || *preview.Next != 0 {
		t.Fatalf("viewport preview: %+v, %v", preview, err)
	}
	one, err := f.g.MapMarkers(f.ctx, MapMarkerQuery{Revision: preview.Revision, Limit: 1})
	if err != nil || len(one.Markers) != 1 || one.Markers[0].ID != first || one.Next == nil || *one.Next != 1 {
		t.Fatalf("first traversal page: %+v, %v", one, err)
	}
	two, err := f.g.MapMarkers(f.ctx, MapMarkerQuery{Revision: preview.Revision, Offset: *one.Next, Limit: 1})
	if err != nil || len(two.Markers) != 1 || two.Markers[0].ID != second || two.Next != nil {
		t.Fatalf("last traversal page: %+v, %v", two, err)
	}
	if err = f.g.HidePerson(f.ctx, second); err != nil {
		t.Fatal(err)
	}
	stale, err := f.g.MapMarkers(f.ctx, MapMarkerQuery{Revision: preview.Revision, Limit: 1})
	if err != nil || !stale.Restart || len(stale.Markers) != 0 {
		t.Fatalf("obsolete page should restart without sending markers: %+v, %v", stale, err)
	}
	fresh, err := f.g.MapMarkers(f.ctx, MapMarkerQuery{Limit: 2})
	if err != nil || len(fresh.Markers) != 1 || fresh.Markers[0].ID != first {
		t.Fatalf("fresh page must omit the hidden person: %+v, %v", fresh, err)
	}
}

func TestMapMarkerReadRetriesFailedSourceWhileExistingPagesStayConsistent(t *testing.T) {
	f := newFixture(t)
	first := f.person("Alice Example", "card", "androidcontacts/device/a")
	second := f.person("Bob Example", "card", "androidcontacts/device/b")
	third := f.person("Carol Example", "engaged", "whatsapp/carol")
	f.on()
	f.ingest(
		ContactCard{NativeID: "device/a", Addresses: []CardAddress{{City: "Lisbon", Country: "Portugal"}}},
		ContactCard{NativeID: "device/b", Addresses: []CardAddress{{City: "Ottawa", Country: "Canada"}}},
	)
	priorSources := locationSources
	t.Cleanup(func() { locationSources = priorSources })
	failing := true
	RegisterLocationSource(LocationSource{Kind: "test-location", Candidates: func(_ context.Context, _ *Graph, _ *LocationInput) ([]LocationCandidate, error) {
		if failing {
			return nil, errors.New("synthetic location read failure")
		}
		c := cand(LocProfile, SourceProfilePlaces, "Vienna, Austria", 0.7)
		c.PersonID = third
		return []LocationCandidate{c}, nil
	}})
	one, err := f.g.MapMarkers(f.ctx, MapMarkerQuery{Limit: 1})
	if err != nil || len(one.Markers) != 1 || one.Markers[0].ID != first || one.Next == nil {
		t.Fatalf("first partial page: %+v, %v", one, err)
	}
	failing = false
	two, err := f.g.MapMarkers(f.ctx, MapMarkerQuery{Revision: one.Revision, Offset: *one.Next, Limit: 1})
	if err != nil || two.Restart || len(two.Markers) != 1 || two.Markers[0].ID != second || two.Next != nil {
		t.Fatalf("partial pages should finish against one result: %+v, %v", two, err)
	}
	next, err := f.g.MapMarkers(f.ctx, MapMarkerQuery{Limit: 10})
	if err != nil || next.Revision == one.Revision || len(next.Markers) != 3 || next.Markers[2].ID != third {
		t.Fatalf("a new read should retry the recovered source: %+v, %v", next, err)
	}
}

func TestMapMarkerViewportWrapAndExactPoint(t *testing.T) {
	bounds := MapMarkerBounds{South: -10, North: 10, West: 170, East: -170}
	marker := MapMarker{Lat: 1, Lon: -175, Exact: true, ExactLat: 2, ExactLon: 1}
	if !bounds.contains(marker) {
		t.Fatal("coarse point should be inside the wrapped viewport")
	}
	bounds.Exact = true
	if bounds.contains(marker) {
		t.Fatal("prioritization at street zoom should use the eligible exact point")
	}
}

func TestMapReadsDuringVisibilityChange(t *testing.T) {
	for _, read := range []string{"overview", "people search", "marker pages"} {
		t.Run(read, func(t *testing.T) {
			f := newFixture(t)
			shown := f.person("Alice Example", "card", "androidcontacts/device/a")
			hidden := f.person("Bob Example", "card", "androidcontacts/device/b")
			f.ingest(
				ContactCard{NativeID: "device/a", Addresses: []CardAddress{{City: "Lisbon", Country: "Portugal"}}},
				ContactCard{NativeID: "device/b", Addresses: []CardAddress{{City: "Ottawa", Country: "Canada"}}},
			)
			if _, err := f.g.Map(f.ctx); err != nil {
				t.Fatal(err)
			}
			changed := false
			f.g.Now = func() time.Time {
				if !changed {
					changed = true
					// The projection has captured its generation before reading discovery.
					if err := f.g.HidePerson(f.ctx, hidden); err != nil {
						t.Fatal(err)
					}
				}
				return f.now
			}
			var people map[string]MapPerson
			switch read {
			case "overview":
				res, err := f.g.Map(f.ctx)
				if err != nil {
					t.Fatal(err)
				}
				people = res.People
			case "people search":
				var err error
				people, err = f.g.MapPeople(f.ctx)
				if err != nil {
					t.Fatal(err)
				}
			case "marker pages":
				page, err := f.g.MapMarkers(f.ctx, MapMarkerQuery{})
				if err != nil || !changed || !page.Restart || len(page.Markers) != 0 {
					t.Fatalf("marker page must restart without stale data: %+v, %v", page, err)
				}
				return
			}
			if !changed || len(people) != 1 || people[strconv.FormatInt(shown, 10)].ID != shown {
				t.Fatalf("expected only the person still visible: %+v", people)
			}
		})
	}
}

func TestMapMarkerColdViewportPrecedesFullResolution(t *testing.T) {
	f := newFixture(t)
	for i := range openingMapScope {
		f.person("Unplaced Example", "card", fmt.Sprintf("androidcontacts/device/unplaced-%d", i))
	}
	a := f.person("Alice Example", "card", "androidcontacts/device/a")
	b := f.person("Bob Example", "card", "androidcontacts/device/b")
	hidden := f.person("Hidden Example", "card", "androidcontacts/device/c")
	f.on()
	f.ingest(
		ContactCard{NativeID: "device/a", Addresses: []CardAddress{{City: "Lisbon", Country: "Portugal"}}},
		ContactCard{NativeID: "device/b", Addresses: []CardAddress{{City: "Ottawa", Country: "Canada"}}},
		ContactCard{NativeID: "device/c", Addresses: []CardAddress{{City: "Ottawa", Country: "Canada"}}},
	)
	if err := f.g.HidePerson(f.ctx, hidden); err != nil {
		t.Fatal(err)
	}
	bounds := &MapMarkerBounds{South: 44, North: 46, West: -77, East: -74}
	preview, err := f.g.MapMarkers(f.ctx, MapMarkerQuery{Bounds: bounds})
	if err != nil || preview.Next == nil || *preview.Next != 0 || len(preview.Markers) != 1 || preview.Markers[0].ID != b {
		t.Fatalf("viewport preview: %+v, %v", preview, err)
	}
	if !f.g.mapC.res.opening {
		t.Fatal("opening page blocked on the full traversal")
	}
	full, err := f.g.MapMarkers(f.ctx, MapMarkerQuery{Revision: preview.Revision, Offset: *preview.Next})
	if err != nil || full.Restart || full.Next != nil || len(full.Markers) != 2 || full.Markers[0].ID != a || full.Markers[1] != preview.Markers[0] {
		t.Fatalf("full traversal: %+v, %v", full, err)
	}
	if err := f.g.SetState(f.ctx, StatePaused); err != nil {
		t.Fatal(err)
	}
	paused, err := f.g.MapMarkers(f.ctx, MapMarkerQuery{Bounds: bounds})
	if err != nil || paused.State != StatePaused || len(paused.Markers) != 0 {
		t.Fatalf("paused map: %+v, %v", paused, err)
	}
}
