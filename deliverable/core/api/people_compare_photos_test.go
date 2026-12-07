package api

import (
	"bytes"
	"encoding/json"
	"slices"
	"testing"

	"most/core/graph"
	"most/core/sources/gphotos"
	"most/core/store"
)

func TestCompareSharedPhotosUsesAllSelectedPeopleAndScopedMap(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := c.ctx
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(gphotos.EnsureAccount(ctx, c.Store))
	ids := map[string]int64{}
	for _, name := range []string{"alice", "bob", "charlie"} {
		id, _, err := c.Store.EnsureIdentity(ctx, gphotos.Network, name, "")
		must(err)
		must(c.Store.SetIdentityName(ctx, id, name+" test"))
		ids[name] = id
	}
	_, err := c.people.Recompute(ctx)
	must(err)
	for name, id := range ids {
		var personID int64
		must(c.Store.DB.QueryRowContext(ctx, "SELECT person_id FROM most_person_identity WHERE identity_id=?", id).Scan(&personID))
		ids[name] = personID
	}
	_, err = c.Store.DB.ExecContext(ctx, `
		INSERT INTO most_gphotos_photo (id,photo_key,title,taken_ts,updated_ts,city,lat1,lon1,local_uri)
			VALUES (1,'exact','Two people',200,500,'Ottawa',45.4,-75.7,'content://fixture/image/1'),
				(2,'crowd','Three people',400,500,'Ottawa',45.4,-75.7,'content://fixture/image/2'),
				(3,'no-point','Two, no location',300,500,'',NULL,NULL,''),
				(4,'different','Different selection',400,500,'Ottawa',45.4,-75.7,'content://fixture/image/4');
		INSERT INTO most_gphotos_tag (photo_id,name_key)
			VALUES (1,'alice'),(1,'bob'),(2,'alice'),(2,'bob'),(2,'charlie'),
				(3,'alice'),(3,'bob'),(4,'alice'),(4,'charlie');
		INSERT INTO most_device_photo (id,media_id,uri,taken_ts,city,lat2,lon2,scanned_ts)
			VALUES (11,'dup','content://fixture/image/1',200,'Ottawa',45.41,-75.71,500),
				(12,'device','content://fixture/image/12',400,'Ottawa',45.4,-75.7,500),
				(13,'suggestion','content://fixture/image/13',600,'Ottawa',45.4,-75.7,500);
		INSERT INTO most_device_photo_person (photo_id,network,native_id,state,decided_ts)
			VALUES (11,'gphotos','alice','accepted',500),(11,'gphotos','bob','accepted',500),
				(12,'gphotos','alice','accepted',500),(12,'gphotos','bob','accepted',500),
				(13,'gphotos','alice','accepted',500),(13,'gphotos','bob','dismissed',500);`)
	must(err)
	profile, err := c.Store.CreateProfile(ctx, "Shared photos fixture", "", "")
	must(err)
	must(c.Store.SetAccountMember(ctx, profile.ID, gphotos.AccountID, true))
	must(c.Store.SetPref(ctx, "", "profile.active", profile.ID))
	// Map/display preferences do not turn off the existing profile gallery.
	must(c.graph.SetSourceOn(ctx, graph.SourceGPhotos, false))
	params := comparePhotosParams{comparePeopleParams: comparePeopleParams{PersonIDs: []int64{ids["alice"], ids["bob"]}, ProfileID: profile.ID}}
	get := func(p comparePhotosParams) comparePhotosResult {
		t.Helper()
		raw := call(t, c, "people.compare_photos", p)
		if bytes.Contains(raw, []byte("charlie test")) && !slices.Contains(p.PersonIDs, ids["charlie"]) {
			t.Fatalf("unselected tag was exposed: %s", raw)
		}
		var out comparePhotosResult
		must(json.Unmarshal(raw, &out))
		return out
	}
	params.Preview = true
	if cover := get(params); !cover.Enabled || cover.Total != 4 || len(cover.Photos) != 1 ||
		cover.Photos[0].ID != 12 || len(cover.Photos[0].People) != 2 {
		t.Fatalf("expected newest pair-only cover and complete count, got %+v", cover)
	}
	params.Preview = false
	params.Limit = 2
	page := get(params)
	if page.Total != 4 || page.NextCursor == "" || len(page.Photos) != 2 || page.Photos[0].ID != 2 || page.Photos[1].ID != 12 {
		t.Fatalf("first page ordering/count wrong: %+v", page)
	}
	params.Cursor = page.NextCursor
	if rest := get(params); rest.Total != 4 || rest.NextCursor != "" || len(rest.Photos) != 2 || rest.Photos[0].ID != 3 || rest.Photos[1].ID != 1 {
		t.Fatalf("missing metadata-only item or duplicate across pages: %+v", rest)
	}
	params.Cursor = ""
	zoom := 4
	params.Zoom, params.South, params.North, params.West, params.East = &zoom, -90, 90, -180, 180
	onMap := get(params)
	if len(onMap.Cells) != 1 || onMap.Cells[0].Count != 3 || onMap.Cells[0].URI == "" || onMap.Cells[0].City != "Ottawa" {
		t.Fatalf("unexpected geotagged map stacks: %+v", onMap)
	}
	params.Zoom = nil
	params.Cells = []string{onMap.Cells[0].Key}
	if stack := get(params); stack.Total != 3 || len(stack.Photos) != 2 || stack.NextCursor == "" {
		t.Fatalf("scoped map stack did not match visible count: %+v", stack)
	}
	params.Cells = nil
	params.PersonIDs = append(params.PersonIDs, ids["charlie"])
	if three := get(params); three.Total != 1 || len(three.Photos) != 1 || three.Photos[0].ID != 2 {
		t.Fatalf("subset incorrectly counted for 3 people: %+v", three)
	}
	must(c.Store.SetAccountMember(ctx, profile.ID, gphotos.AccountID, false))
	if hidden := get(params); hidden.Enabled || hidden.Total != 0 || len(hidden.Photos) != 0 || len(hidden.Cells) != 0 {
		t.Fatalf("photos escaped scope: %+v", hidden)
	}
	params.ProfileID = store.EverythingProfile
	if callErr(c, "people.compare_photos", params) == "" {
		t.Fatal("inactive profile supplied a shared photo")
	}
}
