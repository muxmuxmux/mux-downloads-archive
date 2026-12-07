package gphotos

import (
	"context"
	"testing"

	"most/core/people"
)

// TestPhotoPeople: every Google Photos person with their counts, dates and top place, in each order.
func TestPhotoPeople(t *testing.T) {
	ctx := context.Background()
	st := newStore(t)
	importBytes(t, st, "takeout-pl-001.tgz", tgz(t, library()))
	if _, err := people.NewEngine(st).Recompute(ctx); err != nil {
		t.Fatal(err)
	}
	list, err := PhotoPeople(ctx, st, "")
	if err != nil || len(list) != 3 || list[0].Name != "Alice Ford" || list[0].Photos != 3 || list[0].TopPlace != "Vienna" {
		t.Fatalf("%+v %v", list, err)
	}
	if list[0].First != t2019*1000 || list[0].Last != t2026*1000 {
		t.Errorf("dates %+v", list[0])
	}
	if byName, _ := PhotoPeople(ctx, st, "name"); byName[0].Name != "Alice Ford" || byName[2].Name != "Carol Diaz" {
		t.Errorf("by name %+v", byName)
	}
	if recent, _ := PhotoPeople(ctx, st, "recent"); recent[0].Name != "Alice Ford" {
		t.Errorf("recent %+v", recent)
	}
}
