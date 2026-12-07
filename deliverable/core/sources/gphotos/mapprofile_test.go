package gphotos

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"testing"
	"time"

	"most/core/store"
)

// fillMapPhotos writes a library of the size the Map's Photos layer meets on a real phone:
// gphotos Google Photos photos (a third of them also on the phone) and device phone photos, spread
// over a few fictional cities, each Google Photos photo tagged with one or two of 40 names.
func fillMapPhotos(t testing.TB, st *store.Store, gphotos, device int) {
	t.Helper()
	ctx := context.Background()
	r := rand.New(rand.NewSource(1))
	cities := []struct {
		name     string
		lat, lon float64
	}{{"Vienna", 48.21, 16.37}, {"Lisbon", 38.72, -9.14}, {"Toronto", 43.65, -79.38}, {"Bratislava", 48.15, 17.11}, {"Tokyo", 35.68, 139.69}}
	tx, err := st.DB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UnixMilli()
	for i := 0; i < gphotos; i++ {
		c := cities[r.Intn(len(cities))]
		lat := float64(int((c.lat+r.Float64()*0.6-0.3)*10)) / 10
		lon := float64(int((c.lon+r.Float64()*0.6-0.3)*10)) / 10
		local := ""
		if i%3 == 0 {
			local = fmt.Sprintf("content://media/external/images/media/%d", i)
		}
		res, err := tx.Exec(`INSERT INTO most_gphotos_photo (photo_key, title, taken_ts, city, lat1, lon1, local_uri, updated_ts)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, fmt.Sprintf("k%d", i), fmt.Sprintf("IMG_%05d.jpg", i), now-int64(i)*3600_000, c.name, lat, lon, local, now)
		if err != nil {
			t.Fatal(err)
		}
		id, _ := res.LastInsertId()
		for k := 0; k < 1+i%2; k++ {
			if _, err = tx.Exec(`INSERT OR IGNORE INTO most_gphotos_tag (photo_id, name_key) VALUES (?, ?)`, id, fmt.Sprintf("person %d", (i+k*7)%40)); err != nil {
				t.Fatal(err)
			}
		}
	}
	for i := 0; i < device; i++ {
		c := cities[r.Intn(len(cities))]
		lat := float64(int((c.lat+r.Float64()*0.6-0.3)*100)) / 100
		lon := float64(int((c.lon+r.Float64()*0.6-0.3)*100)) / 100
		// Every third Google Photos photo is one of these.
		uri := fmt.Sprintf("content://media/external/images/media/%d", i*3)
		if _, err = tx.Exec(`INSERT INTO most_device_photo (media_id, uri, taken_ts, city, lat2, lon2, scanned_ts) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			fmt.Sprintf("m%d", i), uri, now-int64(i)*1800_000, c.name, lat, lon, now); err != nil {
			t.Fatal(err)
		}
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

// TestMapPhotosProfile times the Map's Photos layer on a copy-sized library: 20,000 Google Photos
// photos and 13,000 phone photos. It runs only with MOST_PROFILE=1 (go test -run MapPhotosProfile -v).
func TestMapPhotosProfile(t *testing.T) {
	if os.Getenv("MOST_PROFILE") == "" {
		t.Skip("set MOST_PROFILE=1 to time the Map's photos")
	}
	ctx := context.Background()
	st := newStore(t)
	fillMapPhotos(t, st, 20000, 13000)
	timeIt := func(name string, f func() any) {
		start := time.Now()
		v := f()
		took := time.Since(start)
		b, _ := json.Marshal(v)
		jsonStart := time.Now()
		_, _ = json.Marshal(v)
		t.Logf("%-40s %8.1f ms query, %6.1f ms JSON, %8d bytes", name, float64(took.Microseconds())/1000,
			float64(time.Since(jsonStart).Microseconds())/1000, len(b))
	}
	timeIt("all photos (gphotos.map_photos, 5000)", func() any {
		list, total, err := MapPhotos(ctx, st, 0, 0, 5000)
		if err != nil {
			t.Fatal(err)
		}
		return map[string]any{"photos": list, "total": total}
	})
	// The cells: a cold first request (the whole world at that zoom, then cached), then a pan.
	for _, v := range []struct {
		name string
		q    MapQuery
	}{
		{"cells, world, zoom 2 (cold)", MapQuery{Zoom: 2, South: -85, West: -180, North: 85, East: 180}},
		{"cells, world, zoom 2 (cached)", MapQuery{Zoom: 2, South: -85, West: -180, North: 85, East: 180}},
		{"cells, Vienna, zoom 11 (cold)", MapQuery{Zoom: 11, South: 47.9, West: 16.0, North: 48.5, East: 16.8}},
		{"cells, Vienna, zoom 11 (pan, cached)", MapQuery{Zoom: 11, South: 47.8, West: 16.1, North: 48.4, East: 16.9}},
		{"cells, Vienna, zoom 16 (cold)", MapQuery{Zoom: 16, South: 48.19, West: 16.35, North: 48.23, East: 16.41}},
		{"cells, one person, zoom 4 (cold)", MapQuery{PersonID: 1, Zoom: 4, South: 30, West: -20, North: 60, East: 40}},
	} {
		timeIt(v.name, func() any {
			cells, err := MapCells(ctx, st, v.q)
			if err != nil {
				t.Fatal(err)
			}
			return map[string]any{"cells": cells}
		})
	}
	timeIt("one cell's photos (sheet)", func() any {
		cells, _ := MapCells(ctx, st, MapQuery{Zoom: 11, South: 47.9, West: 16.0, North: 48.5, East: 16.8})
		list, total, err := MapPhotosIn(ctx, st, 0, 0, cells[0].Key, 200)
		if err != nil {
			t.Fatal(err)
		}
		return map[string]any{"photos": list, "total": total}
	})
}
