package gphotos

import (
	"context"
	"fmt"
	"testing"
)

func TestMatchLocalCandidateStrength(t *testing.T) {
	strong := LocalImage{ID: "i1", URI: "content://media/images/1", Name: "Sample(1).jpg", Size: 100, Taken: 12000}
	anotherStrong := LocalImage{ID: "i2", URI: "content://media/images/2", Name: "sample.jpg", Size: 100, Taken: 9000}
	timeOnly := LocalImage{ID: "i3", URI: "content://media/images/3", Name: "sample.jpg", Size: 200, Taken: 10000}
	sizeOnly := LocalImage{ID: "i4", URI: "content://media/images/4", Name: "sample.jpg", Size: 100, Taken: 13000}

	for _, tc := range []struct {
		name      string
		images    []LocalImage
		competing bool
		want      LocalImage
	}{
		{name: "time and size outrank time alone", images: []LocalImage{timeOnly, strong}, want: strong},
		{name: "time and size outrank size alone", images: []LocalImage{strong, sizeOnly}, want: strong},
		{name: "two strong candidates", images: []LocalImage{strong, timeOnly, anotherStrong}},
		{name: "size alone versus time alone", images: []LocalImage{sizeOnly, timeOnly}},
		{name: "another Takeout row claims the strong candidate", images: []LocalImage{timeOnly, strong}, competing: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := newStore(t)
			_, err := st.DB.Exec(`INSERT INTO most_gphotos_photo (photo_key, title, taken_ts, size, updated_ts)
				VALUES ('sample', 'sample.jpg', 10000, 100, 1)`)
			if err != nil {
				t.Fatal(err)
			}
			if tc.competing {
				_, err = st.DB.Exec(`INSERT INTO most_gphotos_photo (photo_key, title, taken_ts, size, updated_ts)
					VALUES ('other', 'sample.jpg', 30000, 100, 1)`)
				if err != nil {
					t.Fatal(err)
				}
			}
			wantCount := 0
			if tc.want.ID != "" {
				wantCount = 1
			}
			n, err := MatchLocal(context.Background(), st, tc.images)
			if err != nil || n != wantCount {
				t.Fatalf("matched %d, want %d, error %v", n, wantCount, err)
			}
			var id, uri string
			if err := st.DB.QueryRow(`SELECT local_id, local_uri FROM most_gphotos_photo WHERE photo_key = 'sample'`).Scan(&id, &uri); err != nil {
				t.Fatal(err)
			}
			if id != tc.want.ID || uri != tc.want.URI {
				t.Errorf("saved match (%q, %q), want (%q, %q)", id, uri, tc.want.ID, tc.want.URI)
			}
		})
	}
}

// TestMatchLocalRescanWritesOnlyChanges: a scan runs at every start, and matching the same phone
// media again must not rewrite every saved link (each write holds the shared write lock).
func TestMatchLocalRescanWritesOnlyChanges(t *testing.T) {
	ctx := context.Background()
	st := newStore(t)
	for i := 0; i < 200; i++ {
		if _, err := st.DB.Exec(`INSERT INTO most_gphotos_photo (photo_key, title, taken_ts, size, updated_ts)
			VALUES (?, ?, ?, 100, 1)`, fmt.Sprintf("k%d", i), fmt.Sprintf("IMG_%04d.jpg", i), int64(i)*60000); err != nil {
			t.Fatal(err)
		}
	}
	images := make([]LocalImage, 0, 200)
	for i := 0; i < 200; i++ {
		images = append(images, LocalImage{ID: fmt.Sprintf("i%d", i), URI: fmt.Sprintf("content://media/images/%d", i),
			Name: fmt.Sprintf("IMG_%04d.jpg", i), Size: 100, Taken: int64(i) * 60000})
	}
	if _, err := st.DB.Exec(`CREATE TABLE photo_writes (n INTEGER NOT NULL);
		INSERT INTO photo_writes VALUES (0);
		CREATE TRIGGER count_photo_writes AFTER UPDATE ON most_gphotos_photo BEGIN UPDATE photo_writes SET n = n + 1; END`); err != nil {
		t.Fatal(err)
	}
	writes := func() (n int) {
		if err := st.DB.QueryRow(`SELECT n FROM photo_writes`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	if n, err := MatchLocal(ctx, st, images); err != nil || n != 200 {
		t.Fatalf("first scan matched %d, %v", n, err)
	}
	if w := writes(); w != 200 {
		t.Fatalf("first scan wrote %d links, want 200", w)
	}
	if n, err := MatchLocal(ctx, st, images); err != nil || n != 200 {
		t.Fatalf("rescan matched %d, %v", n, err)
	}
	if w := writes(); w != 200 {
		t.Fatalf("an unchanged rescan wrote %d more links", w-200)
	}

	// One image gone from the phone: only its photo's link is cleared.
	if n, err := MatchLocal(ctx, st, images[1:]); err != nil || n != 199 {
		t.Fatalf("scan without one image matched %d, %v", n, err)
	}
	if w := writes(); w != 201 {
		t.Fatalf("losing one image wrote %d links, want 1", w-200)
	}
	var id, uri string
	if err := st.DB.QueryRow(`SELECT local_id, local_uri FROM most_gphotos_photo WHERE photo_key = 'k0'`).Scan(&id, &uri); err != nil || id != "" || uri != "" {
		t.Fatalf("the gone image's link is (%q, %q), %v", id, uri, err)
	}
}
