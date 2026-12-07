package graph

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"math"
	"strings"
)

// Exact addresses (graph.md "Exact addresses"): contacts' street addresses placed by the phone's
// geocoder, while the user has turned it on. The core keeps one result per distinct address,
// keyed by a hash of its normalised text; the app does the lookups. Addresses and points are never
// logged.

// SourceGeocode is the Find exact addresses on the map switch.
const SourceGeocode = "geocode"

func init() {
	Sources = append(Sources, Source{ID: SourceGeocode, Name: "Find exact addresses on the map", Group: "Location",
		Reads: "The street addresses on your phone contacts. Each address's text, never a name, is sent once to your phone's " +
			"geocoding service (Google, through Google Play services), only on Wi-Fi. The points found stay on this phone.",
		Gives: "People at their own address on the Map's closer zooms, instead of their city.",
		Class: "green", Handling: "ingest", Hosts: []string{"Android's Geocoder (Google, through Google Play services)"},
		Needs: "Nothing", DefaultOn: false, Stored: true})
}

// GeocodeBatch is the most addresses handed out at once (graph.md "In the background, gently").
const GeocodeBatch = 10

// GeocodeRequest is one address to look up.
type GeocodeRequest struct {
	Key     string `json:"key"`
	Address string `json:"address"`
}

// GeocodeResult is one lookup's answer: found with a point, or not found. A failed lookup is
// never reported, so it is tried again later.
type GeocodeResult struct {
	Key   string  `json:"key"`
	Found bool    `json:"found"`
	Lat   float64 `json:"lat"`
	Lon   float64 `json:"lon"`
}

// GeocodeStatus is what the Map needs to ask once and the settings to show progress.
type GeocodeStatus struct {
	Enabled bool `json:"enabled"`
	// Asked is true once the user answered the Map's question or set the switch.
	Asked bool `json:"asked"`
	// Addresses counts the distinct street addresses that could be looked up.
	Addresses int `json:"addresses"`
	// Found counts those placed exactly; Pending those not looked up yet.
	Found   int `json:"found"`
	Pending int `json:"pending"`
}

// NormalizeAddress folds an address's text so the same address written a little differently gives
// the same key: lowercase, line breaks and semicolons as commas, whitespace collapsed, each
// comma-separated part trimmed and empty parts dropped.
func NormalizeAddress(s string) string {
	s = strings.ToLower(s)
	s = strings.NewReplacer("\r\n", ",", "\n", ",", "\r", ",", ";", ",").Replace(s)
	var parts []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.Join(strings.Fields(p), " "); p != "" {
			parts = append(parts, p)
		}
	}
	return strings.Join(parts, ", ")
}

// AddressKey is the cache key of an address: the SHA-256 of its normalised text, in hex.
func AddressKey(address string) string {
	sum := sha256.Sum256([]byte(NormalizeAddress(address)))
	return hex.EncodeToString(sum[:])
}

// geocodeQuery is the text to look up for an address claim, or "" when it holds no more than a
// city (with its region and country), which the gazetteer already places.
func geocodeQuery(c *claim) string {
	f := strings.TrimSpace(c.str("formatted"))
	if f == "" {
		return ""
	}
	known := map[string]bool{}
	for _, k := range []string{"city", "region", "country"} {
		if v := NormalizeAddress(c.str(k)); v != "" {
			known[v] = true
		}
	}
	norm := NormalizeAddress(f)
	for _, part := range strings.Split(norm, ", ") {
		if !known[part] {
			// A street, a postcode or more: the text as written, on one line.
			return strings.Join(strings.Fields(strings.NewReplacer("\r\n", ", ", "\n", ", ", "\r", ", ").Replace(f)), " ")
		}
	}
	return ""
}

// geocodeWanted lists the distinct addresses of shown people that can be looked up, by key, in a
// stable order.
func (g *Graph) geocodeWanted(ctx context.Context) ([]GeocodeRequest, error) {
	hidden, err := g.hiddenAnchors(ctx)
	if err != nil {
		return nil, err
	}
	hs, _, err := g.homes(ctx, hidden)
	if err != nil {
		return nil, err
	}
	var out []GeocodeRequest
	seen := map[string]bool{}
	for _, h := range hs {
		if h.query == "" {
			continue
		}
		k := AddressKey(h.query)
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, GeocodeRequest{Key: k, Address: h.query})
	}
	return out, nil
}

type geoPoint struct{ lat, lon float64 }

// geocodeCache reads every stored result: found ones with their point, not-found ones as nil.
func geocodeCache(ctx context.Context, db *sql.DB, keys ...string) (map[string]*geoPoint, error) {
	query := `SELECT key, found, lat, lon FROM g_geocode`
	var args []any
	if keys != nil {
		if len(keys) == 0 {
			return nil, nil
		}
		query += " WHERE key IN (" + placeholders(len(keys)) + ")"
		for _, key := range keys {
			args = append(args, key)
		}
	}
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]*geoPoint{}
	for rows.Next() {
		var k string
		var found bool
		var lat, lon float64
		if err := rows.Scan(&k, &found, &lat, &lon); err != nil {
			return nil, err
		}
		if found {
			out[k] = &geoPoint{lat, lon}
		} else {
			out[k] = nil
		}
	}
	return out, rows.Err()
}

// GeocodePending hands out up to limit addresses not looked up yet, and deletes the results no
// current address needs any more (an address that changed is a new key). Empty while the switch
// is off.
func (g *Graph) GeocodePending(ctx context.Context, limit int) ([]GeocodeRequest, error) {
	out := []GeocodeRequest{}
	if g.State() != StateOn || !g.SourceOn(ctx, SourceGeocode) || !g.SourceOn(ctx, SourceContacts) {
		return out, nil
	}
	db, err := g.conn(true)
	if err != nil {
		return out, nil
	}
	wanted, err := g.geocodeWanted(ctx)
	if err != nil {
		return nil, err
	}
	cache, err := geocodeCache(ctx, db)
	if err != nil {
		return nil, err
	}
	live := map[string]bool{}
	for _, w := range wanted {
		live[w.Key] = true
		if _, done := cache[w.Key]; !done && (limit <= 0 || len(out) < limit) {
			out = append(out, w)
		}
	}
	for k := range cache {
		if !live[k] {
			if _, err := db.ExecContext(ctx, `DELETE FROM g_geocode WHERE key = ?`, k); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

// GeocodePut keeps lookup results, at full precision (a contact's own address). Results for
// addresses no contact has, and points outside the world, are ignored.
func (g *Graph) GeocodePut(ctx context.Context, results []GeocodeResult) error {
	if g.State() != StateOn || !g.SourceOn(ctx, SourceGeocode) {
		return nil
	}
	db, err := g.conn(true)
	if err != nil {
		return err
	}
	wanted, err := g.geocodeWanted(ctx)
	if err != nil {
		return err
	}
	live := map[string]bool{}
	for _, w := range wanted {
		live[w.Key] = true
	}
	changed := false
	for _, r := range results {
		if !live[r.Key] {
			continue
		}
		if r.Found && (math.IsNaN(r.Lat) || math.IsNaN(r.Lon) || r.Lat < -90 || r.Lat > 90 || r.Lon < -180 || r.Lon > 180 ||
			(r.Lat == 0 && r.Lon == 0)) {
			r.Found = false
		}
		if !r.Found {
			r.Lat, r.Lon = 0, 0
		}
		if _, err := db.ExecContext(ctx, `INSERT INTO g_geocode (key, found, lat, lon, ts) VALUES (?, ?, ?, ?, ?)
			ON CONFLICT (key) DO UPDATE SET found = excluded.found, lat = excluded.lat, lon = excluded.lon, ts = excluded.ts`,
			r.Key, r.Found, r.Lat, r.Lon, g.now().UnixMilli()); err != nil {
			return err
		}
		changed = true
	}
	if changed {
		g.gen.Add(1) // the map shows the new points
	}
	return nil
}

// geocodedPoints are the found points by key, empty while the switch is off.
func (g *Graph) geocodedPoints(ctx context.Context, keys ...string) map[string]*geoPoint {
	if !g.SourceOn(ctx, SourceGeocode) {
		return nil
	}
	db, err := g.conn(true)
	if err != nil {
		return nil
	}
	c, err := geocodeCache(ctx, db, keys...)
	if err != nil {
		return nil
	}
	return c
}

// mapGeocodePreferences reads the exact-address gate without scanning eligible addresses.
func (g *Graph) mapGeocodePreferences(ctx context.Context) GeocodeStatus {
	st := GeocodeStatus{}
	db, err := g.conn(true)
	if err != nil {
		return st
	}
	st.Enabled = g.SourceOn(ctx, SourceGeocode)
	v, _ := metaGet(ctx, db, "source/"+SourceGeocode)
	asked, _ := metaGet(ctx, db, "geocode/asked")
	st.Asked = v != "" || asked != ""
	return st
}

// GeocodeState reports the switch, whether the user answered, and progress.
func (g *Graph) GeocodeState(ctx context.Context) GeocodeStatus {
	st := g.mapGeocodePreferences(ctx)
	db, err := g.conn(true)
	if err != nil {
		return st
	}
	if !g.SourceOn(ctx, SourceContacts) {
		return st
	}
	wanted, err := g.geocodeWanted(ctx)
	if err != nil {
		return st
	}
	cache, _ := geocodeCache(ctx, db)
	st.Addresses = len(wanted)
	for _, w := range wanted {
		p, done := cache[w.Key]
		switch {
		case !done:
			st.Pending++
		case p != nil:
			st.Found++
		}
	}
	return st
}

// AnswerGeocode records the user's answer to the Map's question: it sets the switch and the
// question is never asked again.
func (g *Graph) AnswerGeocode(ctx context.Context, on bool) error {
	db, err := g.conn(false)
	if err != nil {
		return err
	}
	if err := metaSet(ctx, db, "geocode/asked", "yes"); err != nil {
		return err
	}
	return g.SetSourceOn(ctx, SourceGeocode, on)
}

// clearGeocodes deletes every lookup result: turning the switch off or forgetting the source.
func clearGeocodes(ctx context.Context, db execer) error {
	_, err := db.ExecContext(ctx, `DELETE FROM g_geocode`)
	return err
}
