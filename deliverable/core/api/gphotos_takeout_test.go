package api

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"most/core/secrets"
	"most/core/sources/gphotos"
)

// Surviving a restart (google-photos.md "Surviving a restart"), against a fake Takeout server that
// needs a cookie and serves byte ranges, with the encrypted secret store. All data is fictional.

const (
	fakeCookie         = "SID=fake-session-cookie"
	fakeExport         = "fake-export"
	fakePartName       = "takeout-20261124T000000Z-001.zip"
	fakePhotos         = 700
	fakeDownloadOrigin = "https://takeout-download.usercontent.google.com"
)

// fakeZip is a streamed Takeout zip of fakePhotos photos, each a media entry and its sidecar.
func fakeZip(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	rnd := rand.New(rand.NewSource(7))
	for i := 0; i < fakePhotos; i++ {
		dir := "Takeout/Google Photos/Photos from 2026/"
		media := make([]byte, 2048)
		rnd.Read(media)
		w, _ := zw.Create(dir + fmt.Sprintf("IMG_%04d.jpg", i))
		_, _ = w.Write(media)
		w, _ = zw.Create(dir + fmt.Sprintf("IMG_%04d.jpg.supplemental-metadata.json", i))
		_, _ = fmt.Fprintf(w, `{"title":"IMG_%04d.jpg","photoTakenTime":{"timestamp":"%d"},"geoData":{"latitude":48.2085,"longitude":16.3721},`+
			`"people":[{"name":"Alice Ford"},{"name":"Bob Roe"}]}`, i, 1786000000+i)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// fakeTakeout serves one part; while stalling, a full request stops after cut bytes and hangs.
type fakeTakeout struct {
	data    []byte
	cut     int
	stall   atomic.Bool
	stalled chan struct{}
	once    sync.Once
	mu      sync.Mutex
	ranges  []string
}

func (f *fakeTakeout) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !strings.Contains(r.Header.Get("Cookie"), fakeCookie) {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("Content-Type", "application/zip")
	start := 0
	if rg := r.Header.Get("Range"); strings.Contains(strings.TrimSuffix(rg, "-"), "-") {
		// This server serves only open-ended ranges, as a resume asks for; a closed range (most's
		// sidecar-only reading) is refused, so its parts are streamed.
		w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
		return
	}
	if rg := r.Header.Get("Range"); rg != "" {
		f.mu.Lock()
		f.ranges = append(f.ranges, rg)
		f.mu.Unlock()
		start, _ = strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(rg, "bytes="), "-"))
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, len(f.data)-1, len(f.data)))
		w.Header().Set("Content-Length", strconv.Itoa(len(f.data)-start))
		w.WriteHeader(http.StatusPartialContent)
	} else {
		w.Header().Set("Content-Length", strconv.Itoa(len(f.data)))
		w.WriteHeader(http.StatusOK)
	}
	if f.stall.Load() && start < f.cut {
		_, _ = w.Write(f.data[start:f.cut])
		w.(http.Flusher).Flush()
		f.once.Do(func() { close(f.stalled) })
		<-r.Context().Done()
		return
	}
	_, _ = w.Write(f.data[start:])
}

func (f *fakeTakeout) rangeHeaders() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.ranges...)
}

type takeoutEnv struct {
	t     *testing.T
	dir   string
	key   string
	srv   *httptest.Server
	fake  *fakeTakeout
	clock atomic.Int64
}

func newTakeoutEnv(t *testing.T) *takeoutEnv {
	// The core points TMPDIR and HOME into its data directory; put them back after each test.
	t.Setenv("TMPDIR", os.Getenv("TMPDIR"))
	t.Setenv("HOME", os.Getenv("HOME"))
	data := fakeZip(t)
	e := &takeoutEnv{t: t, dir: t.TempDir(), key: base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32)),
		fake: &fakeTakeout{data: data, cut: len(data) * 85 / 100, stalled: make(chan struct{})}}
	e.fake.stall.Store(true)
	e.srv = httptest.NewTLSServer(e.fake)
	t.Cleanup(e.srv.Close)
	e.clock.Store(time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC).UnixMilli())
	target, _ := url.Parse(e.srv.URL)
	gphotosTestTransport = googleTransport{base: e.srv.Client().Transport, target: target}
	t.Cleanup(func() { gphotosTestTransport = nil })
	return e
}

func (e *takeoutEnv) core() *Core {
	e.t.Helper()
	c, err := New(Config{DataDir: e.dir, LogLevel: "warn", Networks: []string{"whatsapp"}, SecretsKey: e.key,
		Now: func() time.Time { return time.UnixMilli(e.clock.Load()) }})
	if err != nil {
		e.t.Fatal(err)
	}
	return c
}

func (e *takeoutEnv) call(c *Core, req string) map[string]any {
	e.t.Helper()
	var resp Response
	_ = json.Unmarshal(c.Call([]byte(req)), &resp)
	if !resp.OK {
		e.t.Fatalf("%s: %s", req, resp.Error)
	}
	m, _ := resp.Result.(map[string]any)
	return m
}

func (e *takeoutEnv) handOver(c *Core) {
	e.t.Helper()
	req, _ := json.Marshal(map[string]any{"method": "gphotos.download", "params": map[string]any{
		"url": fakeDownloadOrigin + "/final/0", "source_url": fakeDownloadOrigin + "/takeout/download?j=" + fakeExport + "&i=0",
		"name": fakePartName, "size": len(e.fake.data), "export_id": fakeExport, "index": 0, "authuser": 1,
		"user_agent": "Mozilla/5.0 (Linux; Android 16) fake", "cookies": map[string]string{fakeDownloadOrigin: fakeCookie}}})
	if res := e.call(c, string(req)); res["queued"] != true {
		e.t.Fatalf("download: %v", res)
	}
}

func (e *takeoutEnv) waitStalled() {
	e.t.Helper()
	select {
	case <-e.fake.stalled:
	case <-time.After(20 * time.Second):
		e.t.Fatal("the download never reached the cut")
	}
}

func (e *takeoutEnv) waitFor(what string, cond func() bool) {
	e.t.Helper()
	for i := 0; i < 400; i++ {
		if cond() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	e.t.Fatalf("timed out waiting for %s", what)
}

func hasSecret(c *Core) bool {
	_, err := c.secrets.Get(gphotos.SecretKey(fakeExport))
	if err != nil && !errors.Is(err, secrets.ErrNotFound) {
		return true
	}
	return err == nil
}

func scalar(t *testing.T, c *Core, q string) int64 {
	t.Helper()
	var n int64
	if err := c.Store.DB.QueryRow(q).Scan(&n); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return n
}

// assertNoSecretsInDB scans every text column of every table for the cookie and the URLs.
func assertNoSecretsInDB(t *testing.T, c *Core, host string) {
	t.Helper()
	rows, err := c.Store.DB.Query(`SELECT name FROM sqlite_master WHERE type = 'table'`)
	if err != nil {
		t.Fatal(err)
	}
	var tables []string
	for rows.Next() {
		var n string
		_ = rows.Scan(&n)
		tables = append(tables, n)
	}
	rows.Close()
	for _, tbl := range tables {
		r, err := c.Store.DB.Query(`SELECT * FROM "` + tbl + `"`)
		if err != nil {
			continue
		}
		cols, _ := r.Columns()
		for r.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			_ = r.Scan(ptrs...)
			for i, v := range vals {
				var s string
				switch x := v.(type) {
				case string:
					s = x
				case []byte:
					s = string(x)
				}
				if strings.Contains(s, "fake-session-cookie") || strings.Contains(s, host) || strings.Contains(s, "/final/") {
					t.Errorf("table %s column %s holds a cookie or a URL", tbl, cols[i])
				}
			}
		}
		r.Close()
	}
}

// TestTakeoutResumesAfterRestart: a core stopped mid-part, and a new core on the same store and
// secret store, resume the zip from the stored offset with a Range request, with no duplicate rows;
// the cookies are only ever in the secret store and are deleted when the queue finishes.
func TestTakeoutResumesAfterRestart(t *testing.T) {
	e := newTakeoutEnv(t)
	host := strings.TrimPrefix(fakeDownloadOrigin, "https://")
	c1 := e.core()
	e.handOver(c1)
	if !hasSecret(c1) {
		t.Fatal("the hand-over is not in the secret store")
	}
	e.waitStalled()
	var offset int64
	e.waitFor("a resume offset", func() bool {
		offset = scalar(t, c1, `SELECT COALESCE(MAX(resume_offset), 0) FROM most_gphotos_resume`)
		return offset > 0
	})
	if n := scalar(t, c1, `SELECT COUNT(*) FROM most_gphotos_takeout WHERE export_id = '`+fakeExport+`' AND authuser = 1`); n != 1 {
		t.Errorf("takeout rows %d", n)
	}
	assertNoSecretsInDB(t, c1, host)
	c1.Shutdown()

	e.fake.stall.Store(false)
	c2 := e.core()
	defer c2.Shutdown()
	e.waitFor("the part to finish", func() bool {
		return scalar(t, c2, `SELECT COUNT(*) FROM most_gphotos_part WHERE state = 'done'`) == 1
	})
	want := fmt.Sprintf("bytes=%d-", offset)
	found := false
	for _, rg := range e.fake.rangeHeaders() {
		if rg == want {
			found = true
		}
	}
	if !found {
		t.Errorf("no resume from %d: ranges %v", offset, e.fake.rangeHeaders())
	}
	if n := scalar(t, c2, `SELECT COUNT(*) FROM most_gphotos_photo`); n != fakePhotos {
		t.Errorf("photos %d, want %d", n, fakePhotos)
	}
	if n := scalar(t, c2, `SELECT sidecars FROM most_gphotos_part`); n < fakePhotos {
		t.Errorf("sidecars %d, want at least %d", n, fakePhotos)
	}
	e.waitFor("the sign-in and the stored queue to be deleted", func() bool {
		return !hasSecret(c2) && scalar(t, c2, `SELECT COUNT(*) FROM most_gphotos_takeout`)+scalar(t, c2, `SELECT COUNT(*) FROM most_gphotos_resume`) == 0
	})
	assertNoSecretsInDB(t, c2, host)
}

// TestTakeoutStopDeletesSignIn: Stop stops the part and deletes the stored sign-in, so a restart
// does not resume it.
func TestTakeoutStopDeletesSignIn(t *testing.T) {
	e := newTakeoutEnv(t)
	c1 := e.core()
	e.handOver(c1)
	e.waitStalled()
	e.call(c1, `{"method":"gphotos.cancel"}`)
	if hasSecret(c1) {
		t.Error("Stop kept the sign-in")
	}
	e.waitFor("the part to stop", func() bool {
		return scalar(t, c1, `SELECT COUNT(*) FROM most_gphotos_part WHERE state = 'queued' AND error = 'Stopped'`) == 1
	})
	c1.Shutdown()
	c2 := e.core()
	defer c2.Shutdown()
	time.Sleep(300 * time.Millisecond)
	// A part the user stopped stays stopped: it does not ask for a sign-in (google-photos.md).
	if n := scalar(t, c2, `SELECT COUNT(*) FROM most_gphotos_part WHERE state = 'queued' AND error = 'Stopped'`); n != 1 {
		t.Errorf("after a restart the stopped part should stay stopped, got %d", n)
	}
	if got := len(e.fake.rangeHeaders()); got != 0 {
		t.Errorf("a stopped part was resumed: %d range requests", got)
	}
}

// TestTakeoutForgetDeletesSignIn: Forget Google Photos data deletes the stored sign-in.
func TestTakeoutForgetDeletesSignIn(t *testing.T) {
	e := newTakeoutEnv(t)
	c := e.core()
	defer c.Shutdown()
	e.handOver(c)
	e.waitStalled()
	e.call(c, `{"method":"gphotos.forget"}`)
	if hasSecret(c) {
		t.Error("Forget kept the sign-in")
	}
	if n := scalar(t, c, `SELECT COUNT(*) FROM most_gphotos_takeout`); n != 0 {
		t.Errorf("takeout rows %d", n)
	}
}

// TestTakeoutExpirySweep: a hand-over whose links have expired (a week with no export email) is
// deleted by the sweep, and a restart then does not resume it.
func TestTakeoutExpirySweep(t *testing.T) {
	e := newTakeoutEnv(t)
	c := e.core()
	e.handOver(c)
	e.waitStalled()
	c.gphotosSweepExpired()
	if !hasSecret(c) {
		t.Fatal("swept before the links expired")
	}
	e.clock.Add((gphotos.LinkLifetime + time.Minute).Milliseconds())
	c.gphotosSweepExpired()
	if hasSecret(c) {
		t.Error("the sweep kept an expired sign-in")
	}
	if n := scalar(t, c, `SELECT COUNT(*) FROM most_gphotos_takeout`); n != 0 {
		t.Errorf("takeout rows %d", n)
	}
	c.Shutdown()
}
