package gphotos

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Fakes for the download path (google-photos.md "Resuming"): a Takeout-like server that needs a
// cookie, may honour Range, may cut answers half-way and may send slowly.

type fakeServer struct {
	data   []byte
	ranges bool
	// cuts is how many answers are cut half-way, from the first.
	cuts   atomic.Int32
	status int
	delay  atomic.Int64
	hits   atomic.Int32
	ranged atomic.Int32
	// sent counts the body bytes written, so a test can act mid-part.
	sent atomic.Int64
}

func (f *fakeServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.hits.Add(1)
	if c, err := r.Cookie("SID"); err != nil || c.Value != "s3cret" {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html>Sign in</html>"))
		return
	}
	if f.status != 0 {
		w.WriteHeader(f.status)
		return
	}
	start := 0
	code := http.StatusOK
	if rg := r.Header.Get("Range"); rg != "" && f.ranges {
		n, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(rg, "bytes="), "-"))
		if err == nil && n < len(f.data) {
			start, code = n, http.StatusPartialContent
			f.ranged.Add(1)
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", n, len(f.data)-1, len(f.data)))
		}
	}
	if f.ranges {
		w.Header().Set("Accept-Ranges", "bytes")
	}
	w.Header().Set("Content-Type", "application/x-gtar")
	body := f.data[start:]
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(code)
	limit := len(body)
	cut := f.cuts.Add(-1) >= 0
	if cut {
		limit = len(body) / 2
	}
	for i := 0; i < limit; i += 16 << 10 {
		end := min(limit, i+16<<10)
		if _, err := w.Write(body[i:end]); err != nil {
			return
		}
		f.sent.Add(int64(end - i))
		if fl, ok := w.(http.Flusher); ok {
			fl.Flush()
		}
		if d := time.Duration(f.delay.Load()); d > 0 {
			time.Sleep(d)
		}
	}
	if cut {
		panic(http.ErrAbortHandler)
	}
}

// bigLibrary is the library plus a video of incompressible bytes, so a part is large enough to
// cut half-way through its media.
func bigLibrary(t *testing.T) []byte {
	es := library()
	noise := make([]byte, 600_000)
	rand.New(rand.NewSource(1)).Read(noise)
	es = append(es[:4], append([]entry{{"Takeout/Google Photos/Photos from 2019/VID_0001.mp4", noise}}, es[4:]...)...)
	return tgz(t, es)
}

func request(url, name string) Request {
	return Request{URL: url, Name: name, ExportID: "export-1", Index: 0, Cookies: map[string]string{url: "SID=s3cret"}, UserAgent: "test"}
}

func newDownloader(t *testing.T) (*Downloader, *NetState) {
	t.Helper()
	net := &NetState{}
	return &Downloader{Store: newStore(t), Net: net, WifiOnly: func() bool { return true },
		Backoff: []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond}}, net
}

func photoRows(t *testing.T, d *Downloader) int {
	return count(t, d.Store, `SELECT COUNT(*) FROM most_gphotos_photo`)
}

// TestRangeIgnored: a server that ignores Range gets the part again from the start, which reads
// the same photos once.
func TestRangeIgnored(t *testing.T) {
	f := &fakeServer{data: bigLibrary(t), ranges: false}
	f.cuts.Store(1)
	srv := httptest.NewServer(f)
	defer srv.Close()
	d, _ := newDownloader(t)
	p, c, err := d.Download(context.Background(), request(srv.URL, "takeout-r-001.tgz"))
	if err != nil || p.State != StateDone {
		t.Fatalf("%+v %v", p, err)
	}
	if f.hits.Load() != 2 || f.ranged.Load() != 0 {
		t.Errorf("hits %d ranged %d", f.hits.Load(), f.ranged.Load())
	}
	if n := photoRows(t, d); n != 4 || c.New+c.Unchanged < 4 {
		t.Errorf("%d photo rows, counts %+v", n, c)
	}
}

// TestRangeResumeSize: a cut part resumes with Range; a part handed over without a size takes the
// server's length, and handing it over again without a size is the same part.
func TestRangeResumeSize(t *testing.T) {
	f := &fakeServer{data: bigLibrary(t), ranges: true}
	f.cuts.Store(1)
	srv := httptest.NewServer(f)
	defer srv.Close()
	d, _ := newDownloader(t)
	p, _, err := d.Download(context.Background(), request(srv.URL, "takeout-s-001.tgz"))
	if err != nil || p.State != StateDone || f.ranged.Load() != 1 {
		t.Fatalf("%+v %v ranged %d", p, err, f.ranged.Load())
	}
	if p.Size != int64(len(f.data)) || p.Bytes != p.Size {
		t.Errorf("size %d bytes %d, want %d", p.Size, p.Bytes, len(f.data))
	}
	if _, _, err = d.Download(context.Background(), request(srv.URL, "takeout-s-001.tgz")); err != nil {
		t.Fatal(err)
	}
	if n := count(t, d.Store, `SELECT COUNT(*) FROM most_gphotos_part`); n != 1 {
		t.Errorf("%d part rows", n)
	}
	if n := photoRows(t, d); n != 4 {
		t.Errorf("%d photo rows", n)
	}
}

// TestExpiredLink: a link Google no longer serves fails at once, with no retries.
func TestExpiredLink(t *testing.T) {
	for _, code := range []int{http.StatusNotFound, http.StatusGone} {
		f := &fakeServer{data: bigLibrary(t), status: code}
		srv := httptest.NewServer(f)
		d, _ := newDownloader(t)
		p, _, err := d.Download(context.Background(), request(srv.URL, "takeout-x-001.tgz"))
		srv.Close()
		if !errors.Is(err, ErrExpired) || p.State != StateFailed || !strings.Contains(p.Error, "expired") || f.hits.Load() != 1 {
			t.Errorf("%d: %+v %v hits %d", code, p, err, f.hits.Load())
		}
	}
}

// TestFailedPartThenNext: a part whose connection keeps breaking (and cannot resume) fails after
// its retries; the next part still downloads.
func TestFailedPartThenNext(t *testing.T) {
	bad := &fakeServer{data: bigLibrary(t)}
	bad.cuts.Store(100)
	good := &fakeServer{data: bigLibrary(t), ranges: true}
	sb, sg := httptest.NewServer(bad), httptest.NewServer(good)
	defer sb.Close()
	defer sg.Close()
	d, _ := newDownloader(t)
	p1, _, err := d.Download(context.Background(), request(sb.URL, "takeout-f-001.tgz"))
	if err == nil || p1.State != StateFailed || p1.Attempts != len(d.Backoff)+1 {
		t.Fatalf("part 1: %+v %v", p1, err)
	}
	r2 := request(sg.URL, "takeout-f-002.tgz")
	r2.Index = 1
	p2, _, err := d.Download(context.Background(), r2)
	if err != nil || p2.State != StateDone {
		t.Fatalf("part 2: %+v %v", p2, err)
	}
	if n := count(t, d.Store, `SELECT COUNT(*) FROM most_gphotos_part WHERE state = 'done'`); n != 1 {
		t.Errorf("%d parts done", n)
	}
}

// waitFor polls a condition for up to 5 seconds.
func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for i := 0; i < 500; i++ {
		if ok() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// TestStopAndStart: Stop mid-part leaves it queued; downloading it again reads it in full, with
// one part row and no duplicate photos.
func TestStopAndStart(t *testing.T) {
	f := &fakeServer{data: bigLibrary(t), ranges: true}
	f.delay.Store(int64(5 * time.Millisecond))
	srv := httptest.NewServer(f)
	defer srv.Close()
	d, _ := newDownloader(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	var part atomic.Pointer[Part]
	go func() {
		p, _, err := d.Download(ctx, request(srv.URL, "takeout-t-001.tgz"))
		part.Store(p)
		done <- err
	}()
	waitFor(t, "bytes sent", func() bool { return f.sent.Load() > 100_000 })
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("stop: %v", err)
	}
	if p := part.Load(); p.State != StateQueued || p.Error != "Stopped" {
		t.Errorf("stopped part %+v", p)
	}
	f.delay.Store(0)
	p, _, err := d.Download(context.Background(), request(srv.URL, "takeout-t-001.tgz"))
	if err != nil || p.State != StateDone {
		t.Fatalf("again: %+v %v", p, err)
	}
	if n := count(t, d.Store, `SELECT COUNT(*) FROM most_gphotos_part`); n != 1 {
		t.Errorf("%d part rows", n)
	}
	if n := photoRows(t, d); n != 4 {
		t.Errorf("%d photo rows", n)
	}
}

// TestWifiLostMidPart: with Wi-Fi only on, a part pauses when the network turns metered, says it
// waits for Wi-Fi, and resumes with Range when Wi-Fi is back.
func TestWifiLostMidPart(t *testing.T) {
	f := &fakeServer{data: bigLibrary(t), ranges: true}
	f.delay.Store(int64(5 * time.Millisecond))
	srv := httptest.NewServer(f)
	defer srv.Close()
	d, net := newDownloader(t)
	var state atomic.Value
	state.Store("")
	d.Progress = func(p *Part) { state.Store(p.State + "|" + p.Error) }
	done := make(chan error, 1)
	go func() {
		_, _, err := d.Download(context.Background(), request(srv.URL, "takeout-w-001.tgz"))
		done <- err
	}()
	waitFor(t, "bytes sent", func() bool { return f.sent.Load() > 100_000 })
	net.Set(true)
	waitFor(t, "waiting for Wi-Fi", func() bool { return state.Load() == StateWaiting+"|Waiting for Wi-Fi" })
	sentWhilePaused := f.sent.Load()
	time.Sleep(100 * time.Millisecond)
	if f.hits.Load() != 1 {
		t.Errorf("%d requests while metered", f.hits.Load())
	}
	f.delay.Store(0)
	net.Set(false)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("never resumed")
	}
	if f.ranged.Load() != 1 || f.sent.Load() <= sentWhilePaused {
		t.Errorf("ranged %d", f.ranged.Load())
	}
	if n := photoRows(t, d); n != 4 {
		t.Errorf("%d photo rows", n)
	}
}

// TestLowBatteryMidPart: a part pauses while the battery is low (whatever the Wi-Fi only setting),
// says it waits for the battery, and resumes with Range when the battery is fine again.
func TestLowBatteryMidPart(t *testing.T) {
	f := &fakeServer{data: bigLibrary(t), ranges: true}
	f.delay.Store(int64(5 * time.Millisecond))
	srv := httptest.NewServer(f)
	defer srv.Close()
	d, net := newDownloader(t)
	d.WifiOnly = func() bool { return false }
	var state atomic.Value
	state.Store("")
	d.Progress = func(p *Part) { state.Store(p.State + "|" + p.Error) }
	done := make(chan error, 1)
	go func() {
		_, _, err := d.Download(context.Background(), request(srv.URL, "takeout-b-001.tgz"))
		done <- err
	}()
	waitFor(t, "bytes sent", func() bool { return f.sent.Load() > 100_000 })
	net.SetBattery(true)
	waitFor(t, "waiting for battery", func() bool { return state.Load() == StateWaiting+"|"+WaitingBattery })
	time.Sleep(100 * time.Millisecond)
	if f.hits.Load() != 1 {
		t.Errorf("%d requests while the battery is low", f.hits.Load())
	}
	// A metered network does not hold it with Wi-Fi only off.
	net.Set(true)
	f.delay.Store(0)
	net.SetBattery(false)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("never resumed")
	}
	if f.ranged.Load() != 1 {
		t.Errorf("ranged %d", f.ranged.Load())
	}
}

// TestAppRestartMidDownload: an app that stops mid-part leaves its row reading; at the next start
// the part waits for a new sign-in, and the new download reads it with no duplicate rows.
func TestAppRestartMidDownload(t *testing.T) {
	f := &fakeServer{data: bigLibrary(t), ranges: true}
	f.delay.Store(int64(5 * time.Millisecond))
	srv := httptest.NewServer(f)
	defer srv.Close()
	d, _ := newDownloader(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		_, _, _ = d.Download(ctx, request(srv.URL, "takeout-a-001.tgz"))
		close(done)
	}()
	waitFor(t, "bytes sent", func() bool { return f.sent.Load() > 100_000 })
	cancel()
	<-done
	// The process died: nothing settled the row.
	if _, err := d.Store.DB.Exec(`UPDATE most_gphotos_part SET state = 'reading', error = ''`); err != nil {
		t.Fatal(err)
	}
	n, err := RecoverParts(context.Background(), d.Store, time.Now())
	if err != nil || n != 1 {
		t.Fatalf("recover %d %v", n, err)
	}
	ps, _ := Parts(context.Background(), d.Store)
	if len(ps) != 1 || ps[0].State != StateSignIn || !strings.Contains(ps[0].Error, "app closed") {
		t.Fatalf("after restart %+v", ps[0])
	}
	f.delay.Store(0)
	p, _, err := d.Download(context.Background(), request(srv.URL, "takeout-a-001.tgz"))
	if err != nil || p.State != StateDone {
		t.Fatalf("%+v %v", p, err)
	}
	if n := count(t, d.Store, `SELECT COUNT(*) FROM most_gphotos_part`); n != 1 {
		t.Errorf("%d part rows", n)
	}
	if n := photoRows(t, d); n != 4 {
		t.Errorf("%d photo rows", n)
	}
	if n := count(t, d.Store, `SELECT COUNT(*) FROM most_gphotos_tag`); n != 6 {
		t.Errorf("%d tags", n)
	}
}
