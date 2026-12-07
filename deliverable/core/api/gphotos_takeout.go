package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"most/core/secrets"
	"most/core/sources/exports"
	"most/core/sources/gphotos"
)

// Takeout downloads that survive a restart (google-photos.md "Surviving a restart"): the queue is
// in the database, the cookies and download URLs only in the secret store, under
// gphotos.SecretKey(export). They are deleted when the export's queue ends, on Stop, on Forget and
// when the links expire. Never logged.

// gphotosTestTransport replaces the download transport in tests, from the first start on.
var gphotosTestTransport http.RoundTripper

// gphotosSweepEvery is how often expired hand-overs are swept while the core runs.
const gphotosSweepEvery = time.Hour

func (c *Core) gphotosDownloader() *gphotos.Downloader {
	return &gphotos.Downloader{Store: c.Store, Net: &c.gphotos.net, Backoff: c.gphotos.backoff, Now: c.now,
		Transport: c.gphotosTransport(), Endpoints: &gphotos.TakeoutEndpoints,
		WifiOnly: func() bool { return c.gphotosSettings().WifiOnly },
		// Stalls and retries, counts and offsets only (google-photos.md "Resuming").
		Note: func(event string, partID int64, fields map[string]int64) {
			ev := c.log.Info().Str("event", event).Int64("part", partID)
			for k, v := range fields {
				ev = ev.Int64(k, v)
			}
			ev.Msg("Google Photos download")
		},
		NoteReason: func(event string, partID int64, reason, kind string, fields map[string]int64) {
			ev := c.log.Info().Str("event", event).Int64("part", partID).Str("fallback_reason", reason).Str("error_kind", kind)
			for k, v := range fields {
				ev = ev.Int64(k, v)
			}
			ev.Msg("Google Photos download")
		},
		Progress: func(p *gphotos.Part) {
			// The bytes the downloads fetch, for Diagnostics (diagnostics.md "What is recorded").
			if p != nil {
				c.diag.Transfer("google_photos", c.gphotosFetchedDelta(p.ID, p.Fetched))
			}
			// A download that reads sidecars has a working session: its export's sign-in trouble ends.
			if p != nil && p.ExportID != "" && p.State == gphotos.StateReading && p.Sidecars > 0 {
				if changed, _ := gphotos.ClearSignIn(c.ctx, c.Store, p.ExportID, c.now().UnixMilli()); changed {
					c.gphotosRefreshAccount()
				}
			}
			c.publish(map[string]any{"type": "gphotos.changed"})
		}}
}

// gphotosQueueDownload queues one part's download in the worker.
func (c *Core) gphotosQueueDownload(req gphotos.Request) bool {
	d := c.gphotosDownloader()
	name := req.Name
	if name == "" {
		name = req.ExportID + "#" + strconv.Itoa(req.Index)
	}
	return c.gphotosEnqueue(gphotosJob{name: name, exportID: req.ExportID, session: cookieFingerprint(req.Cookies), run: func(ctx context.Context) (*gphotos.Part, gphotos.Counts, error) {
		return d.Download(ctx, req)
	}})
}

// gphotosStoreHandOver keeps a handed-over part for a restart: its cookies and links in the secret
// store, the export's account, user agent and expiry and the part's queued state in the database.
func (c *Core) gphotosStoreHandOver(req gphotos.Request) error {
	return c.gphotosStoreHandOvers([]gphotos.Request{req})
}

func (c *Core) gphotosStoreHandOvers(reqs []gphotos.Request) error {
	req := reqs[0]
	if req.ExportID == "" || c.secrets == nil {
		return nil
	}
	now := c.now()
	key := gphotos.SecretKey(req.ExportID)
	sec, _ := exports.LoadSecret[gphotos.TakeoutSecret](c.secrets, key)
	if sec.Parts == nil {
		sec.Parts = map[int]gphotos.TakeoutLinks{}
	}
	// The newest cookies replace older ones: they are the browser's current sign-in.
	sec.Cookies = req.Cookies
	for _, part := range reqs {
		sec.Parts[part.Index] = gphotos.TakeoutLinks{URL: part.URL, SourceURL: part.SourceURL}
	}
	if err := exports.SaveSecret(c.secrets, key, sec); err != nil {
		return err
	}
	authuser := -1
	if req.AuthUser != nil {
		authuser = *req.AuthUser
	}
	t := gphotos.Takeout{ExportID: req.ExportID, AuthUser: authuser, UserAgent: req.UserAgent, HandedTS: now.UnixMilli(),
		ExpiresTS: c.gphotosExpiry(req.ExportID, now)}
	if err := gphotos.SaveTakeout(c.ctx, c.Store, t); err != nil {
		return err
	}
	for _, part := range reqs {
		if _, err := gphotos.QueuePart(c.ctx, c.Store, part, now); err != nil {
			return err
		}
	}
	return nil
}

// gphotosExpiry is when an export's links stop working: the email's date, else a week from now.
func (c *Core) gphotosExpiry(exportID string, now time.Time) int64 {
	if exports, err := gphotos.Exports(c.ctx, c.Store, now.In(c.location()), c.gphotosBlobs); err == nil {
		for _, e := range exports {
			if e.ID == exportID && e.Expires > 0 {
				return e.Expires
			}
		}
	}
	return now.Add(gphotos.LinkLifetime).UnixMilli()
}

// gphotosDropTakeout deletes an export's stored cookies and links and its stored queue.
func (c *Core) gphotosDropTakeout(exportID string) {
	if c.secrets != nil {
		if err := c.secrets.Delete(gphotos.SecretKey(exportID)); err != nil && !errors.Is(err, secrets.ErrNotFound) {
			c.log.Warn().Str("error", "secret_delete").Msg("Couldn't delete a Takeout sign-in")
		}
	}
	_ = gphotos.DeleteTakeout(c.ctx, c.Store, exportID)
}

// gphotosDropAllTakeouts deletes every stored Takeout sign-in (Stop, Forget).
func (c *Core) gphotosDropAllTakeouts() {
	list, err := gphotos.Takeouts(c.ctx, c.Store)
	if err != nil {
		return
	}
	for _, t := range list {
		c.gphotosDropTakeout(t.ExportID)
	}
}

// gphotosSweepExpired deletes the hand-overs whose links have expired.
func (c *Core) gphotosSweepExpired() {
	list, err := gphotos.Takeouts(c.ctx, c.Store)
	if err != nil {
		return
	}
	now := c.now().UnixMilli()
	n := 0
	for _, t := range list {
		if t.ExpiresTS > 0 && t.ExpiresTS <= now {
			c.gphotosDropTakeout(t.ExportID)
			n++
		}
	}
	if n > 0 {
		c.log.Info().Int("exports", n).Msg("Deleted expired Takeout sign-ins")
	}
}

// gphotosJobEnded deletes an export's stored sign-in once none of its parts is left in the queue,
// or at once when Google refused it. Not while the core is stopping: the queue resumes at start.
func (c *Core) gphotosJobEnded(job gphotosJob, err error) {
	if job.exportID == "" || c.ctx.Err() != nil {
		return
	}
	if !errors.Is(err, gphotos.ErrSignIn) {
		r := &c.gphotos
		r.mu.Lock()
		pending := false
		for _, j := range r.queue {
			if j.exportID == job.exportID {
				pending = true
				break
			}
		}
		// Parts of the export still being read, alongside this one, need the sign-in too.
		for _, run := range r.running {
			if run.exportID == job.exportID {
				pending = true
				break
			}
		}
		r.mu.Unlock()
		if pending {
			return
		}
	}
	c.gphotosDropTakeout(job.exportID)
}

// gphotosResume continues, at start, the downloads a stopped app or a reboot left unfinished, with
// their stored sign-in; the others wait for the user to sign in again.
func (c *Core) gphotosResume() (resumed int) {
	c.gphotosSweepExpired()
	if c.secrets == nil {
		_, _ = gphotos.RecoverParts(c.ctx, c.Store, c.now())
		return 0
	}
	list, err := gphotos.Takeouts(c.ctx, c.Store)
	if err != nil {
		return 0
	}
	type job struct {
		part *gphotos.Part
		req  gphotos.Request
	}
	var jobs []job
	for _, t := range list {
		sec, err := exports.LoadSecret[gphotos.TakeoutSecret](c.secrets, gphotos.SecretKey(t.ExportID))
		if err != nil || len(sec.Cookies) == 0 {
			c.gphotosDropTakeout(t.ExportID)
			continue
		}
		parts, err := gphotos.Unfinished(c.ctx, c.Store, t.ExportID)
		if err != nil {
			continue
		}
		for _, p := range parts {
			links, ok := sec.Parts[p.Index]
			if !ok || links.URL == "" {
				continue
			}
			req := gphotos.Request{URL: links.URL, SourceURL: links.SourceURL, Name: p.Name, Size: p.Size, ExportID: t.ExportID,
				Index: p.Index, Cookies: sec.Cookies, UserAgent: t.UserAgent, Resume: gphotos.ResumeOffset(c.ctx, c.Store, p.ID)}
			if t.AuthUser >= 0 {
				a := t.AuthUser
				req.AuthUser = &a
			}
			jobs = append(jobs, job{p, req})
		}
		if len(parts) == 0 {
			c.gphotosDropTakeout(t.ExportID)
		}
	}
	// Everything else left half-read is settled as before; the resumable parts are queued again.
	n, err := gphotos.RecoverParts(c.ctx, c.Store, c.now())
	if err != nil {
		c.log.Warn().Err(err).Msg("Couldn't settle Google Photos parts")
	}
	ids := make([]int64, 0, len(jobs))
	for _, j := range jobs {
		ids = append(ids, j.part.ID)
	}
	if err = gphotos.Requeue(c.ctx, c.Store, ids, c.now()); err != nil {
		c.log.Warn().Err(err).Msg("Couldn't queue Google Photos parts again")
		return 0
	}
	for _, j := range jobs {
		if c.gphotosQueueDownload(j.req) {
			resumed++
		}
	}
	if n-resumed > 0 {
		c.log.Info().Int("parts", n-resumed).Msg("Google Photos parts stopped when the app closed")
	}
	if resumed > 0 {
		c.log.Info().Int("parts", resumed).Msg("Resuming Google Photos downloads")
		c.publish(map[string]any{"type": "gphotos.changed"})
	}
	return resumed
}

// gphotosSweeper sweeps expired hand-overs every hour while the core runs.
func (c *Core) gphotosSweeper() {
	t := time.NewTicker(gphotosSweepEvery)
	defer t.Stop()
	for {
		select {
		case <-c.ctx.Done():
			return
		case <-t.C:
			c.gphotosSweepExpired()
			// The schedule's end, exports that arrived while a look failed, and the app's daily
			// sign-in reminder all follow this tick.
			c.gphotosAutoStart()
			c.publish(map[string]any{"type": "gphotos.changed"})
		}
	}
}

// gphotosFetchedDelta is how many bytes a part fetched since its last progress report.
func (c *Core) gphotosFetchedDelta(partID, fetched int64) int64 {
	c.gphotos.mu.Lock()
	defer c.gphotos.mu.Unlock()
	if c.gphotos.fetched == nil {
		c.gphotos.fetched = map[int64]int64{}
	}
	last, seen := c.gphotos.fetched[partID]
	c.gphotos.fetched[partID] = fetched
	if !seen || fetched < last {
		// The first report since this start, or a part that started over: count from here.
		return 0
	}
	return fetched - last
}
