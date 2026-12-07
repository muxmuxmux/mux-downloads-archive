package api

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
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
)

// Parts at once (google-photos.md "Resuming"): parts of an export download side by side, each with
// its own resume offset and retries; one refused sign-in pauses the whole export. All data is
// fictional.

// parallelTakeout serves several parts. Each part's first answer is cut half-way, so each resumes
// by Range on its own; answers are slowed so parts overlap.
type parallelTakeout struct {
	parts    [][]byte
	mu       sync.Mutex
	cut      map[int]bool
	ranges   map[int][]string
	inFlight atomic.Int32
	maxIn    atomic.Int32
	// refuse, when set, answers this part with a sign-in page.
	refuse atomic.Int32
	// delay is the pause between chunks.
	delay time.Duration
	// starts lists each request as it starts: the part, and "r" for a Range request.
	starts []string
}

func (f *parallelTakeout) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !strings.Contains(r.Header.Get("Cookie"), fakeCookie) {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	i, _ := strconv.Atoi(r.URL.Query().Get("i"))
	if rg := r.Header.Get("Range"); strings.Contains(strings.TrimSuffix(rg, "-"), "-") {
		// Only open-ended ranges, so the parts are streamed and their cuts resumed.
		w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
		return
	}
	if f.refuse.Load() == int32(i)+1 {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html>Verify it's you</html>"))
		return
	}
	f.mu.Lock()
	tag := strconv.Itoa(i)
	if r.Header.Get("Range") != "" {
		tag += "r"
	}
	f.starts = append(f.starts, tag)
	f.mu.Unlock()
	n := f.inFlight.Add(1)
	defer f.inFlight.Add(-1)
	for {
		m := f.maxIn.Load()
		if n <= m || f.maxIn.CompareAndSwap(m, n) {
			break
		}
	}
	data := f.parts[i]
	start := 0
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("Content-Type", "application/zip")
	if rg := r.Header.Get("Range"); rg != "" {
		f.mu.Lock()
		f.ranges[i] = append(f.ranges[i], rg)
		f.mu.Unlock()
		start, _ = strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(rg, "bytes="), "-"))
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, len(data)-1, len(data)))
		w.Header().Set("Content-Length", strconv.Itoa(len(data)-start))
		w.WriteHeader(http.StatusPartialContent)
	} else {
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		w.WriteHeader(http.StatusOK)
	}
	f.mu.Lock()
	first := !f.cut[i]
	f.cut[i] = true
	f.mu.Unlock()
	end := len(data)
	if first {
		end = start + (len(data)-start)/2
	}
	for off := start; off < end; off += 32 << 10 {
		_, _ = w.Write(data[off:min(end, off+32<<10)])
		w.(http.Flusher).Flush()
		time.Sleep(f.delay)
	}
	if first {
		panic(http.ErrAbortHandler)
	}
}

func newParallelEnv(t *testing.T, parts int) (*Core, *parallelTakeout, string) {
	t.Setenv("TMPDIR", os.Getenv("TMPDIR"))
	t.Setenv("HOME", os.Getenv("HOME"))
	f := &parallelTakeout{cut: map[int]bool{}, ranges: map[int][]string{}, delay: 2 * time.Millisecond}
	for i := 0; i < parts; i++ {
		f.parts = append(f.parts, fakeZipOf(t, i))
	}
	srv := httptest.NewTLSServer(f)
	t.Cleanup(srv.Close)
	target, _ := url.Parse(srv.URL)
	gphotosTestTransport = googleTransport{base: srv.Client().Transport, target: target}
	t.Cleanup(func() { gphotosTestTransport = nil })
	c, err := New(Config{DataDir: t.TempDir(), LogLevel: "warn", Networks: []string{"whatsapp"},
		SecretsKey: base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{5}, 32))})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Shutdown)
	c.gphotos.backoff = []time.Duration{10 * time.Millisecond, 10 * time.Millisecond, 10 * time.Millisecond}
	return c, f, fakeDownloadOrigin
}

// fakeZipOf is part i of an export: the same photos in every part, which the index reads once.
func fakeZipOf(t *testing.T, i int) []byte {
	t.Helper()
	return fakeZip(t)
}

func handOverPart(t *testing.T, c *Core, base string, i int) {
	t.Helper()
	req, _ := json.Marshal(map[string]any{"method": "gphotos.download", "params": map[string]any{
		"url": fmt.Sprintf("%s/takeout/download?j=%s&i=%d", base, fakeExport, i), "name": fmt.Sprintf("takeout-20261124T000000Z-%03d.zip", i+1),
		"export_id": fakeExport, "index": i, "authuser": 0, "user_agent": "Mozilla/5.0 (Linux; Android 16) fake",
		"cookies": map[string]string{base: fakeCookie}}})
	var resp Response
	_ = json.Unmarshal(c.Call(req), &resp)
	if !resp.OK {
		t.Fatalf("download %d: %s", i, resp.Error)
	}
}

// TestPartsAtOnce: three parts download side by side; each is cut half-way and resumes by Range
// on its own; the photos the parts share are one row each.
func TestPartsAtOnce(t *testing.T) {
	c, f, base := newParallelEnv(t, 3)
	for i := 0; i < 3; i++ {
		handOverPart(t, c, base, i)
	}
	for i := 0; i < 600; i++ {
		if scalar(t, c, `SELECT COUNT(*) FROM most_gphotos_part WHERE state = 'done'`) == 3 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if n := scalar(t, c, `SELECT COUNT(*) FROM most_gphotos_part WHERE state = 'done'`); n != 3 {
		t.Fatalf("%d parts done", n)
	}
	if m := f.maxIn.Load(); m < 2 {
		t.Errorf("at most %d parts at once", m)
	}
	f.mu.Lock()
	for i := 0; i < 3; i++ {
		if len(f.ranges[i]) != 1 || f.ranges[i][0] == "bytes=0-" {
			t.Errorf("part %d ranges %v", i, f.ranges[i])
		}
	}
	f.mu.Unlock()
	if n := scalar(t, c, `SELECT COUNT(*) FROM most_gphotos_photo`); n != fakePhotos {
		t.Errorf("photos %d, want %d", n, fakePhotos)
	}
}

// TestPartsAtOnceOneSetting: Parts at once set to 1 reads one part at a time.
func TestPartsAtOnceOneSetting(t *testing.T) {
	c, f, base := newParallelEnv(t, 3)
	req, _ := json.Marshal(map[string]any{"method": "gphotos.set_settings", "params": map[string]any{"parallel": 1}})
	c.Call(req)
	if c.gphotosSettings().Parallel != 1 {
		t.Fatal("the setting was not kept")
	}
	for i := 0; i < 3; i++ {
		handOverPart(t, c, base, i)
	}
	for i := 0; i < 600 && scalar(t, c, `SELECT COUNT(*) FROM most_gphotos_part WHERE state = 'done'`) < 3; i++ {
		time.Sleep(50 * time.Millisecond)
	}
	// Each part, cut and resumed, before the next one starts.
	f.mu.Lock()
	defer f.mu.Unlock()
	if got := strings.Join(f.starts, ","); got != "0,0r,1,1r,2,2r" {
		t.Errorf("requests %s", got)
	}
}

// TestRefusedSignInPausesExport: one part refused by Google pauses the export's other parts,
// running or queued, to wait for a new sign-in.
func TestRefusedSignInPausesExport(t *testing.T) {
	c, f, base := newParallelEnv(t, 5)
	f.delay = 50 * time.Millisecond // the other parts are still being read
	f.refuse.Store(1)               // part 0
	for i := 0; i < 5; i++ {
		handOverPart(t, c, base, i)
	}
	for i := 0; i < 600; i++ {
		c.gphotos.mu.Lock()
		idle := len(c.gphotos.running) == 0 && len(c.gphotos.queue) == 0
		c.gphotos.mu.Unlock()
		if idle {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	signIn := scalar(t, c, `SELECT COUNT(*) FROM most_gphotos_part WHERE state = 'sign_in'`)
	done := scalar(t, c, `SELECT COUNT(*) FROM most_gphotos_part WHERE state = 'done'`)
	if signIn != 5 || done != 0 {
		rows, _ := c.Store.DB.Query(`SELECT part_index, state, error FROM most_gphotos_part`)
		for rows.Next() {
			var i int
			var s, e string
			_ = rows.Scan(&i, &s, &e)
			t.Log(i, s, e)
		}
		rows.Close()
		f.mu.Lock()
		t.Log(f.starts)
		f.mu.Unlock()
		t.Errorf("sign_in %d, done %d", signIn, done)
	}
}
