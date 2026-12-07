package gphotos

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"most/core/sources/exports"
	"most/core/store"
)

// Downloading a part in the core (google-photos.md "In the app: download and read in one stream"):
// the body is piped straight into the archive reader, nothing is written to disk, and the cookies
// live only in this job's memory.

var (
	// ErrSignIn is an answer that needs the user to sign in again (a sign-in page, 401, 403).
	ErrSignIn = errors.New("Google asked to sign in again, or this export belongs to a different Google account; open the export in mux and pick another account")
	// ErrExpired is a link Google no longer serves.
	ErrExpired = errors.New("The download link has expired; ask Takeout for a new export")
	errNoRange = errors.New("The server can't resume this download")
	// errMetered ends a fetch that must pause: a metered network under Wi-Fi only, or a low battery.
	errMetered = errors.New("downloads paused")
	// errStalled is a connection on which no byte arrived for stallTimeout: a connection failure.
	errStalled = errors.New("no data")
	// errNetChanged is a connection dropped because the phone changed networks.
	errNetChanged = errors.New("network changed")
	errStop       = errors.New("reader stopped")
	errRestart    = errors.New("restart")
)

// stallTimeout is how long a download may go without a byte from the network before its
// connection is dropped and retried (google-photos.md "Resuming"). A phone that wakes on another
// network can leave a connection half-open, where a read would otherwise wait forever.
var stallTimeout = 60 * time.Second

// newTransport is a download's HTTP transport: bounded dial, TLS and header waits, HTTP/2 pings on
// an idle connection, and no limit on the whole request, which would cut a 50 GB part.
func newTransport() *http.Transport {
	dialer := &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 15 * time.Second}
	return &http.Transport{Proxy: http.ProxyFromEnvironment, DialContext: dialer.DialContext, ForceAttemptHTTP2: true,
		TLSHandshakeTimeout: 30 * time.Second, ResponseHeaderTimeout: time.Minute, IdleConnTimeout: 90 * time.Second,
		HTTP2: &http.HTTP2Config{SendPingTimeout: 30 * time.Second, PingTimeout: 15 * time.Second}}
}

// DefaultBackoff is the wait before each retry of a broken connection.
var DefaultBackoff = []time.Duration{5 * time.Second, 15 * time.Second, 45 * time.Second, 2 * time.Minute, 5 * time.Minute}

// Request is one part to download, as the in-app browser captured it.
type Request struct {
	URL string `json:"url"`
	// SourceURL is the part's own Takeout link; the core tries it once when URL, the captured final
	// download address, is refused or gone.
	SourceURL string `json:"source_url"`
	Name      string `json:"name"`
	Size      int64  `json:"size"`
	ExportID  string `json:"export_id"`
	Index     int    `json:"index"`
	// Cookies are Cookie header values by the URL or host they were read for.
	Cookies   map[string]string `json:"cookies"`
	UserAgent string            `json:"user_agent"`
	// AuthUser is the Google account index the user confirmed (-1 or absent when unknown).
	AuthUser *int `json:"authuser,omitempty"`
	// Account is the confirmed account's address as the page showed it, kept with the stored
	// session (google-photos.md "The stored Google session"); never logged.
	Account string `json:"account,omitempty"`
	// Resume is the stream offset to resume from after a restart: the start of a zip entry, asked
	// for with a Range request. 0 reads the part from the start.
	Resume int64 `json:"-"`
}

// NetState is whether the phone is on a metered network and whether its battery is low, as the
// app reports them.
type NetState struct {
	mu      sync.Mutex
	metered bool
	// lowBattery is Battery Saver on, or the battery at 15 % or less while not charging
	// (google-photos.md "Battery").
	lowBattery bool
	changed    chan struct{}
	// network is the app's name for the default network ("" when there is none); moved is closed
	// when it changes, so a download drops its connection and resumes on the new one.
	network string
	moved   chan struct{}
}

// Set records the network's state and wakes waiting downloads.
func (n *NetState) Set(metered bool) {
	n.SetNetwork(metered, n.Network())
}

// SetNetwork records the network's state and which network it is. A change of network (lost,
// regained, or another one) ends the downloads' open connections, which resume by Range.
func (n *NetState) SetNetwork(metered bool, network string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.metered = metered
	if n.changed != nil {
		close(n.changed)
		n.changed = nil
	}
	if network != n.network {
		n.network = network
		if n.moved != nil {
			close(n.moved)
			n.moved = nil
		}
	}
}

// Network is the current network's name.
func (n *NetState) Network() string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.network
}

// Moved is closed when the network changes.
func (n *NetState) Moved() <-chan struct{} {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.moved == nil {
		n.moved = make(chan struct{})
	}
	return n.moved
}

// Metered reports the network's state.
func (n *NetState) Metered() bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.metered
}

// SetBattery records whether the battery is low and wakes waiting downloads.
func (n *NetState) SetBattery(low bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.lowBattery == low {
		return
	}
	n.lowBattery = low
	if n.changed != nil {
		close(n.changed)
		n.changed = nil
	}
}

// LowBattery reports whether downloads wait for the battery.
func (n *NetState) LowBattery() bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.lowBattery
}

// Pause names why downloads wait now, "" when they may run.
func (n *NetState) Pause(wifiOnly bool) string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.pauseLocked(wifiOnly)
}

func (n *NetState) pauseLocked(wifiOnly bool) string {
	switch {
	case wifiOnly && n.metered:
		return WaitingWifi
	case n.lowBattery:
		return WaitingBattery
	}
	return ""
}

// Why a download waits (google-photos.md "States").
const (
	WaitingWifi    = "Waiting for Wi-Fi"
	WaitingBattery = "Waiting for battery"
)

// wait returns once nothing holds downloads; wifiOnly is read again at each change.
func (n *NetState) wait(ctx context.Context, wifiOnly func() bool) error {
	for {
		n.mu.Lock()
		if n.pauseLocked(wifiOnly != nil && wifiOnly()) == "" {
			n.mu.Unlock()
			return nil
		}
		if n.changed == nil {
			n.changed = make(chan struct{})
		}
		ch := n.changed
		n.mu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// Downloader holds what a download needs besides the request.
type Downloader struct {
	Endpoints *exports.Endpoints
	Store     *store.Store
	Transport http.RoundTripper
	Net       *NetState
	// WifiOnly reports the Wi-Fi only setting.
	WifiOnly func() bool
	Backoff  []time.Duration
	Now      func() time.Time
	// Progress, when set, gets the part as it changes.
	Progress func(*Part)
	// Note, when set, logs what a download does beyond its end line: a stall, a retry, a resume's
	// answer, the reader falling behind, a large entry, and a heartbeat. Numbers only: never a URL,
	// a cookie or a name.
	Note func(event string, partID int64, fields map[string]int64)
	// NoteReason, when set, logs an event that has a reason, such as why precision mode fell back
	// to the stream.
	NoteReason func(event string, partID int64, reason, kind string, fields map[string]int64)
}

// waitClear holds a part while the network or the battery holds downloads, showing why. set
// records the part's state and saves it, through whatever synchronization the caller's part needs.
func (d *Downloader) waitClear(ctx context.Context, set func(state, why string)) error {
	if d.Net == nil {
		return nil
	}
	why := d.Net.Pause(d.WifiOnly != nil && d.WifiOnly())
	if why == "" {
		return nil
	}
	set(StateWaiting, why)
	if err := d.Net.wait(ctx, d.WifiOnly); err != nil {
		return err
	}
	set(StateReading, "")
	return nil
}

func (d *Downloader) note(event string, partID, offset int64, attempt int) {
	d.noteFields(event, partID, map[string]int64{"offset": offset, "attempt": int64(attempt)})
}

// noteReason logs an event with a reason and an error kind beside its numbers.
func (d *Downloader) noteReason(event string, partID int64, reason, kind string, fields map[string]int64) {
	if d.NoteReason != nil {
		d.NoteReason(event, partID, reason, kind, fields)
		return
	}
	d.noteFields(event+":"+reason, partID, fields)
}

// errKind names an error for the log without its text.
func errKind(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, errNoRanges):
		return "no_ranges"
	case errors.Is(err, ErrSignIn):
		return "sign_in"
	case errors.Is(err, ErrExpired):
		return "expired"
	case errors.Is(err, errStalled):
		return "stalled"
	case errors.Is(err, errNetChanged):
		return "network_changed"
	}
	return "other"
}

func (d *Downloader) noteFields(event string, partID int64, fields map[string]int64) {
	if d.Note != nil {
		d.Note(event, partID, fields)
	}
}

// heartbeat is how often a download writes its byte count (so the progress moves between batches
// of sidecars, across a long video) and logs a line with what arrived.
var heartbeat = 30 * time.Second

// largeEntry is the size from which an archive entry is logged as it starts.
const largeEntry = 1 << 30

func (d *Downloader) now() time.Time {
	if d.Now != nil {
		return d.Now()
	}
	return time.Now()
}

// memJar is an in-memory cookie jar seeded with the browser's cookies.
type memJar struct {
	mu    sync.Mutex
	hosts map[string][]*http.Cookie
}

func newJar(seed map[string]string) *memJar {
	j := &memJar{hosts: map[string][]*http.Cookie{}}
	for where, header := range seed {
		host := where
		if u, err := url.Parse(where); err == nil && u.Host != "" {
			host = u.Hostname()
		}
		host = strings.TrimPrefix(strings.ToLower(host), ".")
		req := http.Request{Header: http.Header{"Cookie": {header}}}
		j.hosts[host] = append(j.hosts[host], req.Cookies()...)
	}
	return j
}

func (j *memJar) SetCookies(u *url.URL, cs []*http.Cookie) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.hosts == nil {
		return
	}
	h := strings.ToLower(u.Hostname())
	for _, c := range cs {
		replaced := false
		for i, old := range j.hosts[h] {
			if old.Name == c.Name {
				j.hosts[h][i], replaced = &http.Cookie{Name: c.Name, Value: c.Value}, true
			}
		}
		if !replaced {
			j.hosts[h] = append(j.hosts[h], &http.Cookie{Name: c.Name, Value: c.Value})
		}
	}
}

func (j *memJar) Cookies(u *url.URL) []*http.Cookie {
	j.mu.Lock()
	defer j.mu.Unlock()
	h := strings.ToLower(u.Hostname())
	var out []*http.Cookie
	seen := map[string]bool{}
	for host, cs := range j.hosts {
		if h != host && !strings.HasSuffix(h, "."+host) {
			continue
		}
		for _, c := range cs {
			if !seen[c.Name] {
				seen[c.Name] = true
				out = append(out, c)
			}
		}
	}
	return out
}

// drop forgets every cookie.
func (j *memJar) drop() {
	j.mu.Lock()
	j.hosts = nil
	j.mu.Unlock()
}

// Download fetches one part and reads it as it arrives. A broken connection is retried with
// backoff, resuming with a Range request when the server offered byte ranges, else from the start.
func (d *Downloader) Download(ctx context.Context, req Request) (*Part, Counts, error) {
	jar := newJar(req.Cookies)
	defer jar.drop()
	req.Cookies = nil
	db := d.Store.DB
	name := partName(req)
	p, err := ensurePart(ctx, db, name, req.Size, OriginDownload, req.ExportID, req.Index, d.now().UnixMilli())
	if err != nil {
		return nil, Counts{}, err
	}
	backoff := d.Backoff
	if backoff == nil {
		backoff = DefaultBackoff
	}
	transport := d.Transport
	if transport == nil {
		t := newTransport()
		defer t.CloseIdleConnections()
		transport = t
	}
	client := &http.Client{Jar: jar, Transport: transport}
	if d.Endpoints != nil {
		client = d.Endpoints.Client(jar, transport, 0, ErrSignIn)
	}
	// The part's state is written even once the download is cancelled, so Stop leaves it "Stopped".
	saveCtx := context.WithoutCancel(ctx)
	// While a stream is read, the fetching goroutine and the reading goroutine both change p and
	// both save it: every change made while the reader runs takes pmu, and a save writes and
	// reports a copy taken under it, so no lock is held across the database write.
	var pmu sync.Mutex
	update := func(f func()) {
		pmu.Lock()
		f()
		pmu.Unlock()
	}
	save := func() {
		now := d.now().UnixMilli()
		pmu.Lock()
		p.UpdatedTS = now
		snap := *p
		pmu.Unlock()
		_ = setPart(saveCtx, db, &snap, now)
		if d.Progress != nil {
			d.Progress(&snap)
		}
	}
	p.Attempts, p.Error = 0, ""
	fails := 0
	var counts Counts
	// After a restart a zip resumes from the start of the first entry whose photos were not yet
	// written; the counts so far carry on.
	start := req.Resume
	if start < 0 || (p.Size > 0 && start >= p.Size) {
		start = 0
	}
	baseSidecars, basePhotos := 0, 0
	if start > 0 {
		baseSidecars, basePhotos = p.Sidecars, p.Photos
	}
	// A .tgz part read part-way before (an app restart, a reboot) starts again from byte 0.
	if isTgz(p.Name) && start == 0 && p.Bytes > 0 && p.State != StateDone {
		noteTgzRestart(saveCtx, db)
	}
	// Precision mode: a .zip part whose server serves ranges is read by fetching only its sidecars
	// (google-photos.md "Only the sidecars"), from the entry it stopped at; otherwise, or when its
	// layout is not understood, it is streamed in full from where that stopped.
	rc := &rangeClient{client: client, req: req, backoff: backoff, net: d.Net}
	// When precision mode moves to the part's own link, the stream fallback uses it too.
	rc.switched = func() {
		d.note("source_link", p.ID, start, 0)
	}
	rr, handled, rerr := d.readByRanges(ctx, rc, p, start, baseSidecars, basePhotos, save, saveCtx)
	p.Fetched = rc.fetched.Load()
	if handled {
		var c Counts
		if rr != nil {
			c = rr.counts
		}
		err := rerr
		if err == nil && rr != nil {
			err = rr.w.PairCut(ctx)
		}
		finish(p, c, err, d.now().UnixMilli())
		p.Sidecars, p.Photos = baseSidecars+p.Sidecars, basePhotos+p.Photos
		if p.State == StateDone {
			p.Bytes = p.Size
		}
		if errors.Is(err, ErrSignIn) {
			p.State = StateSignIn
		}
		if p.State == StateDone || p.State == StateFailed || p.State == StateSignIn {
			setResume(saveCtx, db, p.ID, 0)
		}
		save()
		d.noteFields("precision", p.ID, map[string]int64{"sidecars": int64(p.Sidecars), "fetched": p.Fetched, "size": p.Size})
		return p, c, err
	}
	rc.mu.Lock()
	req.URL, req.SourceURL = rc.req.URL, rc.req.SourceURL
	rc.mu.Unlock()
	if rr != nil {
		counts.add(rr.counts)
		if start = ResumeOffset(saveCtx, d.Store, p.ID); start > 0 {
			baseSidecars, basePhotos = p.Sidecars, p.Photos
		}
	}
	p.Mode = ModeStream
	streamed := p.Fetched
	for {
		if start == 0 {
			baseSidecars, basePhotos = 0, 0
		}
		p.State, p.Bytes, p.Sidecars, p.Photos = StateReading, start, baseSidecars, basePhotos
		save()
		pr, pw := io.Pipe()
		r := &reader{w: NewWriter(d.Store, d.Now), ctx: ctx}
		// live is the stream offset as it arrives, read by the heartbeat.
		var live atomic.Int64
		live.Store(start)
		beatDone := make(chan struct{})
		go func(id int64) {
			t := time.NewTicker(heartbeat)
			defer t.Stop()
			last := live.Load()
			for {
				select {
				case <-beatDone:
					return
				case <-t.C:
					now := live.Load()
					_, _ = db.ExecContext(saveCtx, `UPDATE most_gphotos_part SET bytes = ? WHERE id = ? AND state IN (?, ?)`,
						now, id, StateReading, StateWaiting)
					if d.Progress != nil {
						d.Progress(nil)
					}
					d.noteFields("heartbeat", id, map[string]int64{"offset": now, "received": now - last})
					last = now
				}
			}
		}(p.ID)
		// The resume point is the zip entry being read when a batch was written: everything before
		// it is in the index. Both callbacks run on the reading goroutine.
		base, boundary := start, start
		r.onBatch = func(c Counts) {
			update(func() { p.Sidecars, p.Photos = baseSidecars+c.Sidecars, basePhotos+c.New+c.Updated })
			setResume(saveCtx, db, p.ID, boundary)
			save()
		}
		visitor := r.visitor()
		visitor.Boundary = func(off int64) { boundary = base + off }
		// A large media entry is logged as it starts: reading through it moves no sidecar count.
		if media := visitor.Media; media != nil {
			visitor.Media = func(path string, size int64) {
				if size >= largeEntry {
					d.noteFields("large_entry", p.ID, map[string]int64{"size": size, "offset": live.Load()})
				}
				media(path, size)
			}
		}
		parsed := make(chan error, 1)
		go func() {
			err := ReadStream(pr, visitor)
			if err == nil {
				err = r.flush()
			} else {
				_ = r.flush()
			}
			pr.CloseWithError(errStop)
			parsed <- err
		}()
		offset := start
		rangeOK := false
		var fetchErr error
		for {
			if err := d.waitClear(ctx, func(state, why string) {
				update(func() { p.State, p.Error = state, why })
				save()
			}); err != nil {
				fetchErr = err
				break
			}
			// A request that failed before any byte arrived is simply asked again, with the same
			// Range: nothing was read, so nothing needs to start over.
			before := offset
			fx := fetchNotes{partID: p.ID, note: d.noteFields}
			err := d.fetch(ctx, client, req, offset, &rangeOK, pw, fx, func(n int64) {
				offset += n
				live.Store(offset)
				streamed += n
				update(func() { p.Bytes, p.Fetched = offset, streamed })
			}, func(size int64) {
				// The browser may not know the size; the server's length gives the progress.
				// Only this goroutine writes p.Size, so it reads it without the lock.
				if p.Size <= 0 {
					if _, err := db.ExecContext(ctx, `UPDATE OR IGNORE most_gphotos_part SET size = ? WHERE id = ?`, size, p.ID); err == nil {
						update(func() { p.Size = size })
					}
				}
			})
			if err == nil || errors.Is(err, errStop) {
				break
			}
			if errors.Is(err, errMetered) {
				if !rangeOK {
					fetchErr = errRestart
					break
				}
				continue
			}
			if (errors.Is(err, ErrSignIn) || errors.Is(err, ErrExpired)) && req.SourceURL != "" && req.SourceURL != req.URL {
				// The captured address no longer works (it may have expired during a long part, or
				// across a restart): the part's own link, with the same cookies and the Range so far.
				req.URL, req.SourceURL = req.SourceURL, ""
				d.note("source_link", p.ID, offset, fails)
				continue
			}
			if errors.Is(err, errNetChanged) && ctx.Err() == nil {
				// Another network: resume at once on it, by Range when the server serves ranges.
				if !rangeOK && offset > before {
					fetchErr = errRestart
					break
				}
				d.note("network_changed", p.ID, offset, fails)
				continue
			}
			if errors.Is(err, ErrSignIn) || errors.Is(err, ErrExpired) || errors.Is(err, exports.ErrUntrustedURL) || ctx.Err() != nil {
				if ctx.Err() != nil {
					err = ctx.Err()
				}
				fetchErr = err
				break
			}
			if errors.Is(err, errStalled) {
				d.note("stalled", p.ID, offset, fails)
			}
			fails++
			update(func() { p.Attempts = fails })
			if fails > len(backoff) {
				fetchErr = err
				break
			}
			if errors.Is(err, errNoRange) || (!rangeOK && offset > before) {
				fetchErr = errRestart
				break
			}
			d.note("retry", p.ID, offset, fails)
			update(func() { p.State, p.Error = StateWaiting, "Connection lost; retrying" })
			save()
			if !sleep(ctx, backoff[fails-1]) {
				fetchErr = ctx.Err()
				break
			}
		}
		close(beatDone)
		if fetchErr != nil {
			pw.CloseWithError(fetchErr)
		} else {
			pw.Close()
		}
		perr := <-parsed
		counts.add(r.counts)
		if errors.Is(fetchErr, errRestart) {
			// Reading again from the start is safe: the index is idempotent.
			if isTgz(p.Name) && offset > 0 {
				noteTgzRestart(saveCtx, db)
			}
			start = 0
			setResume(saveCtx, db, p.ID, 0)
			p.State, p.Error = StateWaiting, "Connection lost; starting the part again"
			save()
			if fails > 0 && fails <= len(backoff) && !sleep(ctx, backoff[fails-1]) {
				finish(p, r.counts, ctx.Err(), d.now().UnixMilli())
				save()
				return p, counts, ctx.Err()
			}
			continue
		}
		err := fetchErr
		if err == nil {
			err = perr
		}
		if err == nil {
			err = r.w.PairCut(ctx)
		}
		finish(p, r.counts, err, d.now().UnixMilli())
		p.Sidecars, p.Photos = baseSidecars+p.Sidecars, basePhotos+p.Photos
		if errors.Is(err, ErrSignIn) {
			p.State = StateSignIn
		}
		if p.State == StateDone || p.State == StateFailed || p.State == StateSignIn {
			setResume(saveCtx, db, p.ID, 0)
		}
		save()
		return p, counts, err
	}
}

// fetch requests the part from offset and copies the body into w. It reports errStop when the
// reader stopped taking bytes (it finished or failed), and errMetered when the network became
// metered with Wi-Fi only on.
// fetchNotes is what a request logs: its part and the logger.
type fetchNotes struct {
	partID int64
	note   func(event string, partID int64, fields map[string]int64)
}

func (f fetchNotes) log(event string, fields map[string]int64) {
	if f.note != nil {
		f.note(event, f.partID, fields)
	}
}

func (d *Downloader) fetch(ctx context.Context, client *http.Client, req Request, offset int64, rangeOK *bool, w io.Writer, fx fetchNotes, read func(int64), sized func(int64)) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	var received atomic.Int64
	// The idle watchdog: no byte from the network for stallTimeout cancels the request, which
	// unblocks a read on a half-open connection. Time spent handing bytes to the reader does not
	// count: a slow reader is not a dead connection.
	var body io.Closer
	var mu sync.Mutex
	writing := false
	var stall *time.Timer
	stall = time.AfterFunc(stallTimeout, func() {
		mu.Lock()
		defer mu.Unlock()
		if writing {
			// The network is not the one waiting: the archive reader has not taken the last bytes
			// for stallTimeout. Logged, and waited for; a slow reader is not a dead connection.
			fx.log("reader_blocked", map[string]int64{"offset": offset + received.Load()})
			stall.Reset(stallTimeout)
			return
		}
		cancel(errStalled)
		if body != nil {
			_ = body.Close()
		}
	})
	defer stall.Stop()
	if d.Net != nil {
		moved := d.Net.Moved()
		go func() {
			select {
			case <-moved:
				cancel(errNetChanged)
				mu.Lock()
				if body != nil {
					_ = body.Close()
				}
				mu.Unlock()
			case <-ctx.Done():
			}
		}()
	}
	// A cancelled request reports why: no data, another network, or the caller's own cancel.
	why := func(err error) error {
		if c := context.Cause(ctx); c != nil && (errors.Is(c, errStalled) || errors.Is(c, errNetChanged)) {
			return c
		}
		return err
	}
	hr, err := http.NewRequestWithContext(ctx, http.MethodGet, req.URL, nil)
	if err != nil {
		return ErrExpired
	}
	if req.UserAgent != "" {
		hr.Header.Set("User-Agent", req.UserAgent)
	}
	if offset > 0 {
		hr.Header.Set("Range", "bytes="+strconv.FormatInt(offset, 10)+"-")
	}
	resp, err := client.Do(hr)
	if err != nil {
		return why(err)
	}
	defer resp.Body.Close()
	mu.Lock()
	body = resp.Body
	mu.Unlock()
	// A resumed request logs its answer, and what arrived in its first 10 seconds.
	if offset > 0 {
		first, last, total, _ := contentRangeOf(resp.Header.Get("Content-Range"))
		fx.log("resume", map[string]int64{"offset": offset, "status": int64(resp.StatusCode), "range_first": first,
			"range_last": last, "range_total": total, "length": resp.ContentLength})
		tenS := time.AfterFunc(10*time.Second, func() { fx.log("resume_10s", map[string]int64{"offset": offset, "received": received.Load()}) })
		defer tenS.Stop()
	}
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return ErrSignIn
	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone:
		return ErrExpired
	case offset > 0 && resp.StatusCode != http.StatusPartialContent:
		return errNoRange
	case offset == 0 && resp.StatusCode != http.StatusOK:
		return fmt.Errorf("download answered %d", resp.StatusCode)
	}
	if ct, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type")); ct == "text/html" {
		return ErrSignIn
	}
	if offset > 0 {
		if !strings.HasPrefix(resp.Header.Get("Content-Range"), "bytes "+strconv.FormatInt(offset, 10)+"-") {
			return errNoRange
		}
		// A part resumed after a restart learns here that the server serves ranges.
		*rangeOK = true
	} else {
		*rangeOK = resp.Header.Get("Accept-Ranges") == "bytes"
		if sized != nil && resp.ContentLength > 0 {
			sized(resp.ContentLength)
		}
	}
	buf := make([]byte, 64<<10)
	for {
		n, rerr := resp.Body.Read(buf)
		received.Add(int64(n))
		mu.Lock()
		stall.Reset(stallTimeout)
		writing = true
		mu.Unlock()
		if n > 0 {
			_, werr := w.Write(buf[:n])
			if werr != nil {
				return errStop
			}
			read(int64(n))
		}
		mu.Lock()
		writing = false
		stall.Reset(stallTimeout)
		mu.Unlock()
		if rerr == io.EOF {
			if c := context.Cause(ctx); c != nil && (errors.Is(c, errStalled) || errors.Is(c, errNetChanged)) {
				return c
			}
			return nil
		}
		if rerr != nil {
			return why(rerr)
		}
		if d.Net != nil && d.Net.Pause(d.WifiOnly != nil && d.WifiOnly()) != "" {
			return errMetered
		}
	}
}

// TgzTipKey is the gphotos preference set once a .tgz part had to start again from byte 0, for
// the app's hint to choose .zip (google-photos.md "Surviving a restart"); "dismissed" once closed.
const TgzTipKey = "tgz_tip"

func isTgz(name string) bool {
	n := strings.ToLower(name)
	return strings.HasSuffix(n, ".tgz") || strings.HasSuffix(n, ".tar.gz")
}

// noteTgzRestart asks for the hint, unless the user closed it.
func noteTgzRestart(ctx context.Context, db *sql.DB) {
	_, _ = db.ExecContext(ctx, `INSERT INTO most_pref (scope, key, value, updated_ts) VALUES ('gphotos', ?, 'show', ?)
		ON CONFLICT (scope, key) DO NOTHING`, TgzTipKey, time.Now().UnixMilli())
}

// contentRangeOf parses "bytes first-last/total"; -1 for what is missing.
func contentRangeOf(h string) (first, last, total int64, ok bool) {
	first, last, total = -1, -1, -1
	rest, found := strings.CutPrefix(h, "bytes ")
	if !found {
		return first, last, total, false
	}
	span, size, _ := strings.Cut(rest, "/")
	a, b, _ := strings.Cut(span, "-")
	if v, err := strconv.ParseInt(a, 10, 64); err == nil {
		first = v
	}
	if v, err := strconv.ParseInt(b, 10, 64); err == nil {
		last = v
	}
	if v, err := strconv.ParseInt(size, 10, 64); err == nil {
		total = v
	}
	return first, last, total, first >= 0
}

func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}
