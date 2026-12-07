package gphotos

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"most/core/store"
)

// SharedPhotoIdentity names an eligible identity of a selected person.
type SharedPhotoIdentity struct {
	PersonID int64
	Network  string
	NativeID string
}

type SharedPhotoQuery struct {
	Preview bool
	Cursor  string
	Limit   int
	Cells   []string
	Map     *MapQuery
}

type SharedPhotoPage struct {
	Photos     []PersonPhoto
	Total      int
	NextCursor string
	Cells      []MapCell
}

const sharedPhotosIndex = `
	WITH selected AS MATERIALIZED (
		SELECT json_extract(value,'$.PersonID') AS person_id,
			json_extract(value,'$.Network') AS network, json_extract(value,'$.NativeID') AS native
		FROM json_each(?)
	),
	tagged AS MATERIALIZED (
		SELECT COALESCE(NULLIF(p.local_uri,''),'takeout/'||p.id) AS asset, p.id,
			p.local_uri AS uri, p.taken_ts AS taken, p.city, p.lat1 AS lat, p.lon1 AS lon, 1 AS source, s.person_id
		FROM selected s JOIN most_gphotos_tag t ON t.name_key=s.native
		JOIN most_gphotos_photo p ON p.id=t.photo_id WHERE s.network='gphotos'
		UNION ALL
		SELECT d.uri, d.id, d.uri, d.taken_ts, d.city, d.lat2, d.lon2, 0, s.person_id
		FROM selected s JOIN most_device_photo_person t ON t.network=s.network AND t.native_id=s.native
		JOIN most_device_photo d ON d.id=t.photo_id WHERE t.state='accepted' AND d.uri<>''
	),
	common AS (
		SELECT asset FROM tagged GROUP BY asset HAVING COUNT(DISTINCT person_id)=?
	),
	versions AS (
		SELECT DISTINCT tagged.asset, id, uri, taken, city, lat, lon, source FROM tagged JOIN common USING(asset)
	),
	ranked AS (
		SELECT *, ROW_NUMBER() OVER(PARTITION BY asset ORDER BY
			(? AND lat IS NOT NULL AND lon IS NOT NULL) DESC, source DESC, taken DESC, id DESC) AS rank
		FROM versions
	)
`

// The preview's preference tests canonical membership without returning other labels or IDs.
const sharedPhotosCoverOrder = `(uri<>'') DESC,
	(NOT EXISTS (
		SELECT 1 FROM most_gphotos_photo p JOIN most_gphotos_tag t ON t.photo_id=p.id
		LEFT JOIN most_identity i ON i.network='gphotos' AND i.native_id=t.name_key
		LEFT JOIN most_person_identity pi ON pi.identity_id=i.id
		WHERE ((ranked.source=1 AND p.id=ranked.id) OR (ranked.uri<>'' AND p.local_uri=ranked.uri))
			AND t.name_key NOT LIKE 'unnamed/%' AND NOT EXISTS (SELECT 1 FROM selected s WHERE s.person_id=pi.person_id)
	) AND NOT EXISTS (
		SELECT 1 FROM most_device_photo d JOIN most_device_photo_person t ON t.photo_id=d.id
		LEFT JOIN most_identity i ON i.network=t.network AND i.native_id=t.native_id
		LEFT JOIN most_person_identity pi ON pi.identity_id=i.id
		WHERE ranked.uri<>'' AND d.uri=ranked.uri AND t.state='accepted'
			AND NOT EXISTS (SELECT 1 FROM selected s WHERE s.person_id=pi.person_id)
	)) DESC, `

// SharedPhotosForSelection reads the intersection of all selected people's existing tags.
func SharedPhotosForSelection(ctx context.Context, st *store.Store, identities []SharedPhotoIdentity, count int, q SharedPhotoQuery) (*SharedPhotoPage, error) {
	page := &SharedPhotoPage{Photos: []PersonPhoto{}, Cells: []MapCell{}}
	if count < 2 || len(identities) == 0 {
		return page, nil
	}
	keys, err := json.Marshal(identities)
	if err != nil {
		return nil, err
	}
	args := []any{string(keys), count, q.Map != nil || len(q.Cells) > 0}
	if q.Map != nil {
		page.Cells, err = sharedPhotoMapCells(ctx, st, args, *q.Map)
		return page, err
	}

	where := "rank=1"
	if len(q.Cells) > 0 {
		if len(q.Cells) > 64 {
			return nil, errors.New("too many map cells")
		}
		var cells []string
		for _, key := range q.Cells {
			zoom, cy, cx, ok := ParseCellKey(key)
			if !ok || zoom < 0 || zoom > MapSpreadZoom || cy < 0 || cx < 0 || key != fmt.Sprintf("%d/%d/%d", zoom, cy, cx) {
				return nil, errors.New("invalid map cell")
			}
			size := MapCellDeg(zoom)
			cells = append(cells, "(CAST((lat+90)/? AS INTEGER)=? AND CAST((lon+180)/? AS INTEGER)=?)")
			args = append(args, size, cy, size, cx)
		}
		where += " AND lat IS NOT NULL AND lon IS NOT NULL AND (" + strings.Join(cells, " OR ") + ")"
	}
	order := "taken DESC, source DESC, id DESC"
	limit := q.Limit
	if limit <= 0 || limit > 60 {
		limit = 60
	}
	if q.Preview {
		limit = 1
		if count == 2 {
			order = sharedPhotosCoverOrder + order
		} else {
			order = "(uri<>'') DESC, " + order
		}
	}
	cursor, err := sharedPhotoCursor(q.Cursor)
	if err != nil {
		return nil, err
	}
	args = append(args, q.Cursor == "", cursor[0], cursor[1], cursor[2], limit+1)
	rows, err := st.DB.QueryContext(ctx, sharedPhotosIndex+`, eligible AS MATERIALIZED (
		SELECT * FROM ranked WHERE `+where+`
	), page AS MATERIALIZED (
		SELECT id, uri, taken, city, source, ROW_NUMBER() OVER (ORDER BY `+strings.ReplaceAll(order, "ranked.", "eligible.")+`) AS ord
		FROM eligible WHERE (? OR (taken,source,id)<(?,?,?)) ORDER BY ord LIMIT ?
	)
	SELECT counts.total, page.id, page.uri, page.taken, page.city, page.source
	FROM (SELECT COUNT(*) AS total FROM eligible) counts LEFT JOIN page ON 1=1 ORDER BY page.ord`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var lastSource int64
	for rows.Next() {
		var id, taken, source sql.NullInt64
		var uri, city sql.NullString
		if err := rows.Scan(&page.Total, &id, &uri, &taken, &city, &source); err != nil {
			return nil, err
		}
		if !id.Valid {
			continue
		}
		if len(page.Photos) == limit {
			if !q.Preview {
				last := page.Photos[len(page.Photos)-1]
				page.NextCursor = fmt.Sprintf("%d/%d/%d", last.Taken, lastSource, last.ID)
			}
			break
		}
		photo := PersonPhoto{ID: id.Int64, URI: uri.String, Taken: taken.Int64, City: city.String, Source: devicePhotoSource}
		if source.Int64 == 1 {
			photo.Source = takeoutPhotoSource
		}
		page.Photos = append(page.Photos, photo)
		lastSource = source.Int64
	}
	return page, rows.Err()
}

func sharedPhotoCursor(raw string) ([3]int64, error) {
	var cursor [3]int64
	if raw == "" {
		return cursor, nil
	}
	parts := strings.Split(raw, "/")
	if len(parts) != len(cursor) {
		return cursor, errors.New("invalid photo cursor")
	}
	for i, value := range parts {
		n, err := strconv.ParseInt(value, 10, 64)
		if err != nil || i == 1 && (n < 0 || n > 1) || i == 2 && n <= 0 {
			return cursor, errors.New("invalid photo cursor")
		}
		cursor[i] = n
	}
	return cursor, nil
}

func sharedPhotoMapCells(ctx context.Context, st *store.Store, args []any, q MapQuery) ([]MapCell, error) {
	zoom := min(max(q.Zoom, 0), MapSpreadZoom)
	size := MapCellDeg(zoom)
	rows, err := st.DB.QueryContext(ctx, sharedPhotosIndex+`, points AS (
		SELECT *, CAST((lat+90)/? AS INTEGER) AS cy, CAST((lon+180)/? AS INTEGER) AS cx
		FROM ranked WHERE rank=1 AND lat IS NOT NULL AND lon IS NOT NULL
	), bins AS (
		SELECT *, COUNT(*) OVER (PARTITION BY cy,cx) AS count,
			AVG(lat) OVER (PARTITION BY cy,cx) AS center_lat,
			AVG(lon) OVER (PARTITION BY cy,cx) AS center_lon,
			ROW_NUMBER() OVER (PARTITION BY cy,cx ORDER BY (uri<>'') DESC,taken DESC,source DESC,id DESC) AS seq
		FROM points
	)
	SELECT cy,cx,count,center_lat,center_lon,uri,taken,city FROM bins WHERE seq=1 ORDER BY taken DESC,cy,cx`, append(args, size, size)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MapCell{}
	for rows.Next() {
		var y, x int
		var cell MapCell
		if err := rows.Scan(&y, &x, &cell.Count, &cell.Lat, &cell.Lon, &cell.URI, &cell.Taken, &cell.City); err != nil {
			return nil, err
		}
		if q.inView(cell.Lat, cell.Lon) {
			cell.Key = fmt.Sprintf("%d/%d/%d", zoom, y, x)
			out = append(out, cell)
		}
	}
	return out, rows.Err()
}
