package gphotos

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"math/rand"
	"most/core/sources/exports"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"most/core/store"
)

// A Takeout-like server for a .zip part that needs a cookie and may serve byte ranges; it counts
// the body bytes it sends.
type zipServer struct {
	data   []byte
	ranges bool
	sent   atomic.Int64
	hits   atomic.Int32
	// hook, when set, runs before each answer.
	hook func(n int32)
}

type countingWriter struct {
	http.ResponseWriter
	n *atomic.Int64
}

func (w countingWriter) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p)
	w.n.Add(int64(n))
	return n, err
}

func (z *zipServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	n := z.hits.Add(1)
	if z.hook != nil {
		z.hook(n)
	}
	if c, err := r.Cookie("SID"); err != nil || c.Value != "s3cret" {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html>Sign in</html>"))
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	cw := countingWriter{w, &z.sent}
	if z.ranges {
		http.ServeContent(cw, r, "takeout.zip", time.Time{}, bytes.NewReader(z.data))
		return
	}
	// No ranges: every answer is the whole part, whatever was asked.
	w.Header().Set("Content-Length", fmt.Sprint(len(z.data)))
	_, _ = cw.Write(z.data)
}

// photoZip is a part of n photos, each a media entry of mediaSize incompressible bytes followed by
// its deflated sidecar, as Takeout lays them out, plus pad empty entries.
func photoZip(t *testing.T, n, mediaSize, pad int) []byte {
	t.Helper()
	rnd := rand.New(rand.NewSource(7))
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	people := []string{"Alice Ford", "Bob Roe"}
	for i := 0; i < n; i++ {
		dir := fmt.Sprintf("Takeout/Google Photos/Photos from %d/", 2010+i%10)
		name := fmt.Sprintf("IMG_%05d.jpg", i)
		media := make([]byte, mediaSize)
		rnd.Read(media)
		h := &zip.FileHeader{Name: dir + name, Method: zip.Store, CRC32: crc32.ChecksumIEEE(media),
			CompressedSize64: uint64(len(media)), UncompressedSize64: uint64(len(media))}
		w, err := zw.CreateRaw(h)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write(media)
		lat, lon := vienna, viennaLon
		if i%3 == 0 {
			lat, lon = lisbon, lisbonLon
		}
		sw, err := zw.CreateHeader(&zip.FileHeader{Name: dir + name + ".supplemental-metadata.json", Method: zip.Deflate})
		if err != nil {
			t.Fatal(err)
		}
		_, _ = sw.Write(sidecar(name, t2019+int64(i)*60, lat, lon, people[i%2]))
	}
	for i := 0; i < pad; i++ {
		w, err := zw.CreateRaw(&zip.FileHeader{Name: fmt.Sprintf("Takeout/Google Photos/Pad/p%06d.txt", i), Method: zip.Store})
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write(nil)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// indexDump is the photo index as text, to compare two imports.
func indexDump(t *testing.T, st *store.Store) string {
	t.Helper()
	rows, err := st.DB.Query(`SELECT p.photo_key, p.title, p.taken_ts, p.size, p.media_path, p.city,
		COALESCE((SELECT GROUP_CONCAT(name_key, '|') FROM (SELECT name_key FROM most_gphotos_tag WHERE photo_id = p.id ORDER BY name_key)), '')
		FROM most_gphotos_photo p ORDER BY p.photo_key`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var b strings.Builder
	for rows.Next() {
		var key, title, path, city, tags string
		var taken, size int64
		if err := rows.Scan(&key, &title, &taken, &size, &path, &city, &tags); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&b, "%s %s %d %d %s %s %s\n", key, title, taken, size, path, city, tags)
	}
	return b.String()
}

func zipDownload(t *testing.T, data []byte, ranges bool) (*Downloader, *Part, *zipServer) {
	t.Helper()
	z := &zipServer{data: data, ranges: ranges}
	srv := httptest.NewServer(z)
	t.Cleanup(srv.Close)
	d, _ := newDownloader(t)
	p, _, err := d.Download(context.Background(), request(srv.URL, "takeout-z-001.zip"))
	if err != nil || p.State != StateDone {
		t.Fatalf("ranges=%v: %+v %v", ranges, p, err)
	}
	return d, p, z
}

// TestSidecarRanges: with Range, a .zip part's sidecars are fetched alone, a small fraction of the
// part, and the index is the same as reading the whole part as a stream.
func TestSidecarRanges(t *testing.T) {
	data := photoZip(t, 300, 64<<10, 0)
	dr, pr, zr := zipDownload(t, data, true)
	if pr.Mode != ModeRanges {
		t.Fatalf("mode %q", pr.Mode)
	}
	if sent := zr.sent.Load(); sent*20 > int64(len(data)) || pr.Fetched != sent {
		t.Errorf("fetched %d (server sent %d) of %d", pr.Fetched, sent, len(data))
	}
	if pr.Sidecars != 300 || pr.SidecarsTotal != 300 || pr.Size != int64(len(data)) {
		t.Errorf("part %+v", pr)
	}
	ds, ps, zs := zipDownload(t, data, false)
	if ps.Mode != ModeStream || zs.sent.Load() < int64(len(data)) {
		t.Errorf("fallback: mode %q, sent %d of %d", ps.Mode, zs.sent.Load(), len(data))
	}
	a, b := indexDump(t, dr.Store), indexDump(t, ds.Store)
	if a != b || count(t, dr.Store, `SELECT COUNT(*) FROM most_gphotos_photo`) != 300 {
		t.Errorf("ranges and stream differ:\n%.400s\n---\n%.400s", a, b)
	}
	if n := count(t, dr.Store, `SELECT COUNT(*) FROM most_gphotos_photo WHERE size = ?`, 64<<10); n != 300 {
		t.Errorf("%d photos with their media size", n)
	}
}

// TestStreamProgressWhileReading: a streamed part saves and reports its progress from the reading
// goroutine (each batch) while the fetching goroutine moves its bytes; under -race every save
// sees a consistent part and the callback gets its own copy.
func TestStreamProgressWhileReading(t *testing.T) {
	data := photoZip(t, 1600, 4<<10, 0)
	z := &zipServer{data: data}
	srv := httptest.NewServer(z)
	defer srv.Close()
	d, _ := newDownloader(t)
	var mu sync.Mutex
	var seen []*Part
	batches := 0
	d.Progress = func(p *Part) {
		if p == nil {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		seen = append(seen, p)
		if p.State == StateReading && p.Sidecars > 0 {
			batches++
		}
		if p.Size > 0 && p.Bytes > p.Size || p.Sidecars > 1600 || p.Fetched < 0 {
			t.Errorf("inconsistent progress %+v", *p)
		}
	}
	p, _, err := d.Download(context.Background(), request(srv.URL, "takeout-z-001.zip"))
	if err != nil || p.State != StateDone || p.Mode != ModeStream || p.Sidecars != 1600 {
		t.Fatalf("part %+v %v", p, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if batches < 3 {
		t.Errorf("%d batches reported while reading, want at least 3", batches)
	}
	for _, s := range seen {
		if s == p {
			t.Fatal("progress got the live part, not a copy")
		}
	}
}

// TestSidecarRangesZip64: a part with more than 65,535 entries carries a ZIP64 end record; its
// directory is read by ranges too.
func TestSidecarRangesZip64(t *testing.T) {
	data := photoZip(t, 120, 1<<10, 65_600)
	if !bytes.Contains(data[len(data)-200:], []byte{0x50, 0x4b, 0x06, 0x07}) {
		t.Fatal("the test part has no ZIP64 locator")
	}
	dr, pr, _ := zipDownload(t, data, true)
	if pr.Mode != ModeRanges || pr.Sidecars != 120 {
		t.Fatalf("part %+v", pr)
	}
	ds, _, _ := zipDownload(t, data, false)
	if a, b := indexDump(t, dr.Store), indexDump(t, ds.Store); a != b {
		t.Errorf("ranges and stream differ")
	}
}

// TestSidecarRangesResume: a part stopped half-way resumes from its stored offset and fetches only
// the sidecars left, with no duplicate rows.
func TestSidecarRangesResume(t *testing.T) {
	data := photoZip(t, 1500, 8<<10, 0)
	z := &zipServer{data: data, ranges: true}
	srv := httptest.NewServer(z)
	defer srv.Close()
	d, _ := newDownloader(t)
	ctx, cancel := context.WithCancel(context.Background())
	d.Progress = func(p *Part) {
		if p.Sidecars >= 1000 {
			cancel()
		}
	}
	req := request(srv.URL, "takeout-z-001.zip")
	p, _, _ := d.Download(ctx, req)
	if p.State != StateQueued {
		t.Fatalf("stopped part %+v", p)
	}
	first := z.sent.Load()
	req.Resume = ResumeOffset(context.Background(), d.Store, p.ID)
	if req.Resume <= 0 {
		t.Fatal("no resume offset stored")
	}
	d.Progress = nil
	z.sent.Store(0)
	p, _, err := d.Download(context.Background(), req)
	if err != nil || p.State != StateDone || p.Mode != ModeRanges {
		t.Fatalf("resumed part %+v %v", p, err)
	}
	if p.Sidecars != 1500 || count(t, d.Store, `SELECT COUNT(*) FROM most_gphotos_photo`) != 1500 {
		t.Errorf("sidecars %d, photos %d", p.Sidecars, count(t, d.Store, `SELECT COUNT(*) FROM most_gphotos_photo`))
	}
	// The second run fetched the directory again but only the sidecars after the stored offset.
	if again := z.sent.Load(); again >= first {
		t.Errorf("resumed run fetched %d, the first %d", again, first)
	}
}

// TestSidecarRangesSignIn: a session that lapses part-way ends the part waiting for a new sign-in.
func TestSidecarRangesSignIn(t *testing.T) {
	data := photoZip(t, 50, 64<<10, 0)
	z := &zipServer{data: data, ranges: true}
	// A server that starts answering with a sign-in page stands in for a lapsed session.
	lapsed := atomic.Bool{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if z.hits.Load() >= 10 {
			lapsed.Store(true)
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<html>Verify it's you</html>"))
			return
		}
		z.ServeHTTP(w, r)
	}))
	defer srv.Close()
	d, _ := newDownloader(t)
	p, _, err := d.Download(context.Background(), request(srv.URL, "takeout-z-001.zip"))
	if !lapsed.Load() || p.State != StateSignIn || err == nil {
		t.Fatalf("part %+v %v", p, err)
	}
}

// TestParseCentralZip64: a record whose sizes and offset are in its ZIP64 extra field.
func TestParseCentralZip64(t *testing.T) {
	name := "Takeout/Google Photos/Trip/VID_0001.mp4"
	extra := make([]byte, 4+24)
	binary.LittleEndian.PutUint16(extra, 0x0001)
	binary.LittleEndian.PutUint16(extra[2:], 24)
	binary.LittleEndian.PutUint64(extra[4:], 6<<30)  // uncompressed
	binary.LittleEndian.PutUint64(extra[12:], 6<<30) // compressed
	binary.LittleEndian.PutUint64(extra[20:], 9<<30) // offset
	rec := make([]byte, 46)
	binary.LittleEndian.PutUint32(rec, sigCentral)
	binary.LittleEndian.PutUint32(rec[20:], 0xffffffff)
	binary.LittleEndian.PutUint32(rec[24:], 0xffffffff)
	binary.LittleEndian.PutUint16(rec[28:], uint16(len(name)))
	binary.LittleEndian.PutUint16(rec[30:], uint16(len(extra)))
	binary.LittleEndian.PutUint32(rec[42:], 0xffffffff)
	rec = append(append(rec, name...), extra...)
	es, err := exports.ParseZipDirectory(rec, 1)
	if err != nil || len(es) != 1 || es[0].Size != 6<<30 || es[0].Compressed != 6<<30 || es[0].Offset != 9<<30 || es[0].Name != name {
		t.Fatalf("%+v %v", es, err)
	}
}

// TestPlanRanges: sidecars close together share a request; far apart, they do not.
func TestPlanRanges(t *testing.T) {
	es := []exports.ZipEntry{
		{Name: "a.jpg", Offset: 0, Compressed: 10 << 20, Size: 10 << 20},
		{Name: "a.jpg.json", Offset: 10<<20 + 40, Compressed: 500, Size: 900},
		{Name: "b.jpg", Offset: 10<<20 + 700, Compressed: 1000, Size: 1000},
		{Name: "b.jpg.json", Offset: 10<<20 + 1800, Compressed: 500, Size: 900},
		{Name: "c.jpg", Offset: 10<<20 + 2400, Compressed: 5 << 20, Size: 5 << 20},
		{Name: "c.jpg.json", Offset: 15<<20 + 2500, Compressed: 500, Size: 900},
	}
	groups, of := exports.PlanZipRanges(es, 0, 16<<20, wantedSidecar)
	if len(groups) != 2 || of[1] != 0 || of[3] != 0 || of[5] != 1 {
		t.Fatalf("%+v %v", groups, of)
	}
	if groups[0].Start != es[1].Offset || groups[0].End != es[4].Offset {
		t.Errorf("first group %+v", groups[0])
	}
	if groups, _ := exports.PlanZipRanges(es, es[2].Offset, 16<<20, wantedSidecar); len(groups) != 2 || groups[0].Start != es[3].Offset {
		t.Errorf("from an offset: %+v", groups)
	}
}

// TestPrecisionAfterExpiredAddress: a part resumed after a restart carries its captured download
// address, which has expired by then; precision mode moves to the part's own Takeout link and
// stays in precision, from the stored offset, rather than streaming the part.
func TestPrecisionAfterExpiredAddress(t *testing.T) {
	data := photoZip(t, 200, 64<<10, 0)
	z := &zipServer{data: data, ranges: true}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/final") {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		z.ServeHTTP(w, r)
	}))
	defer srv.Close()
	d, _ := newDownloader(t)
	req := request(srv.URL+"/final/0", "takeout-p-001.zip")
	req.SourceURL = srv.URL + "/takeout/download?j=job&i=0"
	req.Cookies = map[string]string{srv.URL: "SID=s3cret"}
	// A stored offset from an earlier streaming run: an entry boundary half-way.
	es, _ := parseCentralOf(t, data)
	req.Resume = es[len(es)/2].Offset
	p, _, err := d.Download(context.Background(), req)
	if err != nil || p.State != StateDone || p.Mode != ModeRanges {
		t.Fatalf("%+v %v", p, err)
	}
	if sent := z.sent.Load(); sent*20 > int64(len(data)) {
		t.Errorf("fetched %d of %d", sent, len(data))
	}
}

// TestPrecisionFallbackReason: a server that ignores Range is streamed, and the log says why.
func TestPrecisionFallbackReason(t *testing.T) {
	data := photoZip(t, 20, 4<<10, 0)
	z := &zipServer{data: data, ranges: false}
	srv := httptest.NewServer(z)
	defer srv.Close()
	d, _ := newDownloader(t)
	var reasons []string
	d.NoteReason = func(event string, partID int64, reason, kind string, fields map[string]int64) {
		reasons = append(reasons, event+"="+reason+"/"+kind)
	}
	p, _, err := d.Download(context.Background(), request(srv.URL, "takeout-f-001.zip"))
	if err != nil || p.State != StateDone || p.Mode != ModeStream {
		t.Fatalf("%+v %v", p, err)
	}
	if strings.Join(reasons, ",") != "precision_fallback=no_ranges/no_ranges" {
		t.Errorf("reasons %v", reasons)
	}
}

// parseCentralOf lists a zip's entries in offset order, for tests.
func parseCentralOf(t *testing.T, data []byte) ([]exports.ZipEntry, error) {
	t.Helper()
	srv := httptest.NewServer(&zipServer{data: data, ranges: true})
	defer srv.Close()
	rc := &rangeClient{client: &http.Client{Jar: newJar(map[string]string{srv.URL: "SID=s3cret"})}, req: Request{URL: srv.URL}}
	es, err := exports.ReadZipDirectory(context.Background(), rc.get, int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	return es, nil
}
