package api

import (
	"encoding/json"
	"testing"

	"most/core/sources/gphotos"
)

func TestMapPeopleSearchFindsPhotoOnlyPersonByLinkedAlias(t *testing.T) {
	c, _ := newBareCore(t)
	add := func(network, native, name string) int64 {
		t.Helper()
		id, _, err := c.Store.EnsureIdentity(c.ctx, network, native, "")
		if err != nil {
			t.Fatal(err)
		}
		if err = c.Store.SetIdentityName(c.ctx, id, name); err != nil {
			t.Fatal(err)
		}
		return id
	}
	gphoto := add("gphotos", "alice example", "Alice Example")
	alias := add("github", "fictional-handle", "Unusual Alias")
	personID, _, err := c.people.Merge(c.ctx, nil, []int64{gphoto, alias})
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO most_gphotos_photo (id, photo_key, title, taken_ts, lat1, lon1, updated_ts)
			VALUES (1,'fixture','Example trip',100,40.0,-15.0,100)`,
		`INSERT INTO most_gphotos_tag (photo_id, name_key) VALUES (1,'alice example')`,
	} {
		if _, err = c.Store.DB.ExecContext(c.ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	search := func() []mapPersonMatch {
		t.Helper()
		var result struct {
			People []mapPersonMatch `json:"people"`
		}
		err := json.Unmarshal(call(t, c, "graph.map.search_people", map[string]any{"query": "Unusual Alias"}), &result)
		if err != nil {
			t.Fatal(err)
		}
		return result.People
	}
	if matches := search(); len(matches) != 1 || matches[0].PersonID != personID || matches[0].Place != "" ||
		!matches[0].Photo || matches[0].Lat != 40.0 || matches[0].Lon != -15.0 {
		t.Fatalf("a photo-only alias should resolve to the canonical person: %+v", matches)
	}
	var focus mapFocusResult
	if err = json.Unmarshal(call(t, c, "graph.map.person", map[string]any{"person_id": personID, "photo_limit": 1}), &focus); err != nil {
		t.Fatal(err)
	}
	if len(focus.Places) != 0 || focus.PhotoTotal != 1 || len(focus.Photos) != 1 || focus.Photos[0].ID != 1 {
		t.Fatalf("missing photo-only map projection: %+v", focus)
	}
	if err = c.graph.HidePerson(c.ctx, personID); err != nil {
		t.Fatal(err)
	}
	if matches := search(); len(matches) != 0 {
		t.Fatalf("hidden identities still map-searchable: %+v", matches)
	}
}

func TestMapPlacePhotosUsesOnlyTheContactsContributingCityGroup(t *testing.T) {
	c, _ := newBareCore(t)
	identity, _, err := c.Store.EnsureIdentity(c.ctx, "gphotos", "alice example", "")
	if err != nil {
		t.Fatal(err)
	}
	alias, _, err := c.Store.EnsureIdentity(c.ctx, "github", "fictional-place-photo-alias", "")
	if err != nil {
		t.Fatal(err)
	}
	personID, _, err := c.people.Merge(c.ctx, nil, []int64{identity, alias})
	if err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{
		`INSERT INTO most_gphotos_photo (id, photo_key, title, taken_ts, city, updated_ts, local_uri)
          VALUES (1, 'fixture-1', 'Example one', 100, 'Ottawa', 100, 'fixture/one'),
                 (2, 'fixture-2', 'Example two', 200, 'Toronto', 200, 'fixture/two'),
                 (3, 'fixture-3', 'Example three', 300, 'Ottawa', 300, 'fixture/three'),
                 (4, 'fixture-4', 'Example four', 400, 'ottawa', 400, 'fixture/four'),
                 (5, 'fixture-5', 'Example five', 500, 'Ottawa', 500, '')`,
		`INSERT INTO most_gphotos_tag (photo_id, name_key)
          VALUES (1, 'alice example'), (2, 'alice example'), (3, 'bob example'), (4, 'alice example'), (5, 'alice example')`,
	} {
		if _, err = c.Store.DB.ExecContext(c.ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	if err = c.graph.SetPhotoHome(c.ctx, personID, "Ottawa", true); err != nil {
		t.Fatal(err)
	}
	_, places, err := c.graph.FocusMapPerson(c.ctx, personID)
	if err != nil || len(places) != 1 || !places[0].HasPhotoEvidence {
		t.Fatalf("expected scoped photo provenance: %+v %v", places, err)
	}
	placeID := places[0].ID
	var result struct {
		Photos []gphotos.PersonPhoto `json:"photos"`
	}
	if err = json.Unmarshal(call(t, c, "graph.map.place_photos", map[string]any{"person_id": personID, "place_id": placeID}), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Photos) != 1 || result.Photos[0].ID != 1 {
		t.Fatalf("expected only photo 1, got %+v", result.Photos)
	}
	if _, err = c.Store.DB.ExecContext(c.ctx, `DELETE FROM most_gphotos_tag WHERE photo_id = 1`); err != nil {
		t.Fatal(err)
	}
	photos, err := c.mapPlacePhotos(personID, placeID)
	if err != nil || len(photos) != 0 {
		t.Fatalf("removed evidence must not be replaced by unrelated photos: %+v %v", photos, err)
	}
}
