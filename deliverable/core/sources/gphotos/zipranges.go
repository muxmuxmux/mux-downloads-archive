package gphotos

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"most/core/sources/exports"
)

// Reading only a .zip part's sidecars with HTTP Range requests (google-photos.md "Only the
// sidecars"): the central directory at the end of the part lists every entry and where it starts,
// so only the JSON sidecars, a few KB each, are fetched, not the photos and videos around them. A
// part whose server does not serve ranges, or whose layout is not understood, is streamed in full
// instead.

const (
	rangeWorkers = 3
	rangeWindow  = 8
)

var errNoRanges = exports.ErrNoRanges

func wantedSidecar(e exports.ZipEntry) bool {
	return !e.Directory() && IsJSON(e.Name) && e.Size <= maxSidecar
}

// rangeClient fetches byte ranges of one part with the browser's cookies and user agent.
type rangeClient struct {
	client *http.Client
	req    Request
	net    *NetState
	// mu guards req.URL, which moves to the part's own link once the captured address is refused.
	mu sync.Mutex
	// switched is called once that happens, so the caller's request follows.
	switched func()
	// backoff is the wait before each retry of a failed request.
	backoff []time.Duration
	// fetched counts the body bytes received, for the log.
	fetched atomic.Int64
}

// get fetches n bytes at off and gives the part's total size from Content-Range. A broken
// connection or a server error is retried with backoff.
func (rc *rangeClient) get(ctx context.Context, off, n int64) ([]byte, int64, error) {
	for attempt := 0; ; attempt++ {
		data, total, err := rc.getOnce(ctx, off, n)
		if (errors.Is(err, ErrSignIn) || errors.Is(err, ErrExpired)) && rc.useSourceLink() {
			// The captured address expired (a long part, a restart): the part's own Takeout link,
			// with the same cookies, redirects to a fresh one.
			attempt--
			continue
		}
		if err == nil || ctx.Err() != nil || errors.Is(err, ErrSignIn) || errors.Is(err, ErrExpired) || errors.Is(err, errNoRanges) || errors.Is(err, exports.ErrUntrustedURL) {
			if ctx.Err() != nil {
				err = ctx.Err()
			}
			return data, total, err
		}
		if !exports.WaitRetry(ctx, rc.backoff, attempt) {
			if ctx.Err() != nil {
				err = ctx.Err()
			}
			return nil, 0, err
		}
	}
}

func (rc *rangeClient) getOnce(ctx context.Context, off, n int64) ([]byte, int64, error) {
	// The same idle watchdog as a stream: no byte for stallTimeout, or another network, drops the
	// request, which is retried.
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	stall := time.AfterFunc(stallTimeout, func() { cancel(errStalled) })
	defer stall.Stop()
	if rc.net != nil {
		moved := rc.net.Moved()
		go func() {
			select {
			case <-moved:
				cancel(errNetChanged)
			case <-ctx.Done():
			}
		}()
	}
	why := func(err error) error {
		if c := context.Cause(ctx); c != nil && (errors.Is(c, errStalled) || errors.Is(c, errNetChanged)) {
			return c
		}
		return err
	}
	rc.mu.Lock()
	target := rc.req.URL
	rc.mu.Unlock()
	hr, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, 0, ErrExpired
	}
	if rc.req.UserAgent != "" {
		hr.Header.Set("User-Agent", rc.req.UserAgent)
	}
	hr.Header.Set("Range", "bytes="+strconv.FormatInt(off, 10)+"-"+strconv.FormatInt(off+n-1, 10))
	resp, err := rc.client.Do(hr)
	if err != nil {
		return nil, 0, why(err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return nil, 0, ErrSignIn
	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone:
		return nil, 0, ErrExpired
	case resp.StatusCode >= 500:
		return nil, 0, fmt.Errorf("download answered %d", resp.StatusCode)
	}
	if ct, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type")); ct == "text/html" {
		return nil, 0, ErrSignIn
	}
	if resp.StatusCode != http.StatusPartialContent {
		// A 200 would send the whole part: it is closed unread and the part is streamed instead.
		return nil, 0, errNoRanges
	}
	first, last, total, ok := exports.ContentRange(resp.Header.Get("Content-Range"))
	if !ok || first != off || last != off+n-1 || total <= 0 {
		return nil, 0, errNoRanges
	}
	buf := make([]byte, n)
	got := 0
	for got < len(buf) {
		k, err := resp.Body.Read(buf[got:min(len(buf), got+64<<10)])
		got += k
		rc.fetched.Add(int64(k))
		stall.Reset(stallTimeout)
		if err != nil {
			if err == io.EOF && got == len(buf) {
				break
			}
			if err == io.EOF {
				err = io.ErrUnexpectedEOF
			}
			return nil, 0, why(err)
		}
	}
	return buf, total, nil
}

// useSourceLink moves to the part's own Takeout link, once; false when there is none or it is in
// use already.
func (rc *rangeClient) useSourceLink() bool {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	if rc.req.SourceURL == "" || rc.req.SourceURL == rc.req.URL {
		return false
	}
	rc.req.URL, rc.req.SourceURL = rc.req.SourceURL, ""
	if rc.switched != nil {
		rc.switched()
	}
	return true
}

// readByRanges reads a zip part's sidecars by Range, from the entry at start on. handled is false
// when the part is to be streamed instead: the server serves no ranges, the part is not a zip,
// its layout is not understood or an entry is encrypted; what was written by then stays, with its
// resume point stored. The reader is returned for its counts either way.
func (d *Downloader) readByRanges(ctx context.Context, rc *rangeClient, p *Part, start int64, baseSidecars, basePhotos int,
	save func(), saveCtx context.Context) (r *reader, handled bool, err error) {
	db := d.Store.DB
	// Precision mode falls back to the stream only when it cannot work: the server does not serve
	// ranges, the part is not a zip, or its layout is not understood. The log says which.
	fallback := func(reason string, err error) (*reader, bool, error) {
		fields := map[string]int64{"offset": start, "fetched": rc.fetched.Load()}
		d.noteReason("precision_fallback", p.ID, reason, errKind(err), fields)
		return r, false, nil
	}
	// A part named as a tgz has no directory to read: it is streamed at once.
	if lower := strings.ToLower(p.Name); strings.HasSuffix(lower, ".tgz") || strings.HasSuffix(lower, ".tar.gz") {
		return fallback("tgz", nil)
	}
	if err := d.waitClear(ctx, func(state, why string) { p.State, p.Error = state, why; save() }); err != nil {
		return nil, true, err
	}
	head, size, err := rc.get(ctx, 0, 4)
	switch {
	case ctx.Err() != nil:
		return nil, true, ctx.Err()
	case errors.Is(err, ErrSignIn) || errors.Is(err, ErrExpired):
		// Refused even through the part's own link: a new sign-in, as a stream would need.
		return nil, true, err
	case errors.Is(err, errNoRanges):
		return fallback("no_ranges", err)
	case err != nil:
		// The network, after the retries: the part waits and is tried again, still in precision.
		return nil, true, err
	case Sniff(head) == FormatTgz:
		return fallback("tgz", nil)
	case Sniff(head) != FormatZip:
		return fallback("not_zip", nil)
	}
	if p.Size <= 0 {
		if _, err := db.ExecContext(ctx, `UPDATE OR IGNORE most_gphotos_part SET size = ? WHERE id = ?`, size, p.ID); err == nil {
			p.Size = size
		}
	}
	entries, err := exports.ReadZipDirectory(ctx, rc.get, size)
	switch {
	case ctx.Err() != nil:
		return nil, true, ctx.Err()
	case errors.Is(err, ErrSignIn) || errors.Is(err, ErrExpired):
		return nil, true, err
	case errors.Is(err, errNoRanges):
		return fallback("layout", err)
	case err != nil:
		return nil, true, err
	}
	for _, e := range entries {
		if wantedSidecar(e) && (e.Flags&1 != 0 || (e.Method != 0 && e.Method != 8)) {
			return fallback("encrypted_or_method", nil)
		}
	}
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].Offset < entries[j].Offset })
	groups, groupOf := exports.PlanZipRanges(entries, start, size, wantedSidecar)
	wanted := len(groupOf)
	// The part's progress in precision mode: its sidecars read of all it holds.
	p.SidecarsTotal = 0
	for _, e := range entries {
		if wantedSidecar(e) {
			p.SidecarsTotal++
		}
	}
	d.noteFields("precision_start", p.ID, map[string]int64{"offset": start, "size": size, "entries": int64(len(entries)),
		"sidecars": int64(wanted), "requests": int64(len(groups)), "fetched": rc.fetched.Load()})

	r = &reader{w: NewWriter(d.Store, d.Now), ctx: ctx}
	boundary := start
	r.onBatch = func(c Counts) {
		p.Sidecars, p.Photos = baseSidecars+c.Sidecars, basePhotos+c.New+c.Updated
		p.Fetched = rc.fetched.Load()
		setResume(saveCtx, db, p.ID, boundary)
		save()
	}
	visitor := r.visitor()
	p.State, p.Bytes, p.Sidecars, p.Photos, p.Mode = StateReading, start, baseSidecars, basePhotos, ModeRanges
	save()

	// The groups are fetched a few at a time, ahead of the reader, which takes them in order.
	type result struct {
		data []byte
		err  error
	}
	fctx, cancel := context.WithCancel(ctx)
	defer cancel()
	results := make([]chan result, len(groups))
	for i := range results {
		results[i] = make(chan result, 1)
	}
	window := make(chan struct{}, rangeWindow)
	go func() {
		sem := make(chan struct{}, rangeWorkers)
		for i, g := range groups {
			select {
			case window <- struct{}{}:
			case <-fctx.Done():
				return
			}
			if d.Net != nil && d.Net.Pause(d.WifiOnly != nil && d.WifiOnly()) != "" {
				if d.Net.wait(fctx, d.WifiOnly) != nil {
					return
				}
			}
			sem <- struct{}{}
			go func(i int, g exports.Span) {
				defer func() { <-sem }()
				data, _, err := rc.get(fctx, g.Start, g.End-g.Start)
				results[i] <- result{data, err}
			}(i, g)
		}
	}()

	cur, curData := -1, []byte(nil)
	fail := func(err error) (*reader, bool, error) {
		cancel()
		if ctx.Err() != nil {
			return r, true, ctx.Err()
		}
		if errors.Is(err, errNoRanges) {
			return fallback("mid_part", err)
		}
		// A sign-in, or the network after the retries: the part ends here, its offset stored, and
		// carries on in precision mode when it runs again.
		return r, true, err
	}
	for i, e := range entries {
		if e.Offset < start || e.Directory() {
			continue
		}
		boundary = e.Offset
		p.Bytes = e.Offset
		if !wantedSidecar(e) {
			if visitor.Media != nil {
				visitor.Media(e.Name, e.Size)
			}
			continue
		}
		gi := groupOf[i]
		if gi != cur {
			if err := d.waitClear(ctx, func(state, why string) { p.State, p.Error = state, why; save() }); err != nil {
				return fail(err)
			}
			var res result
			select {
			case res = <-results[gi]:
			case <-ctx.Done():
				return fail(ctx.Err())
			}
			if cur >= 0 {
				<-window
			}
			if res.err != nil {
				return fail(res.err)
			}
			cur, curData = gi, res.data
		}
		data, err := exports.ReadZipEntry(ctx, rc.get, e, groups[gi], curData, maxSidecar)
		if err != nil {
			return fail(err)
		}
		// A batch written while this sidecar is read includes it: a restart starts at the next entry.
		if i+1 < len(entries) {
			boundary = entries[i+1].Offset
		}
		if err = visit(visitor, e.Name, e.Size, bytes.NewReader(data)); err != nil {
			// An error of the index, not of the part's bytes: it ends the part.
			cancel()
			return r, true, err
		}
	}
	boundary = size
	p.Fetched = rc.fetched.Load()
	if err := r.flush(); err != nil {
		return r, true, err
	}
	return r, true, nil
}
