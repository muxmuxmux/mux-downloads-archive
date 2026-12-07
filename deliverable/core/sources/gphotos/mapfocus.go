package gphotos

import (
	"context"
	"encoding/json"
	"sort"
	"strings"

	"most/core/store"
)

// FocusPhoto keeps the media viewer's original photo reference and describes the stored point.
type FocusPhoto struct {
	PersonPhoto
	CoordinatePrecision string `json:"coordinate_precision"`
	Approximate         bool   `json:"approximate"`
}

type FocusPhotoBounds struct {
	South float64 `json:"south"`
	West  float64 `json:"west"`
	North float64 `json:"north"`
	East  float64 `json:"east"`
}

type FocusPhotos struct {
	Photos     []FocusPhoto      `json:"photos"`
	PhotoTotal int               `json:"photo_total"`
	Bounds     *FocusPhotoBounds `json:"photo_bounds,omitempty"`
}

// MapFocusPhotos returns a bounded preview. The remaining photos affect the bounds and can be
// opened through the viewport's ordinary map cells.
func MapFocusPhotos(ctx context.Context, st *store.Store, personID int64, limit int) (*FocusPhotos, error) {
	out := &FocusPhotos{Photos: []FocusPhoto{}}
	if personID <= 0 {
		return out, nil
	}
	points, args := mapPointsQuery(personID, 0)
	b := &FocusPhotoBounds{}
	err := st.DB.QueryRowContext(ctx, `WITH points AS (`+points+`), lons AS (
		SELECT DISTINCT CASE WHEN lon = 180 THEN -180 ELSE lon END AS lon FROM points
	), gaps AS (
		SELECT lon, COALESCE(LEAD(lon) OVER (ORDER BY lon), MIN(lon) OVER () + 360) AS next FROM lons
	), bounds AS (
		SELECT lon AS east, CASE WHEN next >= 180 THEN next - 360 ELSE next END AS west
		FROM gaps ORDER BY next - lon DESC, lon DESC LIMIT 1
	)
	SELECT COUNT(*), COALESCE(MIN(lat), 0), COALESCE(MAX(lat), 0),
		COALESCE((SELECT west FROM bounds), 0), COALESCE((SELECT east FROM bounds), 0) FROM points`, args...).
		Scan(&out.PhotoTotal, &b.South, &b.North, &b.West, &b.East)
	if err != nil {
		return nil, err
	}
	if out.PhotoTotal == 0 {
		return out, nil
	}
	out.Bounds = b
	if limit <= 0 {
		return out, nil
	}
	where, args := googleMapFilter(personID, 0)
	photos, _, err := photosWhere(ctx, st, where, args, limit)
	if err != nil {
		return nil, err
	}
	device, err := deviceMapPhotos(ctx, st, personID, 0, limit)
	if err != nil {
		return nil, err
	}
	photos = append(photos, device...)
	sort.SliceStable(photos, func(i, j int) bool { return photos[i].Taken > photos[j].Taken })
	for _, p := range photos[:min(len(photos), limit)] {
		precision := "tenth_degree"
		if p.Source == devicePhotoSource {
			precision = "hundredth_degree"
		}
		out.Photos = append(out.Photos, FocusPhoto{PersonPhoto: p, CoordinatePrecision: precision, Approximate: true})
	}
	return out, nil
}

// PlaceEvidencePhotos previews locally matched photos from the exact city group used by Graph.
func PlaceEvidencePhotos(ctx context.Context, st *store.Store, personID int64, city string) ([]PersonPhoto, error) {
	photos, _, err := photosWhere(ctx, st, `p.id IN (`+personPhotosQuery+`) AND p.city = ? AND p.local_uri <> ''`,
		[]any{personID, city}, 4)
	return photos, err
}

// TaggedCity describes imported photo evidence at city precision.
type TaggedCity struct {
	Name  string
	Count int
	Last  int64
}

// TaggedCities reads a short list of named cities for exact authorized face keys.
func TaggedCities(ctx context.Context, st *store.Store, faceKeys []string) ([]TaggedCity, error) {
	keys, err := json.Marshal(faceKeys)
	if err != nil {
		return nil, err
	}
	rows, err := st.DB.QueryContext(ctx, `WITH tagged AS (
			SELECT DISTINCT t.photo_id FROM json_each(?) k JOIN most_gphotos_tag t ON t.name_key=k.value
		)
		SELECT p.city, COUNT(*), MAX(p.taken_ts)
		FROM tagged JOIN most_gphotos_photo p ON p.id=tagged.photo_id WHERE p.city<>''
		GROUP BY p.city ORDER BY COUNT(*) DESC, MAX(p.taken_ts) DESC, p.city LIMIT 8`, string(keys))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TaggedCity
	for rows.Next() {
		var city TaggedCity
		if err := rows.Scan(&city.Name, &city.Count, &city.Last); err != nil {
			return nil, err
		}
		out = append(out, city)
	}
	return out, rows.Err()
}

// MapPhotoPoint is a real rounded point from the on-device photo index.
type MapPhotoPoint struct {
	Lat, Lon float64
}

// PeopleMapPhotoPoints picks the latest geotagged photo for each person in a bounded search
// shortlist. The lookup is batched, and never reads an unrounded coordinate.
func PeopleMapPhotoPoints(ctx context.Context, st *store.Store, shortlist []int64) (map[int64]MapPhotoPoint, error) {
	out := map[int64]MapPhotoPoint{}
	if len(shortlist) == 0 {
		return out, nil
	}
	values := strings.TrimSuffix(strings.Repeat("(?),", len(shortlist)), ",")
	args := make([]any, 0, len(shortlist))
	for _, id := range shortlist {
		args = append(args, id)
	}
	rows, err := st.DB.QueryContext(ctx, `WITH wanted(person_id) AS (VALUES `+values+`),
		points AS (
			SELECT w.person_id, p.lat1 AS lat, p.lon1 AS lon, p.taken_ts AS taken, p.id, 0 AS source
			FROM wanted w JOIN most_person_identity pi ON pi.person_id = w.person_id
			JOIN most_identity i ON i.id = pi.identity_id
			JOIN most_gphotos_tag t ON i.network = 'gphotos' AND t.name_key = i.native_id
			JOIN most_gphotos_photo p ON p.id = t.photo_id
			WHERE p.lat1 IS NOT NULL AND p.lon1 IS NOT NULL AND p.taken_ts >= 0
			UNION ALL
			SELECT w.person_id, d.lat2, d.lon2, d.taken_ts, d.id, 1
			FROM wanted w JOIN most_person_identity pi ON pi.person_id = w.person_id
			JOIN most_identity i ON i.id = pi.identity_id
			JOIN most_device_photo_person dp ON dp.network = i.network AND dp.native_id = i.native_id
			JOIN most_device_photo d ON d.id = dp.photo_id
			WHERE dp.state = 'accepted' AND d.lat2 IS NOT NULL AND d.lon2 IS NOT NULL AND d.taken_ts >= 0
		),
		ranked AS (
			SELECT person_id, lat, lon, ROW_NUMBER() OVER (PARTITION BY person_id ORDER BY taken DESC, source, id) AS rank
			FROM points
		)
		SELECT person_id, lat, lon FROM ranked WHERE rank = 1`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var p MapPhotoPoint
		if err = rows.Scan(&id, &p.Lat, &p.Lon); err != nil {
			return nil, err
		}
		out[id] = p
	}
	return out, rows.Err()
}
