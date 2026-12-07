package gphotos

import (
	"context"
	"testing"
	"time"

	"most/core/people"
)

// TestDevicePhotos: the phone's photos are indexed with a rounded location and a city; gone ones
// leave; one taken near and close in time to a Google Photos photo of Alice is suggested with its
// reason; Accept links it to her (her photos, the Map's filter), Not right drops it; the Map shows
// phone photos once.
func TestDevicePhotos(t *testing.T) {
	ctx := context.Background()
	st := newStore(t)
	importBytes(t, st, "takeout-dv-001.tgz", tgz(t, library()))
	if _, err := people.NewEngine(st).Recompute(ctx); err != nil {
		t.Fatal(err)
	}
	var alice, bob int64
	for key, id := range map[string]*int64{"alice ford": &alice, "bob roe": &bob} {
		_ = st.DB.QueryRow(`SELECT pi.person_id FROM most_person_identity pi JOIN most_identity i ON i.id = pi.identity_id
			WHERE i.network = 'gphotos' AND i.native_id = ?`, key).Scan(id)
	}
	fresh, _, err := DeviceSync(ctx, st, []string{"i1", "i2", "i3"})
	if err != nil || len(fresh) != 3 {
		t.Fatalf("%v %v", fresh, err)
	}
	now := time.Now()
	n, err := DeviceAdd(ctx, st, []DevicePhoto{
		// An hour after IMG_0001 (Alice and Bob in Vienna), a few hundred metres away.
		{ID: "i1", URI: "content://media/external/images/media/1", Taken: t2019*1000 + 3600*1000, HasGeo: true, Lat: 48.2112, Lon: 16.3681},
		// The same time, in Lisbon.
		{ID: "i2", URI: "content://media/external/images/media/2", Taken: t2019*1000 + 3600*1000, HasGeo: true, Lat: lisbon, Lon: lisbonLon},
		// No place.
		{ID: "i3", URI: "content://media/external/images/media/3", Taken: t2019 * 1000},
	}, now)
	if err != nil || n != 3 {
		t.Fatalf("%d %v", n, err)
	}
	var lat float64
	var city string
	_ = st.DB.QueryRow(`SELECT lat2, city FROM most_device_photo WHERE media_id = 'i1'`).Scan(&lat, &city)
	if lat != 48.21 || city != "Vienna" {
		t.Errorf("i1: %v %q", lat, city)
	}
	// Read without ACCESS_MEDIA_LOCATION: the pictures with no place are read again once it is
	// granted; a video, or a picture read with it, is not.
	if _, _, unread, _ := DeviceStats(ctx, st); unread != 1 {
		t.Errorf("unread %d", unread)
	}
	if need, _ := NeedsLocation(ctx, st, 0); len(need) != 1 || need[0].ID != "i3" {
		t.Errorf("needs location %+v", need)
	}
	if _, err = DeviceAdd(ctx, st, []DevicePhoto{{ID: "i3", URI: "content://media/external/images/media/3", Taken: t2019 * 1000, GeoRead: true}}, now); err != nil {
		t.Fatal(err)
	}
	if need, _ := NeedsLocation(ctx, st, 0); len(need) != 0 {
		t.Errorf("read with permission, still asked: %+v", need)
	}
	if fresh, removed, _ := DeviceSync(ctx, st, []string{"i1", "i2"}); len(fresh) != 0 || removed != 1 {
		t.Errorf("sync again: %v %d", fresh, removed)
	}
	sugg, err := Suggestions(ctx, st, alice, 0, time.UTC)
	if err != nil || len(sugg) != 1 || sugg[0].Photo.URI != "content://media/external/images/media/1" ||
		sugg[0].Reason != "Alice may be in this photo · you were both in Vienna on 4 Jul" {
		t.Fatalf("alice: %+v %v", sugg, err)
	}
	// Alice, Bob and Carol were all photographed in Vienna within the hour.
	if forPhoto, _ := SuggestionsFor(ctx, st, "content://media/external/images/media/1", time.UTC); len(forPhoto) != 3 {
		t.Errorf("for the photo: %+v", forPhoto)
	}
	// The Map shows the phone's photos with a place, once.
	all, total, _ := MapPhotos(ctx, st, 0, 0, 0)
	if total != 5 || len(all) != 5 {
		t.Errorf("map %d %+v", total, all)
	}
	if err = Decide(ctx, st, "content://media/external/images/media/1", alice, true, now); err != nil {
		t.Fatal(err)
	}
	if err = Decide(ctx, st, "content://media/external/images/media/1", bob, false, now); err != nil {
		t.Fatal(err)
	}
	if s, _ := Suggestions(ctx, st, alice, 0, time.UTC); len(s) != 0 {
		t.Errorf("accepted, still suggested: %+v", s)
	}
	if s, _ := Suggestions(ctx, st, bob, 0, time.UTC); len(s) != 0 {
		t.Errorf("dismissed, still suggested: %+v", s)
	}
	list, total, _ := PersonPhotos(ctx, st, alice, 0)
	found := false
	for _, p := range list {
		found = found || p.URI == "content://media/external/images/media/1"
	}
	if total != 4 || !found {
		t.Errorf("alice's photos %d %+v", total, list)
	}
	if mine, total, _ := MapPhotos(ctx, st, alice, 0, 0); total != 4 || len(mine) != 4 {
		t.Errorf("alice's map photos %d", total)
	}
}
