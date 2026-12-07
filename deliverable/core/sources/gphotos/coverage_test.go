package gphotos

import (
	"context"
	"testing"
	"time"
)

func TestScopedMediaScan(t *testing.T) {
	for _, tc := range []struct {
		name   string
		scan   ScanCoverage
		remove int
		fresh  int
	}{
		{"image only", ScanCoverage{"complete", "unavailable"}, 1, 1},
		{"video only", ScanCoverage{"unavailable", "complete"}, 1, 1},
		{"selected", ScanCoverage{"selected", "selected"}, 0, 2},
		{"video query failure", ScanCoverage{"complete", "failed"}, 1, 1},
		{"both failed", ScanCoverage{"failed", "failed"}, 0, 0},
		{"full grant and rescan", ScanCoverage{"complete", "complete"}, 2, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			st := newStore(t)
			old := []DevicePhoto{{ID: "i1", URI: "content://media/images/1"}, {ID: "v1", URI: "content://media/video/1"}}
			if _, err := DeviceAdd(ctx, st, old, time.Now()); err != nil {
				t.Fatal(err)
			}
			_, err := st.DB.Exec(`INSERT INTO most_gphotos_photo (photo_key, title, taken_ts, size, local_id, local_uri, updated_ts)
				VALUES ('a', 'alice.jpg', 1000, 10, 'i1', 'old-image', 1),
				       ('b', 'bob.mp4', 1000, 10, 'v1', 'old-video', 1),
				       ('c', 'new.jpg', 1000, 10, '', '', 1),
				       ('d', 'new.mp4', 1000, 10, '', '', 1)`)
			if err != nil {
				t.Fatal(err)
			}
			fresh, removed, err := DeviceSync(ctx, st, []string{"i2", "v2"}, &tc.scan)
			if err != nil || removed != tc.remove || len(fresh) != tc.fresh {
				t.Fatalf("fresh %v, removed %d, error %v", fresh, removed, err)
			}
			n, err := MatchLocal(ctx, st, []LocalImage{
				{ID: "i2", URI: "new-image", Name: "new.jpg", Size: 10},
				{ID: "v2", URI: "new-video", Name: "new.mp4", Size: 10},
			}, &tc.scan)
			if err != nil || n != tc.fresh {
				t.Fatalf("new matches %d, error %v", n, err)
			}
			for key, id := range map[string]string{"a": "i1", "b": "v1"} {
				var got string
				if err := st.DB.QueryRow(`SELECT local_id FROM most_gphotos_photo WHERE photo_key = ?`, key).Scan(&got); err != nil {
					t.Fatal(err)
				}
				want := id
				if tc.scan.complete(id) {
					want = ""
				}
				if got != want {
					t.Errorf("saved match %q, want %q", got, want)
				}
			}
		})
	}
}

func TestSelectedScanPreservesLinkAndReservation(t *testing.T) {
	ctx := context.Background()
	st := newStore(t)
	_, err := st.DB.Exec(`INSERT INTO most_gphotos_photo (photo_key, title, taken_ts, size, local_id, local_uri, updated_ts)
		VALUES ('saved', 'old.jpg', 1000, 10, 'i1', 'saved-uri', 1),
		       ('other', 'new.jpg', 1000, 10, '', '', 1)`)
	if err != nil {
		t.Fatal(err)
	}
	n, err := MatchLocal(ctx, st, []LocalImage{
		{ID: "i1", URI: "seen-uri", Name: "new.jpg", Size: 10},
		{ID: "v2", URI: "other-uri", Name: "old.jpg", Size: 10},
	}, &ScanCoverage{Images: "selected", Videos: "complete"})
	if err != nil || n != 0 {
		t.Fatalf("new matches %d, error %v", n, err)
	}
	var uri string
	if err := st.DB.QueryRow(`SELECT local_uri FROM most_gphotos_photo WHERE photo_key = 'saved'`).Scan(&uri); err != nil || uri != "saved-uri" {
		t.Fatalf("saved URI %q, error %v", uri, err)
	}
}
