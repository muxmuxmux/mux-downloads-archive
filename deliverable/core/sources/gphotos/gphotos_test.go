package gphotos

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"

	"most/core/people"
	"most/core/sources/devicecontacts"
	"most/core/store"
)

// Fictional fixtures only: Alice Ford, Bob Roe and Carol Diaz, in Vienna and Lisbon.

type entry struct {
	name string
	data []byte
}

func sidecar(title string, taken int64, lat, lon float64, people ...string) []byte {
	var ps []map[string]string
	for _, p := range people {
		ps = append(ps, map[string]string{"name": p})
	}
	doc := map[string]any{
		"title":          title,
		"description":    "",
		"imageViews":     "3",
		"creationTime":   map[string]string{"timestamp": fmt.Sprint(taken + 60), "formatted": "x"},
		"photoTakenTime": map[string]string{"timestamp": fmt.Sprint(taken), "formatted": "x"},
		"geoData":        map[string]float64{"latitude": lat, "longitude": lon, "altitude": 0},
		"geoDataExif":    map[string]float64{"latitude": 0, "longitude": 0},
		"url":            "https://photos.example.com/x",
	}
	if len(ps) > 0 {
		doc["people"] = ps
	}
	b, _ := json.Marshal(doc)
	return b
}

const (
	vienna    = 48.2085
	viennaLon = 16.3721
	lisbon    = 38.7167
	lisbonLon = -9.1333
	t2019     = int64(1562264101) // 4 Jul 2019
	t2026     = int64(1786000000) // Aug 2026
)

func blob(n int) []byte { return bytes.Repeat([]byte{0xAB}, n) }

// library is a small export: four photos and their media, plus album metadata.
func library() []entry {
	dir := "Takeout/Google Photos/Photos from 2019/"
	return []entry{
		{dir + "IMG_0001.jpg", blob(3000)},
		{dir + "IMG_0001.jpg.supplemental-metadata.json", sidecar("IMG_0001.jpg", t2019, vienna, viennaLon, "Alice Ford", "Bob Roe")},
		{dir + "IMG_0002.jpg", blob(2000)},
		{dir + "IMG_0002.jpg.json", sidecar("IMG_0002.jpg", t2019+3600, vienna, viennaLon, "Alice Ford", "Bob Roe", "Carol Diaz")},
		{dir + "IMG_0003(1).jpg", blob(1000)},
		{dir + "IMG_0003.jpg.supplemental-metadata(1).json", sidecar("IMG_0003.jpg", t2026, lisbon, lisbonLon, "Alice Ford")},
		{dir + "IMG_0004.jpg", blob(500)},
		{dir + "IMG_0004.jpg.suppl.json", sidecar("IMG_0004.jpg", t2026+60, 0, 0)},
		{"Takeout/Google Photos/Trip/metadata.json", []byte(`{"title":"Trip","description":"","access":"protected"}`)},
		// The same photo again in an album folder.
		{"Takeout/Google Photos/Trip/IMG_0001.jpg.supplemental-metadata.json", sidecar("IMG_0001.jpg", t2019, vienna, viennaLon, "Alice Ford", "Bob Roe")},
	}
}

func tgz(t *testing.T, es []entry) []byte {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	for _, e := range es {
		if err := tw.WriteHeader(&tar.Header{Name: e.name, Mode: 0o644, Size: int64(len(e.data)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		_, _ = tw.Write(e.data)
	}
	_ = tw.Close()
	_ = zw.Close()
	return buf.Bytes()
}

// zipOf writes a zip. descriptor uses data descriptors (sizes after the data, as streaming
// writers do); otherwise sizes are in each local header. Media are stored, JSON deflated.
func zipOf(t *testing.T, es []entry, descriptor bool) []byte {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range es {
		method := zip.Store
		if IsJSON(e.name) {
			method = zip.Deflate
		}
		if descriptor {
			w, err := zw.CreateHeader(&zip.FileHeader{Name: e.name, Method: method})
			if err != nil {
				t.Fatal(err)
			}
			_, _ = w.Write(e.data)
			continue
		}
		// Raw entries with known sizes: stored, so the compressed size is the size.
		h := &zip.FileHeader{Name: e.name, Method: zip.Store, CRC32: crc32.ChecksumIEEE(e.data),
			CompressedSize64: uint64(len(e.data)), UncompressedSize64: uint64(len(e.data))}
		w, err := zw.CreateRaw(h)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write(e.data)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func newStore(t *testing.T) *store.Store {
	t.Helper()
	db, err := sql.Open("sqlite3", "file:"+filepath.Join(t.TempDir(), "most.db")+"?_foreign_keys=on&_txlock=immediate&_busy_timeout=5000")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	st := store.New(db)
	if err = st.Upgrade(context.Background()); err != nil {
		t.Fatal(err)
	}
	return st
}

type collected struct {
	json  []string
	media map[string]int64
}

func collect() (*collected, Visitor) {
	c := &collected{media: map[string]int64{}}
	return c, Visitor{
		JSON:  func(p string, data []byte) error { c.json = append(c.json, p); return nil },
		Media: func(p string, size int64) { c.media[p] = size },
	}
}

func TestMediaNameOf(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"IMG_1234.jpg.supplemental-metadata.json", "IMG_1234.jpg"},
		{"IMG_1234.jpg.json", "IMG_1234.jpg"},
		{"IMG_1234.jpg.supplemental-metad.json", "IMG_1234.jpg"},
		{"IMG_1234.jpg.suppl.json", "IMG_1234.jpg"},
		{"IMG_1234.jpg.s.json", "IMG_1234.jpg"},
		{"IMG_1234.jpg..json", "IMG_1234.jpg"},
		{"IMG_1234.jpg.supplemental-metadata(1).json", "IMG_1234(1).jpg"},
		{"IMG_1234.jpg(2).json", "IMG_1234(2).jpg"},
		{"PXL_20260801_101010123_very_long_name_cut.json", "PXL_20260801_101010123_very_long_name_cut"},
	} {
		if got, _ := MediaNameOf(c.in); got != c.want {
			t.Errorf("%s: %q, want %q", c.in, got, c.want)
		}
	}
	if _, cut := MediaNameOf("PXL_20260801_101010123_very_long_name_cut.json"); !cut {
		t.Error("a cut media name not reported")
	}
}

func TestParseSidecar(t *testing.T) {
	s, ok := ParseSidecar("a/IMG_0001.jpg.json", sidecar("IMG_0001.jpg", t2019, vienna, viennaLon, "Alice  Ford", "alice ford", "Bob Roe"))
	if !ok || s.Taken != t2019 || !s.HasGeo || len(s.People) != 2 || s.People[0] != "Alice Ford" {
		t.Fatalf("%+v %v", s, ok)
	}
	// 0,0 is no location; geoDataExif stands in when geoData has none.
	raw := []byte(`{"title":"x.jpg","photoTakenTime":{"timestamp":"100"},"geoData":{"latitude":0,"longitude":0},"geoDataExif":{"latitude":38.7,"longitude":-9.1}}`)
	if s, ok = ParseSidecar("x.jpg.json", raw); !ok || !s.HasGeo || s.Lat != 38.7 {
		t.Errorf("exif fallback: %+v", s)
	}
	if s, ok = ParseSidecar("x.jpg.json", sidecar("x.jpg", 100, 0, 0)); !ok || s.HasGeo {
		t.Errorf("0,0: %+v", s)
	}
	for _, other := range []string{`{"title":"Trip","description":""}`, `{"albums":[]}`, `not json`} {
		if _, ok = ParseSidecar("metadata.json", []byte(other)); ok {
			t.Errorf("%s read as a sidecar", other)
		}
	}
}

// failAt is a ReaderAt that fails when anything inside a forbidden range is read.
type failAt struct {
	r      *bytes.Reader
	ranges [][2]int64
	hit    atomic.Bool
}

func (f *failAt) ReadAt(p []byte, off int64) (int, error) {
	for _, rg := range f.ranges {
		if off < rg[1] && off+int64(len(p)) > rg[0] {
			f.hit.Store(true)
			return 0, errors.New("read media bytes")
		}
	}
	return f.r.ReadAt(p, off)
}

// TestZipFileSkipsMedia: a zip read through its central directory never reads a media entry's bytes.
func TestZipFileSkipsMedia(t *testing.T) {
	es := library()
	data := zipOf(t, es, false)
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	fa := &failAt{r: bytes.NewReader(data)}
	for _, f := range zr.File {
		if !IsJSON(f.Name) {
			off, err := f.DataOffset()
			if err != nil {
				t.Fatal(err)
			}
			fa.ranges = append(fa.ranges, [2]int64{off, off + int64(f.CompressedSize64)})
		}
	}
	c, v := collect()
	if err = ReadZipAt(fa, int64(len(data)), v, nil); err != nil {
		t.Fatal(err)
	}
	if fa.hit.Load() {
		t.Error("media bytes were read")
	}
	if len(c.json) != 6 || c.media["Takeout/Google Photos/Photos from 2019/IMG_0001.jpg"] != 3000 {
		t.Errorf("json %d, media %v", len(c.json), c.media)
	}
}

// TestStreams: tgz and both kinds of zip read as streams give the same entries, and media bytes
// never reach the visitor.
func TestStreams(t *testing.T) {
	es := library()
	for name, data := range map[string][]byte{"tgz": tgz(t, es), "zip": zipOf(t, es, false), "zip-descriptor": zipOf(t, es, true)} {
		c, v := collect()
		var maxJSON int
		v2 := v
		v2.JSON = func(p string, d []byte) error {
			if bytes.Contains(d, []byte{0xAB, 0xAB}) {
				t.Errorf("%s: media bytes handed over as JSON", name)
			}
			maxJSON = max(maxJSON, len(d))
			return v.JSON(p, d)
		}
		if err := ReadStream(bytes.NewReader(data), v2); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(c.json) != 6 || len(c.media) != 4 || c.media["Takeout/Google Photos/Photos from 2019/IMG_0003(1).jpg"] != 1000 {
			t.Errorf("%s: json %v, media %v", name, c.json, c.media)
		}
		if maxJSON > 2000 {
			t.Errorf("%s: a JSON entry of %d bytes", name, maxJSON)
		}
	}
	if err := ReadStream(strings.NewReader("<html>Sign in</html>"), Visitor{}); !errors.Is(err, ErrNotArchive) {
		t.Errorf("an HTML page: %v", err)
	}
}

func importBytes(t *testing.T, st *store.Store, name string, data []byte) (*Part, Counts) {
	t.Helper()
	f, err := os.Create(filepath.Join(t.TempDir(), name))
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.Write(data)
	_, _ = f.Seek(0, io.SeekStart)
	p, c, err := ImportFile(context.Background(), st, f, name, OriginFile, nil, nil)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return p, c
}

func count(t *testing.T, st *store.Store, q string, args ...any) int {
	t.Helper()
	var n int
	if err := st.DB.QueryRow(q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestImport: people, places and the photo index from one archive, and the same archive twice
// changes nothing.
func TestImport(t *testing.T) {
	st := newStore(t)
	data := tgz(t, library())
	p, c := importBytes(t, st, "takeout-20261124T010203Z-001.tgz", data)
	if p.State != StateDone || c.Sidecars != 5 || c.New != 4 || c.Unchanged != 1 || c.Skipped != 1 || c.People != 3 || c.WithGeo != 4 {
		t.Fatalf("part %+v counts %+v", p, c)
	}
	if n := count(t, st, `SELECT COUNT(*) FROM most_gphotos_photo`); n != 4 {
		t.Errorf("%d photos", n)
	}
	var city, country string
	var size int64
	if err := st.DB.QueryRow(`SELECT city, country, size FROM most_gphotos_photo WHERE title = 'IMG_0003.jpg'`).Scan(&city, &country, &size); err != nil {
		t.Fatal(err)
	}
	if city != "Lisbon" || country != "PT" || size != 1000 {
		t.Errorf("IMG_0003: %s %s %d", city, country, size)
	}
	// Coarse location only: a tenth of a degree.
	var lat float64
	_ = st.DB.QueryRow(`SELECT lat1 FROM most_gphotos_photo WHERE title = 'IMG_0001.jpg'`).Scan(&lat)
	if lat != 48.2 {
		t.Errorf("lat1 %v", lat)
	}
	if n := count(t, st, `SELECT COUNT(*) FROM most_gphotos_photo WHERE lat1 IS NULL AND city = ''`); n != 1 {
		t.Errorf("%d photos without a place", n)
	}
	// One identity per name, with photo provenance.
	if n := count(t, st, `SELECT COUNT(*) FROM most_identity i JOIN most_identity_source s ON s.identity_id = i.id
		WHERE i.network = 'gphotos' AND s.relation = 'photo' AND s.account_id = ?`, AccountID); n != 3 {
		t.Errorf("%d identities", n)
	}
	var name string
	_ = st.DB.QueryRow(`SELECT display_name FROM most_identity WHERE network = 'gphotos' AND native_id = 'alice ford'`).Scan(&name)
	if name != "Alice Ford" {
		t.Errorf("name %q", name)
	}
	if n := count(t, st, `SELECT COUNT(*) FROM most_gphotos_tag`); n != 6 {
		t.Errorf("%d tags", n)
	}

	before := snapshot(t, st)
	_, c = importBytes(t, st, "takeout-20261124T010203Z-001.tgz", data)
	if c.New != 0 || c.Updated != 0 || c.Unchanged != 5 {
		t.Errorf("second import: %+v", c)
	}
	if after := snapshot(t, st); after != before {
		t.Errorf("the second import changed the index:\n%s\n%s", before, after)
	}

	// A monthly "new and updated" export: Carol tagged in IMG_0001, one new photo.
	dir := "Takeout/Google Photos/Photos from 2019/"
	upd := []entry{
		{dir + "IMG_0001.jpg.supplemental-metadata.json", sidecar("IMG_0001.jpg", t2019, vienna, viennaLon, "Alice Ford", "Bob Roe", "Carol Diaz")},
		{dir + "IMG_0005.jpg.supplemental-metadata.json", sidecar("IMG_0005.jpg", t2026+600, lisbon, lisbonLon, "Bob Roe")},
	}
	_, c = importBytes(t, st, "takeout-20261224T010203Z-001.zip", zipOf(t, upd, false))
	if c.New != 1 || c.Updated != 1 {
		t.Errorf("update: %+v", c)
	}
	if n := count(t, st, `SELECT COUNT(*) FROM most_gphotos_tag t JOIN most_gphotos_photo p ON p.id = t.photo_id WHERE p.title = 'IMG_0001.jpg'`); n != 3 {
		t.Errorf("IMG_0001 has %d tags", n)
	}

	if err := Forget(context.Background(), st); err != nil {
		t.Fatal(err)
	}
	if n := count(t, st, `SELECT COUNT(*) FROM most_gphotos_photo`) + count(t, st, `SELECT COUNT(*) FROM most_identity WHERE network = 'gphotos'`); n != 0 {
		t.Errorf("%d rows left after Forget", n)
	}
}

func snapshot(t *testing.T, st *store.Store) string {
	rows, err := st.DB.Query(`SELECT p.photo_key, p.city, p.size, COALESCE(group_concat(t.name_key), '') FROM most_gphotos_photo p
		LEFT JOIN most_gphotos_tag t ON t.photo_id = p.id GROUP BY p.id ORDER BY p.photo_key`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var k, c, tags string
		var s int64
		_ = rows.Scan(&k, &c, &s, &tags)
		out = append(out, fmt.Sprint(k, c, s, tags))
	}
	return strings.Join(out, "\n")
}

// TestMultiPart: a sidecar in one part and its media in the next; and a cut sidecar name.
func TestMultiPart(t *testing.T) {
	st := newStore(t)
	dir := "Takeout/Google Photos/Photos from 2026/"
	long := "PXL_20260801_101010123_PORTRAIT_very_long_name.jpg"
	p1 := []entry{
		{dir + "IMG_0100.jpg.supplemental-metadata.json", sidecar("IMG_0100.jpg", t2026, vienna, viennaLon, "Alice Ford")},
		{dir + "PXL_20260801_101010123_PORTRAIT_very_l.json", sidecar(long, t2026+5, vienna, viennaLon, "Bob Roe")},
	}
	p2 := []entry{{dir + "IMG_0100.jpg", blob(777)}, {dir + long, blob(888)}}
	if _, c := importBytes(t, st, "takeout-x-001.tgz", tgz(t, p1)); c.New != 2 {
		t.Fatalf("part 1: %+v", c)
	}
	if n := count(t, st, `SELECT COUNT(*) FROM most_gphotos_photo WHERE size > 0`); n != 0 {
		t.Errorf("%d sizes before the media part", n)
	}
	importBytes(t, st, "takeout-x-002.zip", zipOf(t, p2, true))
	var a, b int64
	_ = st.DB.QueryRow(`SELECT size FROM most_gphotos_photo WHERE title = 'IMG_0100.jpg'`).Scan(&a)
	_ = st.DB.QueryRow(`SELECT size FROM most_gphotos_photo WHERE title = ?`, long).Scan(&b)
	if a != 777 || b != 888 {
		t.Errorf("sizes %d %d", a, b)
	}
	if n := count(t, st, `SELECT COUNT(*) FROM most_gphotos_part WHERE state = 'done'`); n != 2 {
		t.Errorf("%d parts done", n)
	}
}

// TestTruncatedPart: a part cut short keeps what was read and fails.
func TestTruncatedPart(t *testing.T) {
	st := newStore(t)
	data := tgz(t, library())
	f, _ := os.Create(filepath.Join(t.TempDir(), "takeout-cut-001.tgz"))
	_, _ = f.Write(data[:len(data)*2/3])
	_, _ = f.Seek(0, io.SeekStart)
	p, _, err := ImportFile(context.Background(), st, f, "takeout-cut-001.tgz", OriginFolder, nil, nil)
	if err == nil || p.State != StateFailed {
		t.Fatalf("%+v %v", p, err)
	}
}

// TestSuggestionsOnly: a Google Photos name is suggested against a contact card and a chat
// identity with the same name, never merged, even when the card's full name is unique.
func TestSuggestionsOnly(t *testing.T) {
	ctx := context.Background()
	st := newStore(t)
	if _, err := devicecontacts.Sync(ctx, devicecontacts.Options{Network: "androidcontacts", Store: st}, "", []devicecontacts.Contact{
		{Key: "device/1", Name: "Alice Ford", Phones: []string{"+16135550101"}},
	}); err != nil {
		t.Fatal(err)
	}
	importBytes(t, st, "takeout-s-001.tgz", tgz(t, library()))
	e := people.NewEngine(st)
	if _, err := e.Recompute(ctx); err != nil {
		t.Fatal(err)
	}
	var card, photo int64
	_ = st.DB.QueryRow(`SELECT pi.person_id FROM most_person_identity pi JOIN most_identity i ON i.id = pi.identity_id
		WHERE i.network = 'androidcontacts'`).Scan(&card)
	_ = st.DB.QueryRow(`SELECT pi.person_id FROM most_person_identity pi JOIN most_identity i ON i.id = pi.identity_id
		WHERE i.network = 'gphotos' AND i.native_id = 'alice ford'`).Scan(&photo)
	if card == 0 || photo == 0 || card == photo {
		t.Fatalf("card %d and photo %d: merged by name", card, photo)
	}
	found := false
	for _, s := range e.Suggestions() {
		ids := []int64{s.PersonIDs[0], s.PersonIDs[1]}
		sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
		want := []int64{min(card, photo), max(card, photo)}
		if ids[0] == want[0] && ids[1] == want[1] {
			found = true
		}
		// Two Google Photos names are never suggested together.
		var n int
		_ = st.DB.QueryRow(`SELECT COUNT(*) FROM most_person_identity pi JOIN most_identity i ON i.id = pi.identity_id
			WHERE i.network = 'gphotos' AND pi.person_id IN (?, ?)`, s.PersonIDs[0], s.PersonIDs[1]).Scan(&n)
		if n > 1 {
			t.Errorf("two Google Photos names suggested: %+v", s)
		}
	}
	if !found {
		t.Errorf("no suggestion between the card and the Google Photos name: %+v", e.Suggestions())
	}
}

func TestParseExport(t *testing.T) {
	text := "Your Google data is ready\nThis archive will be available until December 1, 2026.\n" +
		"Download part 1: https://takeout.google.com/settings/takeout/download?j=abc123&i=0&user=42\n" +
		"Download part 2: https://takeout.google.com/settings/takeout/download?j=abc123&i=1&user=42\n"
	html := `<a href="https://takeout.google.com/settings/takeout/download?j=abc123&amp;i=1&amp;user=42">2</a>`
	ts := time.Date(2026, 11, 24, 1, 2, 3, 0, time.UTC)
	e, ok := ParseExport("noreply@google.com", "Your Google data is ready to download", text, html, ts)
	if !ok || e.ID != "abc123" || e.Parts != 2 || !strings.Contains(e.Links[1], "i=1") {
		t.Fatalf("%+v %v", e, ok)
	}
	if got := time.UnixMilli(e.Expires).UTC(); got.Month() != 12 || got.Day() != 1 {
		t.Errorf("expires %v", got)
	}
	if _, ok = ParseExport("someone@example.com", "Your Google data is ready", text, "", ts); ok {
		t.Error("an email not from Takeout")
	}
	if _, ok = ParseExport("noreply@google.com", "Your Google data is ready", "https://example.com/download?j=1&i=0", "", ts); ok {
		t.Error("a link to another host")
	}
}

// TestParseManageExport: the current email links only the export's Manage page, through Google's
// account chooser, and says until when the files can be downloaded; it lists no parts.
func TestParseManageExport(t *testing.T) {
	text := "Your account, your data.\nWe&#39;ve finished creating a copy of the Google data you requested on\n" +
		"November 25, 2026. You can download your files until December 2, 2026.\nYour download will contain data from:\nGoogle Photos\n" +
		"Manage Google Takeout request\n(https://accounts.google.com/AccountChooser?continue=https://takeout.google.com/manage/archive/" +
		"0a1b2c3d-fake-archive-id&amp;Email=alice@example.com)\n" +
		"Learn more (https://support.google.com/accounts/answer/3024190) about how\n"
	ts := time.Date(2026, 11, 25, 6, 0, 0, 0, time.UTC)
	e, ok := ParseExport("noreply@google.com", "Your Google data is ready to download", text, "", ts)
	if !ok || e.ID != "0a1b2c3d-fake-archive-id" || e.Parts != 0 || len(e.Links) != 1 ||
		e.Links[0] != "https://takeout.google.com/manage/archive/0a1b2c3d-fake-archive-id" || e.Manage != e.Links[0] {
		t.Fatalf("%+v %v", e, ok)
	}
	if got := time.UnixMilli(e.Expires).UTC(); got.Month() != 12 || got.Day() != 2 {
		t.Errorf("expires %v", got)
	}
	// The "scheduled" and "started" emails are not exports ready to download.
	for _, subject := range []string{"We've scheduled your Google data download", "Your Google data download has started"} {
		if _, ok = ParseExport("noreply@google.com", subject, text, "", ts); ok {
			t.Errorf("%q read as ready", subject)
		}
	}
	for _, c := range []struct{ in, kind, id string }{
		{"https://takeout.google.com/manage/archive/abc-1?hl=en", "manage", "abc-1"},
		{"https://accounts.google.com/AccountChooser?continue=https%3A%2F%2Ftakeout.google.com%2Fmanage%2Farchive%2Fabc-2", "manage", "abc-2"},
		{"https://takeout.google.com/settings/takeout/download?j=job-3&i=2&user=1", "download", "job-3"},
		{"https://takeout.google.com.example.com/manage/archive/x", "", ""},
		{"http://takeout.google.com/manage/archive/x", "", ""},
	} {
		_, kind, id, _, _ := TakeoutLink(c.in)
		if kind != c.kind || id != c.id {
			t.Errorf("%s: %s %s", c.in, kind, id)
		}
	}
}

func TestLocalAndAvatars(t *testing.T) {
	ctx := context.Background()
	st := newStore(t)
	importBytes(t, st, "takeout-l-001.tgz", tgz(t, library()))
	n, err := MatchLocal(ctx, st, []LocalImage{
		{ID: "1", URI: "content://media/1", Name: "IMG_0001.jpg", Size: 3000, Taken: t2019 * 1000},
		{ID: "3", URI: "content://media/3", Name: "img_0003(1).jpg", Size: 1, Taken: t2026*1000 + 1500},
		{ID: "9", URI: "content://media/9", Name: "IMG_0002.jpg", Size: 1, Taken: 5},
	})
	if err != nil || n != 2 {
		t.Fatalf("matched %d %v", n, err)
	}
	e := people.NewEngine(st)
	if _, err = e.Recompute(ctx); err != nil {
		t.Fatal(err)
	}
	var alice int64
	_ = st.DB.QueryRow(`SELECT pi.person_id FROM most_person_identity pi JOIN most_identity i ON i.id = pi.identity_id
		WHERE i.network = 'gphotos' AND i.native_id = 'alice ford'`).Scan(&alice)
	list, err := Avatars(ctx, st, alice)
	// IMG_0003 is Alice alone and on the phone, so it comes first; IMG_0001 has Bob too and
	// follows as a group photo.
	if err != nil || len(list) != 2 || list[0].URI != "content://media/3" || list[0].City != "Lisbon" || list[0].Tagged != 1 ||
		list[1].URI != "content://media/1" || list[1].Tagged < 2 {
		t.Errorf("%+v %v", list, err)
	}
	gallery, _, err := PersonPhotos(ctx, st, alice, 60)
	if err != nil || len(gallery) == 0 {
		t.Fatalf("person gallery %v", err)
	}
	for _, photo := range gallery {
		if photo.ID == 0 || photo.Source != takeoutPhotoSource {
			t.Error("person gallery must identify each indexed Takeout entry")
		}
	}
}

// fakeTakeout serves an archive that needs a cookie, honours Range, and cuts the first answer
// half-way.
type fakeTakeout struct {
	data   []byte
	cut    atomic.Bool
	ranges atomic.Int32
	hits   atomic.Int32
	html   bool
}

func (f *fakeTakeout) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.hits.Add(1)
	if c, err := r.Cookie("SID"); err != nil || c.Value != "s3cret" {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html>Sign in</html>"))
		return
	}
	if r.Header.Get("Range") != "" {
		f.ranges.Add(1)
	}
	if !f.cut.Swap(true) {
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("Content-Length", fmt.Sprint(len(f.data)))
		w.Header().Set("Content-Type", "application/x-gtar")
		_, _ = w.Write(f.data[:len(f.data)/2])
		if fl, ok := w.(http.Flusher); ok {
			fl.Flush()
		}
		panic(http.ErrAbortHandler)
	}
	http.ServeContent(w, r, "takeout.tgz", time.Time{}, bytes.NewReader(f.data))
}

func listFiles(t *testing.T, dir string) []string {
	var out []string
	_ = filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			out = append(out, p)
		}
		return nil
	})
	sort.Strings(out)
	return out
}

// TestDownload: a download with cookies, cut half-way and resumed with Range, reads every sidecar
// and writes no file.
func TestDownload(t *testing.T) {
	st := newStore(t)
	// Larger media so the cut falls inside the archive.
	es := library()
	es = append(es, entry{"Takeout/Google Photos/Photos from 2019/VID_0001.mp4", blob(400_000)})
	fake := &fakeTakeout{data: tgz(t, es)}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	cwd, _ := os.Getwd()
	before := listFiles(t, cwd)
	d := &Downloader{Store: st, Net: &NetState{}, WifiOnly: func() bool { return true }, Backoff: []time.Duration{time.Millisecond, time.Millisecond}}
	p, c, err := d.Download(context.Background(), Request{URL: srv.URL + "/download", Name: "takeout-d-001.tgz", Size: int64(len(fake.data)),
		ExportID: "abc", Index: 0, Cookies: map[string]string{srv.URL: "SID=s3cret; HSID=x"}, UserAgent: "test"})
	if err != nil || p.State != StateDone || c.New != 4 {
		t.Fatalf("%+v %+v %v", p, c, err)
	}
	if fake.ranges.Load() != 1 {
		t.Errorf("%d range requests", fake.ranges.Load())
	}
	if files := listFiles(t, tmp); len(files) != 0 {
		t.Errorf("files written: %v", files)
	}
	if after := listFiles(t, cwd); strings.Join(after, ",") != strings.Join(before, ",") {
		t.Errorf("files appeared beside the package: %v", after)
	}
	if n := count(t, st, `SELECT COUNT(*) FROM most_gphotos_part WHERE export_id = 'abc' AND state = 'done'`); n != 1 {
		t.Errorf("%d parts", n)
	}
}

// TestDownloadSignIn: without the cookie the server answers a sign-in page.
func TestDownloadSignIn(t *testing.T) {
	st := newStore(t)
	fake := &fakeTakeout{data: tgz(t, library())}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	d := &Downloader{Store: st, Net: &NetState{}, Backoff: []time.Duration{time.Millisecond}}
	p, _, err := d.Download(context.Background(), Request{URL: srv.URL, Name: "takeout-e-001.tgz", Cookies: map[string]string{srv.URL: "SID=wrong"}})
	if !errors.Is(err, ErrSignIn) || p.State != StateSignIn {
		t.Fatalf("%+v %v", p, err)
	}
	if strings.Contains(p.Error, srv.URL) || strings.Contains(p.Error, "wrong") {
		t.Errorf("the error carries the URL or cookie: %q", p.Error)
	}
}

// TestDownloadWaitsForWifi: on a metered network with Wi-Fi only on, nothing is fetched until the
// network is unmetered.
func TestDownloadWaitsForWifi(t *testing.T) {
	st := newStore(t)
	fake := &fakeTakeout{data: tgz(t, library())}
	fake.cut.Store(true)
	srv := httptest.NewServer(fake)
	defer srv.Close()
	net := &NetState{}
	net.Set(true)
	d := &Downloader{Store: st, Net: net, WifiOnly: func() bool { return true }}
	done := make(chan error, 1)
	go func() {
		_, _, err := d.Download(context.Background(), Request{URL: srv.URL, Name: "takeout-w-001.tgz", Cookies: map[string]string{srv.URL: "SID=s3cret"}})
		done <- err
	}()
	time.Sleep(100 * time.Millisecond)
	if fake.hits.Load() != 0 {
		t.Fatal("fetched on a metered network")
	}
	net.Set(false)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("never resumed")
	}
}
