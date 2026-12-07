package gphotos

import (
	"context"
	"regexp"
	"sort"
	"strings"

	"most/core/store"
)

// Photos on this phone (google-photos.md "Photos on this phone") and avatar candidates
// (google-photos.md "Avatars").

// LocalImage is one MediaStore image as the app lists it.
type LocalImage struct {
	ID   string `json:"id"`
	URI  string `json:"uri"`
	Name string `json:"name"`
	Size int64  `json:"size"`
	// Taken is DATE_TAKEN in Unix milliseconds, 0 when unknown.
	Taken int64 `json:"taken"`
}

var localCounter = regexp.MustCompile(`\(\d+\)(\.[^.]*)?$`)

// localName folds a file name for matching: lower case, a "(1)" counter dropped.
func localName(n string) string {
	n = strings.ToLower(strings.TrimSpace(n))
	if m := localCounter.FindStringSubmatchIndex(n); m != nil {
		ext := ""
		if m[2] >= 0 {
			ext = n[m[2]:m[3]]
		}
		n = n[:m[0]] + ext
	}
	return n
}

// ScanCoverage describes the outcome of each MediaStore collection scan.
type ScanCoverage struct {
	Images string `json:"images"`
	Videos string `json:"videos"`
}

func (c *ScanCoverage) outcome(id string) string {
	switch {
	case strings.HasPrefix(id, "i"):
		return c.Images
	case strings.HasPrefix(id, "v"):
		return c.Videos
	default:
		return ""
	}
}

func (c *ScanCoverage) complete(id string) bool {
	return c == nil || c.outcome(id) == "complete"
}

func (c *ScanCoverage) readable(id string) bool {
	return c.complete(id) || c.outcome(id) == "selected"
}

// MatchLocal matches phone media by normalized name and capture time within 2 seconds or exact
// positive size. Candidates satisfying both checks take precedence. A match requires a unique
// candidate and a unique Takeout claim. Only complete scans replace saved links.
// Without coverage, the legacy input describes a complete snapshot.
//
// The photos are read and matched outside a transaction, and only links that change are written,
// in one short transaction. Each write applies only if the photo's link is still the one that was
// read, so a Takeout import that changed it meanwhile wins and the next scan matches it again.
func MatchLocal(ctx context.Context, st *store.Store, images []LocalImage, scan ...*ScanCoverage) (int, error) {
	var coverage *ScanCoverage
	if len(scan) != 0 {
		coverage = scan[0]
	}
	byName := map[string][]int{}
	for i := range images {
		if coverage.readable(images[i].ID) {
			name := localName(images[i].Name)
			byName[name] = append(byName[name], i)
		}
	}
	rows, err := st.DB.QueryContext(ctx, `SELECT id, title, taken_ts, size, local_id, local_uri FROM most_gphotos_photo`)
	if err != nil {
		return 0, err
	}
	type photo struct {
		id, taken, size          int64
		title, localID, localURI string
	}
	var ps []photo
	for rows.Next() {
		var p photo
		if err = rows.Scan(&p.id, &p.title, &p.taken, &p.size, &p.localID, &p.localURI); err != nil {
			rows.Close()
			return 0, err
		}
		ps = append(ps, p)
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	rows.Close()
	preservedPhotos := map[int64]bool{}
	preservedMedia := map[string]bool{}
	for _, p := range ps {
		if p.localID == "" {
			continue
		}
		if !coverage.complete(p.localID) {
			preservedPhotos[p.id] = true
			preservedMedia[p.localID] = true
		}
	}
	match := map[int64]int{}     // photo → image
	claimed := map[int][]int64{} // image → photos
	for _, p := range ps {
		var hits, strongHits []int
		for _, i := range byName[localName(p.title)] {
			im := images[i]
			d := im.Taken - p.taken
			sameTime := im.Taken > 0 && d >= -2000 && d <= 2000
			sameSize := p.size > 0 && im.Size == p.size
			switch {
			case sameTime && sameSize:
				strongHits = append(strongHits, i)
			case sameTime || sameSize:
				hits = append(hits, i)
			}
		}
		if len(strongHits) > 0 {
			hits = strongHits
		}
		if len(hits) == 1 {
			match[p.id] = hits[0]
			claimed[hits[0]] = append(claimed[hits[0]], p.id)
		}
	}
	type link struct {
		id                int64
		oldID, oldURI     string
		localID, localURI string
	}
	var changes []link
	n := 0
	for _, p := range ps {
		if preservedPhotos[p.id] {
			continue
		}
		var id, uri string
		if i, ok := match[p.id]; ok && len(claimed[i]) == 1 && !preservedMedia[images[i].ID] {
			id, uri = images[i].ID, images[i].URI
			n++
		}
		if id != p.localID || uri != p.localURI {
			changes = append(changes, link{p.id, p.localID, p.localURI, id, uri})
		}
	}
	if len(changes) == 0 {
		return n, nil
	}
	tx, err := st.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	for _, c := range changes {
		if _, err = tx.ExecContext(ctx, `UPDATE most_gphotos_photo SET local_id = ?, local_uri = ?
			WHERE id = ? AND local_id = ? AND local_uri = ?`, c.localID, c.localURI, c.id, c.oldID, c.oldURI); err != nil {
			return 0, err
		}
	}
	return n, tx.Commit()
}

// LocalPhoto is a photo on the phone.
type LocalPhoto struct {
	URI   string `json:"uri"`
	Taken int64  `json:"taken"`
	City  string `json:"city,omitempty"`
	// Tagged is how many people are tagged in the photo.
	Tagged int `json:"tagged"`
}

// Avatars lists every photo on the phone a person is tagged in: those where they are the only
// person tagged first, then group photos by fewest people tagged, then newest first.
func Avatars(ctx context.Context, st *store.Store, personID int64) ([]LocalPhoto, error) {
	rows, err := st.DB.QueryContext(ctx, `SELECT p.local_uri, p.taken_ts, p.city,
			(SELECT COUNT(*) FROM most_gphotos_tag t2 WHERE t2.photo_id = p.id) AS n
		FROM most_gphotos_photo p
		WHERE p.local_uri <> '' AND p.id IN (SELECT t.photo_id FROM most_gphotos_tag t
			JOIN most_identity i ON i.network = ? AND i.native_id = t.name_key
			JOIN most_person_identity pi ON pi.identity_id = i.id
			WHERE pi.person_id = ?)
		ORDER BY n, p.taken_ts DESC, p.id`, Network, personID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []LocalPhoto{}
	for rows.Next() {
		var p LocalPhoto
		if err = rows.Scan(&p.URI, &p.Taken, &p.City, &p.Tagged); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// Stats is the photo index in numbers, for the settings screen.
type Stats struct {
	Photos  int   `json:"photos"`
	People  int   `json:"people"`
	WithGeo int   `json:"with_geo"`
	Places  int   `json:"places"`
	Local   int   `json:"local"`
	LastTS  int64 `json:"last_ts"`
}

// IndexStats counts the index.
func IndexStats(ctx context.Context, st *store.Store) (Stats, error) {
	var s Stats
	err := st.DB.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(lat1 IS NOT NULL), 0), COALESCE(SUM(local_id <> ''), 0),
		COUNT(DISTINCT CASE WHEN city <> '' THEN city || '|' || country END) FROM most_gphotos_photo`).
		Scan(&s.Photos, &s.WithGeo, &s.Local, &s.Places)
	if err != nil {
		return s, err
	}
	if err = st.DB.QueryRowContext(ctx, `SELECT COUNT(DISTINCT name_key) FROM most_gphotos_tag`).Scan(&s.People); err != nil {
		return s, err
	}
	err = st.DB.QueryRowContext(ctx, `SELECT COALESCE(MAX(done_ts), 0) FROM most_gphotos_part WHERE state = ?`, StateDone).Scan(&s.LastTS)
	return s, err
}

// PersonPhoto is one photo a person is tagged in, for "Photos with <name>".
type PersonPhoto struct {
	ID     int64  `json:"id,omitempty"`
	URI    string `json:"uri,omitempty"`
	Taken  int64  `json:"taken"`
	City   string `json:"city,omitempty"`
	Source string `json:"source,omitempty"`
	// Lat and Lon are the coarse location (a tenth of a degree), set for the Map.
	Lat float64 `json:"lat,omitempty"`
	Lon float64 `json:"lon,omitempty"`
	// People are everyone tagged in it, as persons, for the viewer's info.
	People []PhotoPerson `json:"people"`
}

const (
	takeoutPhotoSource = "google_photos"
	devicePhotoSource  = "device"
)

// PhotoPerson is a person tagged in a photo.
type PhotoPerson struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	Avatar string `json:"avatar,omitempty"`
}

// personPhotosQuery selects the photos tagged with any Google Photos identity of a person.
const personPhotosQuery = `SELECT t.photo_id FROM most_gphotos_tag t
	JOIN most_identity i ON i.network = 'gphotos' AND i.native_id = t.name_key
	JOIN most_person_identity pi ON pi.identity_id = i.id WHERE pi.person_id = ?`

// PersonPhotos lists the photos a person is tagged in, newest first, at most limit, with the total.
// A photo on this phone carries its content URI; one that is not has only its date and city. A city
// narrows it to the photos taken there (a profile's "Places together" row).
func PersonPhotos(ctx context.Context, st *store.Store, personID int64, limit int, city ...string) ([]PersonPhoto, int, error) {
	if len(city) > 0 && city[0] != "" {
		return photosWhere(ctx, st, `p.id IN (`+personPhotosQuery+`) AND p.city = ?`, []any{personID, city[0]}, limit)
	}
	list, total, err := photosWhere(ctx, st, `p.id IN (`+personPhotosQuery+`)`, []any{personID}, limit)
	if err != nil {
		return nil, 0, err
	}
	// Phone photos the user accepted as theirs ("May be in this photo").
	linked, err := deviceMapPhotosAll(ctx, st, personID, limit)
	if err != nil || len(linked) == 0 {
		return list, total, err
	}
	list = append(list, linked...)
	sort.SliceStable(list, func(i, j int) bool { return list[i].Taken > list[j].Taken })
	if limit > 0 && len(list) > limit {
		list = list[:limit]
	}
	return list, total + len(linked), nil
}

// MapPhotos lists photos with a place for the Map's Photos layer (google-photos.md "Photos on the
// Map"), newest first: everyone's, or one person's, optionally from a time on. Their point is the
// coarse location (a tenth of a degree), never a precise one.
func MapPhotos(ctx context.Context, st *store.Store, personID int64, since int64, limit int) ([]PersonPhoto, int, error) {
	where, args := googleMapFilter(personID, since)
	list, total, err := photosWhere(ctx, st, where, args, limit)
	if err != nil {
		return nil, 0, err
	}
	// The phone's own photos with a place (google-photos.md "The phone's own photos").
	dev, err := deviceMapPhotos(ctx, st, personID, since, max(limit, 5000))
	if err != nil {
		return nil, 0, err
	}
	list = append(list, dev...)
	sort.SliceStable(list, func(i, j int) bool { return list[i].Taken > list[j].Taken })
	return list, total + len(dev), nil
}

// SharedPhotos lists the photos two persons are both tagged in, newest first.
func SharedPhotos(ctx context.Context, st *store.Store, a, b int64, limit int) ([]PersonPhoto, int, error) {
	return photosWhere(ctx, st, `p.id IN (`+personPhotosQuery+`) AND p.id IN (`+personPhotosQuery+`)`, []any{a, b}, limit)
}

func photosWhere(ctx context.Context, st *store.Store, where string, args []any, limit int) ([]PersonPhoto, int, error) {
	if limit <= 0 {
		limit = 60
	}
	var total int
	if err := st.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM most_gphotos_photo p WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := st.DB.QueryContext(ctx, `SELECT p.id, p.local_uri, p.taken_ts, p.city, COALESCE(p.lat1, 0), COALESCE(p.lon1, 0) FROM most_gphotos_photo p WHERE `+where+
		` ORDER BY p.taken_ts DESC LIMIT ?`, append(args, limit)...)
	if err != nil {
		return nil, 0, err
	}
	out := []PersonPhoto{}
	byID := map[int64]int{}
	var ids []any
	for rows.Next() {
		p := PersonPhoto{Source: takeoutPhotoSource}
		if err = rows.Scan(&p.ID, &p.URI, &p.Taken, &p.City, &p.Lat, &p.Lon); err != nil {
			rows.Close()
			return nil, 0, err
		}
		p.People = []PhotoPerson{}
		byID[p.ID] = len(out)
		ids = append(ids, p.ID)
		out = append(out, p)
	}
	rows.Close()
	if len(ids) == 0 {
		return out, total, nil
	}
	// Who is tagged in each, as persons.
	prows, err := st.DB.QueryContext(ctx, `SELECT DISTINCT t.photo_id, pr.id, pr.display_name, pr.avatar FROM most_gphotos_tag t
		JOIN most_identity i ON i.network = 'gphotos' AND i.native_id = t.name_key
		JOIN most_person_identity pi ON pi.identity_id = i.id JOIN most_person pr ON pr.id = pi.person_id
		WHERE t.photo_id IN (`+strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")+`) ORDER BY t.photo_id, pr.display_name`, ids...)
	if err != nil {
		return nil, 0, err
	}
	defer prows.Close()
	for prows.Next() {
		var pid int64
		var pp PhotoPerson
		if err = prows.Scan(&pid, &pp.ID, &pp.Name, &pp.Avatar); err != nil {
			return nil, 0, err
		}
		if i, ok := byID[pid]; ok {
			out[i].People = append(out[i].People, pp)
		}
	}
	return out, total, prows.Err()
}

// deviceMapPhotosAll are the phone photos accepted for a person, with or without a place.
func deviceMapPhotosAll(ctx context.Context, st *store.Store, personID int64, limit int) ([]PersonPhoto, error) {
	if limit <= 0 {
		limit = 60
	}
	rows, err := st.DB.QueryContext(ctx, `SELECT d.uri, d.taken_ts, d.city, COALESCE(d.lat2, 0), COALESCE(d.lon2, 0) FROM most_device_photo d
		WHERE d.id IN (SELECT dp.photo_id FROM most_device_photo_person dp JOIN most_identity i ON i.network = dp.network AND i.native_id = dp.native_id
			JOIN most_person_identity pi ON pi.identity_id = i.id WHERE pi.person_id = ? AND dp.state = 'accepted')
		ORDER BY d.taken_ts DESC LIMIT ?`, personID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PersonPhoto
	for rows.Next() {
		p := PersonPhoto{Source: devicePhotoSource, People: []PhotoPerson{}}
		if err = rows.Scan(&p.URI, &p.Taken, &p.City, &p.Lat, &p.Lon); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}
