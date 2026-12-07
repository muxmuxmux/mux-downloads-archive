package gphotos

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"

	"most/core/store"
)

// The Map's Photos layer, aggregated in SQL (google-photos.md "Photos on the Map"): the photos with
// a place are counted per grid cell whose size follows the map's zoom, and only the cells in the
// requested viewport are returned, with their newest photo and bounded local previews. The whole-world cells
// of a zoom are cached until the photo index changes, so panning only filters them.

// MapQuery is one request for the Photos layer: whose photos, from when, at which zoom, and the
// viewport (with whatever margin the app wants) in degrees. West may be greater than East when the
// viewport crosses the antimeridian; a span of 360 or more means the whole world.
type MapQuery struct {
	PersonID int64
	Since    int64
	Zoom     int
	South    float64
	West     float64
	North    float64
	East     float64
}

// MapCell is one cell's photos: their count, mean point, cover, local previews and its bounds,
// which the app sends back to list the cell's photos.
type MapCell struct {
	Key      string   `json:"key"`
	Lat      float64  `json:"lat"`
	Lon      float64  `json:"lon"`
	Count    int      `json:"count"`
	URI      string   `json:"uri,omitempty"`
	Taken    int64    `json:"taken"`
	City     string   `json:"city,omitempty"`
	Previews []string `json:"previews,omitempty"`
	// Bounds are the cell's south, west, north and east edges.
	Bounds [4]float64 `json:"bounds"`
}

// MapSpreadZoom is the zoom from which the app opens small groups into single thumbnails, so cells
// there are exact points and a point with few photos lists each of them (graph.md "Layers").
const MapSpreadZoom = 15

// mapSpreadMax is the most photos at one point that are listed one by one at the spread zoom.
const mapSpreadMax = 9

// MapCellDeg is the grid cell size in degrees at a zoom: a quarter of a map tile (about 64 dp on
// screen), never finer than the phone photos' hundredth of a degree.
func MapCellDeg(zoom int) float64 {
	if zoom < 0 {
		zoom = 0
	}
	return math.Max(360/math.Pow(2, float64(zoom))/4, 0.01)
}

func googleMapFilter(personID, since int64) (string, []any) {
	where, args := "p.lat1 IS NOT NULL AND p.lon1 IS NOT NULL AND p.taken_ts >= ?", []any{since}
	if personID != 0 {
		where += ` AND p.id IN (` + personPhotosQuery + `)`
		args = append(args, personID)
	}
	return where, args
}

const acceptedDevicePhotoQuery = `SELECT dp.photo_id FROM most_device_photo_person dp
	JOIN most_identity i ON i.network = dp.network AND i.native_id = dp.native_id
	JOIN most_person_identity pi ON pi.identity_id = i.id WHERE pi.person_id = ? AND dp.state = 'accepted'`

func deviceMapFilter(personID, since int64) (string, []any) {
	where, args := "d.lat2 IS NOT NULL AND d.lon2 IS NOT NULL AND d.taken_ts >= ?", []any{since}
	if personID == 0 {
		return where + " AND NOT EXISTS (SELECT 1 FROM most_gphotos_photo p WHERE p.local_uri = d.uri)", args
	}
	// A device link to this person still belongs on their map if the matched import has no
	// corresponding linked, geotagged photo for them.
	google, googleArgs := googleMapFilter(personID, since)
	where += " AND d.id IN (" + acceptedDevicePhotoQuery + ") AND NOT EXISTS (SELECT 1 FROM most_gphotos_photo p WHERE p.local_uri = d.uri AND " + google + ")"
	return where, append(append(args, personID), googleArgs...)
}

// mapPointsQuery is the indexed photo locations, once per asset, at each source's stored precision.
func mapPointsQuery(personID, since int64) (string, []any) {
	g, gArgs := googleMapFilter(personID, since)
	d, dArgs := deviceMapFilter(personID, since)
	return `SELECT p.lat1 AS lat, p.lon1 AS lon, p.taken_ts AS ts, p.local_uri AS uri, p.city AS city FROM most_gphotos_photo p WHERE ` +
		g + ` UNION ALL SELECT d.lat2, d.lon2, d.taken_ts, d.uri, d.city FROM most_device_photo d WHERE ` + d, append(gArgs, dArgs...)
}

type mapCacheKey struct {
	st       *store.Store
	personID int64
	since    int64
	zoom     int
}

type mapCacheEntry struct {
	stamp string
	cells []MapCell
}

var (
	mapCacheMu sync.Mutex
	mapCache   = map[mapCacheKey]mapCacheEntry{}
)

// mapStamp also follows the selected person's identities through merges and splits.
func mapStamp(ctx context.Context, st *store.Store, personID int64) (string, error) {
	var s string
	query := `SELECT
		(SELECT COUNT(*) || ':' || IFNULL(MAX(updated_ts), 0) FROM most_gphotos_photo) || '/' ||
		(SELECT COUNT(*) || ':' || IFNULL(MAX(scanned_ts), 0) FROM most_device_photo) || '/' ||
		(SELECT COUNT(*) || ':' || IFNULL(MAX(decided_ts), 0) FROM most_device_photo_person)`
	var args []any
	if personID != 0 {
		query += ` || '/' || (SELECT COALESCE(GROUP_CONCAT(identity_id), '') FROM (
			SELECT identity_id FROM most_person_identity WHERE person_id = ? ORDER BY identity_id))`
		args = append(args, personID)
	}
	err := st.DB.QueryRowContext(ctx, query, args...).Scan(&s)
	return s, err
}

// worldCells are all of a zoom's cells, from the cache while the index is unchanged.
func worldCells(ctx context.Context, st *store.Store, personID, since int64, zoom int) ([]MapCell, error) {
	stamp, err := mapStamp(ctx, st, personID)
	if err != nil {
		return nil, err
	}
	key := mapCacheKey{st, personID, since, zoom}
	mapCacheMu.Lock()
	if e, ok := mapCache[key]; ok && e.stamp == stamp {
		mapCacheMu.Unlock()
		return e.cells, nil
	}
	mapCacheMu.Unlock()
	size := MapCellDeg(zoom)
	points, args := mapPointsQuery(personID, since)
	// Indices are floors from the south-west corner of the world. SQLite takes the bare uri and
	// city from the MAX(ts) row. Rank available previews separately so an unavailable cover still
	// counts, while up to three local thumbnails can represent the cell.
	rows, err := st.DB.QueryContext(ctx, `WITH points AS (
		SELECT CAST((lat + 90) / ? AS INTEGER) AS cy, CAST((lon + 180) / ? AS INTEGER) AS cx,
			lat, lon, ts, uri, city FROM (`+points+`)
	), cells AS (
		SELECT cy, cx, COUNT(*) AS n, AVG(lat) AS lat, AVG(lon) AS lon, MAX(ts) AS taken, uri, city
		FROM points GROUP BY cy, cx
	), ranked AS (
		SELECT cy, cx, uri, ROW_NUMBER() OVER (PARTITION BY cy, cx ORDER BY ts DESC, uri) AS place
		FROM points WHERE uri <> ''
	), previews AS (
		SELECT cy, cx, MAX(CASE WHEN place = 1 THEN uri END) AS first,
			MAX(CASE WHEN place = 2 THEN uri END) AS second, MAX(CASE WHEN place = 3 THEN uri END) AS third
		FROM ranked WHERE place <= 3 GROUP BY cy, cx
	)
	SELECT cells.cy, cells.cx, n, lat, lon, taken, uri, city,
		COALESCE(first, ''), COALESCE(second, ''), COALESCE(third, '')
	FROM cells LEFT JOIN previews USING (cy, cx)`, append([]any{size, size}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var cells []MapCell
	for rows.Next() {
		var c MapCell
		var cy, cx int64
		var previews [3]string
		if err = rows.Scan(&cy, &cx, &c.Count, &c.Lat, &c.Lon, &c.Taken, &c.URI, &c.City,
			&previews[0], &previews[1], &previews[2]); err != nil {
			return nil, err
		}
		for _, uri := range previews {
			if uri != "" {
				c.Previews = append(c.Previews, uri)
			}
		}
		c.Key = fmt.Sprintf("%d/%d/%d", zoom, cy, cx)
		c.Bounds = [4]float64{float64(cy)*size - 90, float64(cx)*size - 180, float64(cy+1)*size - 90, float64(cx+1)*size - 180}
		cells = append(cells, c)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	sort.Slice(cells, func(i, j int) bool { return cells[i].Taken > cells[j].Taken })
	mapCacheMu.Lock()
	if len(mapCache) > 48 {
		mapCache = map[mapCacheKey]mapCacheEntry{}
	}
	mapCache[key] = mapCacheEntry{stamp, cells}
	mapCacheMu.Unlock()
	return cells, nil
}

// inView reports whether a point is in the query's viewport.
func (q MapQuery) inView(lat, lon float64) bool {
	if lat < q.South || lat > q.North {
		return false
	}
	if q.East-q.West >= 360 {
		return true
	}
	w := math.Mod(q.West+540, 360) - 180
	e := math.Mod(q.East+540, 360) - 180
	if w <= e {
		return lon >= w && lon <= e
	}
	return lon >= w || lon <= e // across the antimeridian
}

// MapCells are the Photos layer's cells in the viewport, newest first. From the spread zoom a cell
// is one exact point, and a point with at most nine photos is listed photo by photo.
func MapCells(ctx context.Context, st *store.Store, q MapQuery) ([]MapCell, error) {
	q.Since -= q.Since % 3_600_000 // to the hour, so a time range stays one cache entry
	if q.Since < 0 {
		q.Since = 0
	}
	zoom := q.Zoom
	if zoom > MapSpreadZoom {
		zoom = MapSpreadZoom
	}
	all, err := worldCells(ctx, st, q.PersonID, q.Since, zoom)
	if err != nil {
		return nil, err
	}
	out := []MapCell{}
	var few []MapCell
	for _, c := range all {
		if !q.inView(c.Lat, c.Lon) {
			continue
		}
		if zoom >= MapSpreadZoom && c.Count > 1 && c.Count <= mapSpreadMax {
			few = append(few, c)
			continue
		}
		out = append(out, c)
	}
	// A few photos at one point: each its own, for the app to fan out.
	for _, c := range few {
		_, cy, cx, _ := ParseCellKey(c.Key)
		size := MapCellDeg(zoom)
		points, args := mapPointsQuery(q.PersonID, q.Since)
		rows, err := st.DB.QueryContext(ctx, `SELECT lat, lon, ts, uri, city FROM (`+points+`)
			WHERE CAST((lat + 90) / ? AS INTEGER) = ? AND CAST((lon + 180) / ? AS INTEGER) = ? ORDER BY ts DESC LIMIT ?`,
			append(args, size, cy, size, cx, mapSpreadMax)...)
		if err != nil {
			return nil, err
		}
		for k := 0; rows.Next(); k++ {
			p := MapCell{Count: 1, Bounds: c.Bounds}
			if err = rows.Scan(&p.Lat, &p.Lon, &p.Taken, &p.URI, &p.City); err != nil {
				rows.Close()
				return nil, err
			}
			p.Key = fmt.Sprintf("%s/%d", c.Key, k)
			out = append(out, p)
		}
		rows.Close()
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Taken > out[j].Taken })
	return out, nil
}

// ParseCellKey reads a cell's key ("zoom/row/column", with a photo's index after it at the spread
// zoom).
func ParseCellKey(key string) (zoom int, cy, cx int64, ok bool) {
	var rest string
	n, _ := fmt.Sscanf(strings.ReplaceAll(key, "/", " "), "%d %d %d %s", &zoom, &cy, &cx, &rest)
	return zoom, cy, cx, n >= 3
}

// MapPhotosIn lists the photos of a map cell (by its key), newest first, with their people: what
// the app shows when a group of photos is tapped. The cell is matched the way it was counted, so
// the list holds exactly the cell's photos.
func MapPhotosIn(ctx context.Context, st *store.Store, personID, since int64, cellKey string, limit int) ([]PersonPhoto, int, error) {
	zoom, cy, cx, ok := ParseCellKey(cellKey)
	if !ok {
		return nil, 0, fmt.Errorf("no such map cell")
	}
	since -= since % 3_600_000
	size := MapCellDeg(min(zoom, MapSpreadZoom))
	where, args := googleMapFilter(personID, since)
	where += " AND CAST((p.lat1 + 90) / ? AS INTEGER) = ? AND CAST((p.lon1 + 180) / ? AS INTEGER) = ?"
	args = append(args, size, cy, size, cx)
	list, total, err := photosWhere(ctx, st, where, args, limit)
	if err != nil {
		return nil, 0, err
	}
	dev, err := deviceMapPhotosWhere(ctx, st, personID, since, ` AND CAST((d.lat2 + 90) / ? AS INTEGER) = ? AND CAST((d.lon2 + 180) / ? AS INTEGER) = ?`,
		[]any{size, cy, size, cx}, limit)
	if err != nil {
		return nil, 0, err
	}
	list = append(list, dev...)
	sort.SliceStable(list, func(i, j int) bool { return list[i].Taken > list[j].Taken })
	if limit > 0 && len(list) > limit {
		list = list[:limit]
	}
	return list, total + len(dev), nil
}
