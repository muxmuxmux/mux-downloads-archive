package gphotos

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"path"
	"sort"
	"strings"
	"sync"
	"time"

	"most/core/graph/geo"
	"most/core/store"
)

// The photo index (google-photos.md "The photo index"): one row per photo in most.db, its tagged
// names, and the media entries seen, written in batches as an archive is read.

// maxPlaceKm is how far a photo may be from a gazetteer place to take its city.
const maxPlaceKm = 50

// cityKm is the radius within which the most populous place is the photo's city.
const cityKm = 12

// Counts says what reading changed.
type Counts struct {
	Sidecars  int `json:"sidecars"`
	Skipped   int `json:"skipped"`
	New       int `json:"new"`
	Updated   int `json:"updated"`
	Unchanged int `json:"unchanged"`
	People    int `json:"people"`
	WithGeo   int `json:"with_geo"`
	// Unnamed counts people entries with no name, UnnamedIDs those kept as unnamed identities.
	Unnamed    int `json:"unnamed"`
	UnnamedIDs int `json:"unnamed_ids"`
	// UnknownKeys counts sidecar key names the parser does not know.
	UnknownKeys map[string]int `json:"unknown_keys,omitempty"`
}

func (c *Counts) add(o Counts) {
	c.Sidecars += o.Sidecars
	c.Skipped += o.Skipped
	c.New += o.New
	c.Updated += o.Updated
	c.Unchanged += o.Unchanged
	c.People += o.People
	c.WithGeo += o.WithGeo
	c.Unnamed += o.Unnamed
	c.UnnamedIDs += o.UnnamedIDs
	for k, n := range o.UnknownKeys {
		if c.UnknownKeys == nil {
			c.UnknownKeys = map[string]int{}
		}
		c.UnknownKeys[k] += n
	}
}

// place is a photo's city and coarse location.
type place struct {
	city, region, country string
	lat1, lon1            float64
	ok                    bool
}

// placer matches locations to gazetteer cities, caching by a 0.05° cell so a library of photos
// taken in a few places costs a few lookups.
type placer struct{ cache map[[2]int32]place }

func (p *placer) at(lat, lon float64) place {
	if p.cache == nil {
		p.cache = map[[2]int32]place{}
	}
	cell := [2]int32{int32(math.Round(lat * 20)), int32(math.Round(lon * 20))}
	if pl, ok := p.cache[cell]; ok {
		return pl
	}
	pl := place{lat1: math.Round(lat*10) / 10, lon1: math.Round(lon*10) / 10, ok: true}
	// A city's own districts are places of their own in the gazetteer, so the largest place close
	// by wins; failing that, the nearest within 50 km.
	g, ok := geo.Largest(lat, lon, cityKm)
	if !ok {
		g, ok = geo.Nearest(lat, lon, maxPlaceKm)
	}
	if ok {
		pl.city, pl.region, pl.country = g.Name, g.Region, g.Country
	}
	p.cache[cell] = pl
	return pl
}

// Writer writes sidecars into the index.
type Writer struct {
	st     *store.Store
	now    func() time.Time
	placer placer
	// names are the identities already written in this run, by name key.
	names map[string]bool
	// unnamed counts unnamed identities created in this run and not yet written.
	unnamed int
}

// NewWriter returns a writer over the main store.
func NewWriter(st *store.Store, now func() time.Time) *Writer {
	if now == nil {
		now = time.Now
	}
	return &Writer{st: st, now: now, names: map[string]bool{}}
}

type media struct {
	path string
	size int64
}

// Apply writes one batch of sidecars and media entries in one transaction. A photo already in the
// index with the same taken time, place and people is unchanged; otherwise its row and tags are
// replaced, which is how a "new and updated" export updates it.
func (w *Writer) Apply(ctx context.Context, sidecars []Sidecar, medias []media) (Counts, error) {
	// Parts read at once write their batches one after another; each is idempotent.
	applyMu.Lock()
	defer applyMu.Unlock()
	var c Counts
	tx, err := w.st.DB.BeginTx(ctx, nil)
	if err != nil {
		return c, err
	}
	defer func() { _ = tx.Rollback() }()
	ts := w.now().UnixMilli()
	for _, m := range medias {
		if _, err = tx.ExecContext(ctx, `INSERT INTO most_gphotos_media (path, size) VALUES (?, ?)
			ON CONFLICT (path) DO UPDATE SET size = excluded.size`, mediaPath(m.path), m.size); err != nil {
			return c, err
		}
	}
	var entries []store.DirectoryEntry
	for i := range sidecars {
		s := &sidecars[i]
		c.Sidecars++
		key := PhotoKey(s.Title, s.Taken)
		dir, file := path.Split(s.Path)
		mname, _ := MediaNameOf(file)
		mpath := mediaPath(dir + mname)
		var pl place
		if s.HasGeo {
			pl = w.placer.at(s.Lat, s.Lon)
			c.WithGeo++
		}
		c.Unnamed += s.Unnamed
		for _, k := range s.UnknownKeys {
			if c.UnknownKeys == nil {
				c.UnknownKeys = map[string]int{}
			}
			c.UnknownKeys[k]++
		}
		var tags []string
		// An unnamed face group with a stable identifier is an identity of its own, "Unnamed
		// person #N", linked to a contact only by hand (google-photos.md "People without a name").
		for _, id := range s.UnnamedIDs {
			tags = append(tags, id)
			if w.names[id] {
				continue
			}
			w.names[id] = true
			var exists, n int
			// On the transaction's connection: a pool read could wait behind writers queued for
			// the write lock this transaction holds.
			_ = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM most_identity WHERE network = ? AND native_id = ?`, Network, id).Scan(&exists)
			if exists == 0 {
				_ = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM most_identity WHERE network = ? AND native_id LIKE 'unnamed/%'`, Network).Scan(&n)
				w.unnamed++
				entries = append(entries, store.DirectoryEntry{Network: Network, NativeID: id, Name: fmt.Sprintf("Unnamed person #%d", n+w.unnamed), Relation: Relation})
				c.UnnamedIDs++
			}
		}
		for _, n := range s.People {
			k := NameKey(n)
			tags = append(tags, k)
			if !w.names[k] {
				w.names[k] = true
				entries = append(entries, store.DirectoryEntry{Network: Network, NativeID: k, Name: n, Relation: Relation})
			}
		}
		sort.Strings(tags)
		var id int64
		var city, curTags string
		var lat1 sql.NullFloat64
		err := tx.QueryRowContext(ctx, `SELECT p.id, p.city, p.lat1, COALESCE((SELECT group_concat(name_key, '|') FROM
			(SELECT name_key FROM most_gphotos_tag t WHERE t.photo_id = p.id ORDER BY name_key)), '')
			FROM most_gphotos_photo p WHERE p.photo_key = ?`, key).Scan(&id, &city, &lat1, &curTags)
		var lat, lon any
		if pl.ok {
			lat, lon = pl.lat1, pl.lon1
		}
		switch {
		case err == sql.ErrNoRows:
			res, err := tx.ExecContext(ctx, `INSERT INTO most_gphotos_photo (photo_key, title, taken_ts, media_path, city, region,
				country, lat1, lon1, updated_ts) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				key, s.Title, s.Taken*1000, mpath, pl.city, pl.region, pl.country, lat, lon, ts)
			if err != nil {
				return c, err
			}
			id, _ = res.LastInsertId()
			c.New++
		case err != nil:
			return c, err
		case city == pl.city && lat1.Valid == pl.ok && curTags == strings.Join(tags, "|"):
			// The same photo again, in another album folder or a later export.
			c.Unchanged++
			continue
		default:
			if _, err = tx.ExecContext(ctx, `UPDATE most_gphotos_photo SET city = ?, region = ?, country = ?, lat1 = ?, lon1 = ?,
				updated_ts = ? WHERE id = ?`, pl.city, pl.region, pl.country, lat, lon, ts, id); err != nil {
				return c, err
			}
			if _, err = tx.ExecContext(ctx, `DELETE FROM most_gphotos_tag WHERE photo_id = ?`, id); err != nil {
				return c, err
			}
			c.Updated++
		}
		for _, k := range tags {
			if _, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO most_gphotos_tag (photo_id, name_key) VALUES (?, ?)`, id, k); err != nil {
				return c, err
			}
		}
	}
	// A photo takes its media entry's size, from this part or an earlier one.
	if _, err = tx.ExecContext(ctx, `UPDATE most_gphotos_photo SET size = (SELECT m.size FROM most_gphotos_media m WHERE m.path = media_path)
		WHERE size = 0 AND EXISTS (SELECT 1 FROM most_gphotos_media m WHERE m.path = media_path)`); err != nil {
		return c, err
	}
	if err = tx.Commit(); err != nil {
		return c, err
	}
	c.People = len(entries) - c.UnnamedIDs
	if len(entries) > 0 {
		if _, err = w.st.ImportIdentities(ctx, AccountID, store.OriginDirectory, 0, entries); err != nil {
			return c, err
		}
	}
	w.unnamed = 0
	return c, nil
}

// PairCut gives photos whose sidecar name was cut short the size of the one media entry in their
// folder whose name starts with the cut name. It runs once a part is read.
// applyMu serializes the index's writes across parts read at once.
var applyMu sync.Mutex

func (w *Writer) PairCut(ctx context.Context) error {
	applyMu.Lock()
	defer applyMu.Unlock()
	rows, err := w.st.DB.QueryContext(ctx, `SELECT id, media_path FROM most_gphotos_photo WHERE size = 0 AND media_path <> ''`)
	if err != nil {
		return err
	}
	type want struct {
		id   int64
		path string
	}
	var ws []want
	for rows.Next() {
		var x want
		if err = rows.Scan(&x.id, &x.path); err != nil {
			rows.Close()
			return err
		}
		ws = append(ws, x)
	}
	rows.Close()
	for _, x := range ws {
		var n int
		var size int64
		// The prefix range [path, path + U+FFFF): media entries whose path starts with the cut name.
		if err = w.st.DB.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(MAX(size), 0) FROM most_gphotos_media
			WHERE path > ? AND path < ? AND path NOT LIKE '%.json'`, x.path, x.path+"￿").Scan(&n, &size); err != nil {
			return err
		}
		if n == 1 && size > 0 {
			if _, err = w.st.DB.ExecContext(ctx, `UPDATE most_gphotos_photo SET size = ? WHERE id = ?`, size, x.id); err != nil {
				return err
			}
		}
	}
	return nil
}

// Forget deletes the photo index, the parts' progress and the Google Photos identities'
// provenance; identities nobody merged are then removed.
func Forget(ctx context.Context, st *store.Store) error {
	if _, err := st.DB.ExecContext(ctx, `DELETE FROM most_pref WHERE scope = ?`, fetchedScope); err != nil {
		return err
	}
	for _, q := range []string{`DELETE FROM most_gphotos_tag`, `DELETE FROM most_gphotos_photo`, `DELETE FROM most_gphotos_media`,
		`DELETE FROM most_gphotos_resume`, `DELETE FROM most_gphotos_takeout`, `DELETE FROM most_gphotos_part`} {
		if _, err := st.DB.ExecContext(ctx, q); err != nil {
			return err
		}
	}
	_, err := st.RemoveAccountSources(ctx, AccountID, store.OriginDirectory)
	return err
}
