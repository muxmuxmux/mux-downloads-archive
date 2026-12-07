package gphotos

import (
	"context"
	"testing"

	"most/core/people"
)

// TestPersonPhotos: a person's photos newest first, with the phone's URI when matched and only the
// date and city when not; and the photos two people share.
func TestPersonPhotos(t *testing.T) {
	ctx := context.Background()
	st := newStore(t)
	importBytes(t, st, "takeout-pp-001.tgz", tgz(t, library()))
	if _, err := MatchLocal(ctx, st, []LocalImage{{ID: "1", URI: "content://media/1", Name: "IMG_0001.jpg", Size: 3000, Taken: t2019 * 1000}}); err != nil {
		t.Fatal(err)
	}
	if _, err := people.NewEngine(st).Recompute(ctx); err != nil {
		t.Fatal(err)
	}
	person := func(key string) int64 {
		var id int64
		_ = st.DB.QueryRow(`SELECT pi.person_id FROM most_person_identity pi JOIN most_identity i ON i.id = pi.identity_id
			WHERE i.network = 'gphotos' AND i.native_id = ?`, key).Scan(&id)
		return id
	}
	alice, bob := person("alice ford"), person("bob roe")
	list, total, err := PersonPhotos(ctx, st, alice, 2)
	if err != nil || total != 3 || len(list) != 2 || list[0].City != "Lisbon" || list[0].URI != "" {
		t.Fatalf("alice: %+v %d %v", list, total, err)
	}
	shared, total, err := SharedPhotos(ctx, st, alice, bob, 0)
	if err != nil || total != 2 || len(shared) != 2 || shared[1].URI != "content://media/1" || shared[0].Taken <= shared[1].Taken {
		t.Errorf("shared: %+v %d %v", shared, total, err)
	}
	// One place's photos, and the Map's: only photos with a place, coarse points, one person's or all.
	if list, total, _ = PersonPhotos(ctx, st, alice, 0, "Lisbon"); total != 1 || list[0].City != "Lisbon" {
		t.Errorf("lisbon %+v", list)
	}
	all, total, err := MapPhotos(ctx, st, 0, 0, 0)
	if err != nil || total != 3 || all[0].Lat != 38.7 || all[0].Lon != -9.1 {
		t.Errorf("map %+v %d %v", all, total, err)
	}
	if _, total, _ = MapPhotos(ctx, st, bob, 0, 0); total != 2 {
		t.Errorf("bob's map photos %d", total)
	}
	if _, total, _ = MapPhotos(ctx, st, 0, t2026*1000, 0); total != 1 {
		t.Errorf("since 2026: %d", total)
	}
	// Everyone tagged, as persons, for the viewer.
	if len(shared[1].People) != 2 || shared[1].People[0].Name != "Alice Ford" || shared[1].People[1].Name != "Bob Roe" {
		t.Errorf("people %+v", shared[1].People)
	}
}
