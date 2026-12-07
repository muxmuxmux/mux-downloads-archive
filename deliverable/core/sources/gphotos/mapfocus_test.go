package gphotos

import (
	"context"
	"math"
	"testing"

	"most/core/people"
)

func TestMapFocusPhotosUsesOnlyLinkedMediaAndWrappedBounds(t *testing.T) {
	ctx := context.Background()
	st := newStore(t)
	alice, _, err := st.EnsureIdentity(ctx, "gphotos", "alice example", "")
	if err != nil {
		t.Fatal(err)
	}
	alias, _, err := st.EnsureIdentity(ctx, "gphotos", "alice alias", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO most_gphotos_photo (id, photo_key, title, taken_ts, lat1, lon1, updated_ts, local_uri) VALUES
			(1,'g1','Fiji',100,-17.7,178.1,1,''),
			(2,'g2','Auckland',200,-36.9,174.8,1,'content://media/2'),
			(3,'g3','Elsewhere',250,46,15,1,'content://media/3'),
			(4,'g4','No location',300,NULL,NULL,1,''),
			(5,'g5','Other photo label',350,-19,179,1,'')`,
		`INSERT INTO most_gphotos_tag (photo_id, name_key) VALUES
			(1,'alice example'),(2,'alice example'),(4,'alice example'),(5,'alice alias')`,
		`INSERT INTO most_device_photo (id, media_id, uri, taken_ts, lat2, lon2, scanned_ts) VALUES
			(1,'1','content://media/2',200,-36.89,174.81,1),
			(2,'2','content://media/3',250,-13.81,-171.81,1),
			(3,'3','content://media/4',500,47,15,1)`,
		`INSERT INTO most_device_photo_person (photo_id, network, native_id, state, decided_ts) VALUES
			(1,'gphotos','alice example','accepted',1),
			(2,'gphotos','alice example','accepted',1),
			(3,'gphotos','alice example','dismissed',1)`,
	} {
		if _, err := st.DB.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	engine := people.NewEngine(st)
	if _, err := engine.Recompute(ctx); err != nil {
		t.Fatal(err)
	}
	var personID int64
	if err := st.DB.QueryRowContext(ctx, "SELECT person_id FROM most_person_identity WHERE identity_id = ?", alice).Scan(&personID); err != nil {
		t.Fatal(err)
	}
	focus, err := MapFocusPhotos(ctx, st, personID, 2)
	if err != nil || focus.PhotoTotal != 3 || len(focus.Photos) != 2 || focus.Bounds == nil ||
		math.Abs(focus.Bounds.West-174.8) > 1e-9 || math.Abs(focus.Bounds.East+171.81) > 1e-9 ||
		focus.Bounds.South != -36.9 || focus.Bounds.North != -13.81 {
		t.Fatalf("bounded previews with full linked wrapped bounds: %+v %v", focus, err)
	}
	d, g := focus.Photos[0], focus.Photos[1]
	if d.URI != "content://media/3" || d.Source != devicePhotoSource || d.Taken != 250 ||
		d.CoordinatePrecision != "hundredth_degree" || g.ID != 2 || g.Source != takeoutPhotoSource ||
		g.CoordinatePrecision != "tenth_degree" || !d.Approximate || !g.Approximate {
		t.Fatalf("model viewer/source refs and approximation: %+v", focus.Photos)
	}
	more, err := MapFocusPhotos(ctx, st, personID, 10)
	if err != nil || len(more.Photos) != 3 || more.Photos[2].ID != 1 || more.Photos[2].URI != "" {
		t.Fatalf("unmatched linked photo should still be available as details: %+v %v", more, err)
	}
	viewport := MapQuery{PersonID: personID, Zoom: 4, South: -80, North: 80, West: 170, East: -165}
	cells, err := MapCells(ctx, st, viewport)
	if err != nil {
		t.Fatal(err)
	}
	var count int
	for _, cell := range cells {
		photos, total, err := MapPhotosIn(ctx, st, personID, 0, cell.Key, 20)
		if err != nil || total != cell.Count || len(photos) != total {
			t.Fatalf("viewport cell and tapped photos disagree: %v %d %d", err, len(photos), total)
		}
		count += cell.Count
	}
	if count != focus.PhotoTotal {
		t.Fatalf("zoomed viewport and focus bounds disagree: %d, %d", count, focus.PhotoTotal)
	}
	if id, _, err := engine.Merge(ctx, []int64{personID}, []int64{alias}); err != nil || id != personID {
		t.Fatalf("merge photo alias: %d %v", id, err)
	}
	cells, err = MapCells(ctx, st, viewport)
	count = 0
	for _, cell := range cells {
		count += cell.Count
	}
	if err != nil || count != 4 {
		t.Fatalf("viewport retained the cached identity set after a merge: %d %v", count, err)
	}
}
