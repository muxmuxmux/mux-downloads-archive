package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"most/core/sources/gphotos"
)

// Google Photos (google-photos.md): parts downloaded in the core with the in-app browser's cookies,
// or read from a file the app opened, one at a time; the photo index, the export emails and the
// settings. Cookies, URLs, file names and people's names are never logged.

const gphotosScope = "gphotos"

// gphotosRuntime is the queue of parts to read and the network state. Up to the Parts at once
// setting's number of parts run together, each with its own resume offset, watchdog and retries.
type gphotosRuntime struct {
	mu    sync.Mutex
	net   gphotos.NetState
	queue []gphotosJob
	// workers is how many parts run now; running their cancels and exports, by job name.
	workers int
	running map[string]gphotosRunning
	// paused are exports whose sign-in Google refused, with that sign-in's fingerprint: their
	// other parts stop, and parts handed over with the same refused sign-in wait too, until a new
	// sign-in hands them over.
	paused map[string]string
	// queued are the part names waiting or running, so a folder scan does not queue one twice.
	queued map[string]bool
	// backoff replaces gphotos.DefaultBackoff in tests.
	backoff []time.Duration
	// transport replaces the download transport in tests.
	transport http.RoundTripper
	// sweeping is set once the hourly sweep of expired Takeout sign-ins runs.
	sweeping bool
	// autoPending is set while a look at new exports is due.
	autoPending bool
	// autoMu runs one look at new exports at a time.
	autoMu sync.Mutex
	// startupLooked is closed once the start's first look at new exports is done.
	startupLooked chan struct{}
	// fetched is each part's fetched bytes at its last progress report, for Diagnostics.
	fetched map[int64]int64
}

type gphotosJob struct {
	name string
	// exportID is a download's export, whose stored sign-in goes when its last part ends.
	exportID string
	run      func(ctx context.Context) (*gphotos.Part, gphotos.Counts, error)
	// uri is a watched folder's document, deleted after reading when the user turned that on.
	uri string
	// session fingerprints a download's cookies, to tell a new sign-in from a refused one.
	session string
}

// cookieFingerprint tells two sets of cookies apart without keeping them.
func cookieFingerprint(cookies map[string]string) string {
	keys := make([]string, 0, len(cookies))
	for k := range cookies {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	h := sha256.New()
	for _, k := range keys {
		h.Write([]byte(k + "\x00" + cookies[k] + "\x00"))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// gphotosRunning is a part being read.
type gphotosRunning struct {
	cancel   context.CancelFunc
	exportID string
}

// gphotosParallelMax and gphotosParallelDefault bound the Parts at once setting.
const (
	gphotosParallelMax     = 3
	gphotosParallelDefault = 3
)

// gphotosSettings are the Google Photos switches.
type gphotosSettings struct {
	WifiOnly    bool `json:"wifi_only"`
	DeleteAfter bool `json:"delete_after"`
	// Parallel is how many parts download at once (Parts at once), 1 to 3.
	Parallel int `json:"parallel"`
}

func (c *Core) gphotosSettings() gphotosSettings {
	s := gphotosSettings{WifiOnly: true, Parallel: gphotosParallelDefault}
	prefs, err := c.Store.Prefs(c.ctx, gphotosScope)
	if err != nil {
		return s
	}
	if v, ok := prefs["wifi_only"]; ok {
		s.WifiOnly = v == "on"
	}
	if v, ok := prefs["delete_after"]; ok {
		s.DeleteAfter = v == "on"
	}
	if v, err := strconv.Atoi(prefs["parallel"]); err == nil && v >= 1 && v <= gphotosParallelMax {
		s.Parallel = v
	}
	return s
}

func gpOnOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

// takeoutName matches an export part's file name: takeout-*.zip or .tgz, multi-part or not.
var takeoutName = regexp.MustCompile(`(?i)^takeout-[^/]*\.(zip|tgz|tar\.gz)$`)

// gphotosEnqueue adds a part to the queue and starts the worker.
func (c *Core) gphotosEnqueue(job gphotosJob) bool {
	r := &c.gphotos
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.queued == nil {
		r.queued = map[string]bool{}
	}
	if r.queued[job.name] {
		return false
	}
	// An export paused by a refused sign-in takes no part handed over with that same sign-in.
	if s, ok := r.paused[job.exportID]; ok && job.exportID != "" && job.session != "" && s == job.session {
		return false
	}
	r.queued[job.name] = true
	r.queue = append(r.queue, job)
	c.gphotosStartWorkersLocked()
	return true
}

// gphotosStartWorkersLocked starts workers up to the Parts at once setting. r.mu is held.
func (c *Core) gphotosStartWorkersLocked() {
	r := &c.gphotos
	limit := c.gphotosSettings().Parallel
	for r.workers < limit && r.workers < len(r.queue) {
		r.workers++
		go c.gphotosWorker()
	}
}

// gphotosCancelAllLocked stops every running part. r.mu is held.
func (c *Core) gphotosCancelAllLocked() {
	for _, run := range c.gphotos.running {
		run.cancel()
	}
}

// gphotosPauseExport stops an export's other parts when Google refused its sign-in: the running
// ones and the queued ones wait for a new sign-in, as the refused part does.
func (c *Core) gphotosPauseExport(exportID, session string) {
	if exportID == "" {
		return
	}
	r := &c.gphotos
	r.mu.Lock()
	if r.paused == nil {
		r.paused = map[string]string{}
	}
	r.paused[exportID] = session
	for _, run := range r.running {
		if run.exportID == exportID {
			run.cancel()
		}
	}
	kept := r.queue[:0]
	for _, j := range r.queue {
		if j.exportID == exportID {
			delete(r.queued, j.name)
			continue
		}
		kept = append(kept, j)
	}
	r.queue = kept
	r.mu.Unlock()
	if err := gphotos.PauseForSignIn(c.ctx, c.Store, exportID, c.now()); err != nil {
		c.log.Warn().Err(err).Msg("Couldn't pause a Google Photos export for a sign-in")
	}
}

func (c *Core) gphotosWorker() {
	r := &c.gphotos
	for {
		r.mu.Lock()
		if len(r.queue) == 0 || c.ctx.Err() != nil {
			r.workers--
			if r.workers == 0 {
				r.queue = nil
				r.queued = map[string]bool{}
			}
			r.mu.Unlock()
			return
		}
		job := r.queue[0]
		r.queue = r.queue[1:]
		ctx, cancel := context.WithCancel(c.ctx)
		if r.running == nil {
			r.running = map[string]gphotosRunning{}
		}
		r.running[job.name] = gphotosRunning{cancel: cancel, exportID: job.exportID}
		r.mu.Unlock()

		start := time.Now()
		p, counts, err := job.run(ctx)
		cancel()
		r.mu.Lock()
		delete(r.queued, job.name)
		delete(r.running, job.name)
		_, paused := r.paused[job.exportID]
		paused = paused && job.exportID != ""
		r.mu.Unlock()
		if errors.Is(err, gphotos.ErrSignIn) {
			c.gphotosPauseExport(job.exportID, job.session)
		} else if paused && errors.Is(err, context.Canceled) && c.ctx.Err() == nil {
			// Stopped because another part of its export needs a new sign-in: it waits for it too.
			_ = gphotos.PauseForSignIn(c.ctx, c.Store, job.exportID, c.now())
		}
		c.gphotosJobEnded(job, err)
		// One line per part, counts and bytes only: never a name, a URL or a cookie.
		ev := c.log.Info()
		if err != nil {
			ev = c.log.Warn().Str("error", gphotosErrKind(err))
		}
		if p != nil {
			ev = ev.Int64("part", p.ID).Str("origin", p.Origin).Int("index", p.Index).Str("state", p.State).
				Int64("bytes", p.Bytes).Int64("size", p.Size).Int("attempts", p.Attempts)
			if p.Mode != "" {
				// How a download was read, and what it fetched against the part's size.
				ev = ev.Str("mode", p.Mode).Int64("fetched", p.Fetched)
			}
		}
		// Key names only, never values: what the export carries that the parser does not read.
		var unknown []string
		for k, n := range counts.UnknownKeys {
			unknown = append(unknown, fmt.Sprintf("%s:%d", k, n))
		}
		sort.Strings(unknown)
		ev = ev.Int("unnamed_people", counts.Unnamed).Int("unnamed_kept", counts.UnnamedIDs).Str("unknown_keys", strings.Join(unknown, ","))
		ev.Int("sidecars", counts.Sidecars).Int("new", counts.New).Int("updated", counts.Updated).Int("unchanged", counts.Unchanged).
			Int("skipped", counts.Skipped).Int("people", counts.People).Int("with_geo", counts.WithGeo).
			Dur("took", time.Since(start)).Msg("Read a Google Photos part")
		if counts.New+counts.Updated > 0 || counts.People > 0 {
			c.markPeopleDirty()
			if c.graph != nil {
				c.graph.MainChanged()
			}
		}
		// The Accounts page's Google Photos entry follows the index (google-photos.md).
		if err := gphotos.EnsureAccount(c.ctx, c.Store); err == nil {
			c.publishAccount(gphotos.AccountID)
		}
		evt := map[string]any{"type": "gphotos.changed"}
		// The app matches the phone's photos again after every part read (google-photos.md "When").
		if err == nil && p != nil {
			evt["imported"] = true
		}
		if err == nil && p != nil && job.uri != "" && c.gphotosSettings().DeleteAfter {
			evt["delete_uri"] = job.uri
		}
		c.publish(evt)
	}
}

// gphotosErrKind names an error for the log without its text, which might hold a URL.
func gphotosErrKind(err error) string {
	switch {
	case errors.Is(err, gphotos.ErrSignIn):
		return "sign_in"
	case errors.Is(err, gphotos.ErrExpired):
		return "expired"
	case errors.Is(err, gphotos.ErrNotArchive):
		return "not_archive"
	case errors.Is(err, gphotos.ErrNotStreamable):
		return "not_streamable"
	case errors.Is(err, context.Canceled):
		return "cancelled"
	}
	return fmt.Sprintf("%T", err)
}

// openImport takes the file to import: a duplicate of the app's descriptor, or a path. A document
// from the Storage Access Framework must be read through its descriptor: reopening
// /proc/self/fd/<n> goes back to the file's path, which the app has no permission for.
func openImport(fd int, path, name string) (*os.File, error) {
	if fd > 0 {
		nfd, err := syscall.Dup(fd)
		if err != nil {
			return nil, fmt.Errorf("The file couldn't be read: %v", err)
		}
		syscall.CloseOnExec(nfd)
		return os.NewFile(uintptr(nfd), name), nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("The file couldn't be read: %v", errors.Unwrap(err))
	}
	return f, nil
}

// recoverGPhotos settles parts a stopped app left half-read (google-photos.md "Surviving a
// restart"): a download with a stored sign-in resumes; one without needs the user to sign in
// again; a folder part is read again from the start at the next look. Reading again is idempotent.
func (c *Core) recoverGPhotos() {
	// An index read before the Accounts entry existed gets its account now.
	if s, err := gphotos.IndexStats(c.ctx, c.Store); err == nil && s.Photos > 0 {
		if gphotos.EnsureAccount(c.ctx, c.Store) == nil {
			c.publishAccount(gphotos.AccountID)
		}
	}
	c.gphotosResume()
	looked := c.gphotosStartupLooked()
	// Waited for at shutdown, so it never writes after the store closes.
	c.sourcesWG.Add(1)
	go func() {
		defer c.sourcesWG.Done()
		defer func() {
			c.gphotos.mu.Lock()
			defer c.gphotos.mu.Unlock()
			select {
			case <-looked: // a second start's look
			default:
				close(looked)
			}
		}()
		c.gphotosAutoStart()
	}()
	c.gphotos.mu.Lock()
	start := !c.gphotos.sweeping
	c.gphotos.sweeping = true
	c.gphotos.mu.Unlock()
	if start {
		go c.gphotosSweeper()
	}
}

func (c *Core) gphotosBlobs(ref string) ([]byte, error) {
	if c.blobs == nil || len(ref) < 3 || strings.ContainsAny(ref, `/\.`) {
		return nil, errors.New("no blob")
	}
	return os.ReadFile(filepath.Join(c.blobs.Dir, ref[:2], ref))
}

func (c *Core) handleGPhotos(method string, params json.RawMessage) (result any, ok bool, err error) {
	ok = true
	switch method {
	case "gphotos.status":
		stats, err := gphotos.IndexStats(c.ctx, c.Store)
		if err != nil {
			return nil, ok, err
		}
		parts, err := gphotos.Parts(c.ctx, c.Store)
		if err != nil {
			return nil, ok, err
		}
		exports, err := gphotos.Exports(c.ctx, c.Store, c.now().In(c.location()), c.gphotosBlobs)
		if err != nil {
			return nil, ok, err
		}
		c.gphotos.mu.Lock()
		busy, waiting := len(c.gphotos.running) > 0, len(c.gphotos.queue)
		c.gphotos.mu.Unlock()
		devTotal, devGeo, devUnread, _ := gphotos.DeviceStats(c.ctx, c.Store)
		out := map[string]any{"stats": stats, "parts": parts, "exports": exports, "settings": c.gphotosSettings(),
			"device":  map[string]int{"total": devTotal, "with_place": devGeo, "place_unread": devUnread},
			"metered": c.gphotos.net.Metered(), "battery_low": c.gphotos.net.LowBattery(), "busy": busy, "waiting": waiting}
		for k, v := range c.gphotosStatusExtras() {
			out[k] = v
		}
		return out, ok, nil

	case "gphotos.session.save":
		// The Takeout browser's session after Setup (setup) or a sign-in.
		p, err := parse[struct {
			Cookies   map[string]string `json:"cookies"`
			AuthUser  *int              `json:"authuser"`
			UserAgent string            `json:"user_agent"`
			Account   string            `json:"account"`
			Setup     bool              `json:"setup"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		if err := c.gphotosSaveSession(p.Cookies, p.AuthUser, p.UserAgent, p.Account, p.Setup); err != nil {
			return nil, ok, err
		}
		c.publish(map[string]any{"type": "gphotos.changed"})
		return map[string]bool{"saved": true}, ok, nil

	case "gphotos.signout":
		// Sign out: the stored session goes; new exports wait for the next sign-in.
		c.gphotosSignOut()
		c.publish(map[string]any{"type": "gphotos.changed"})
		return map[string]bool{"signed_out": true}, ok, nil

	case "gphotos.tgz_tip.dismiss":
		// The .zip hint is shown once; closing it keeps it closed.
		_ = c.Store.SetPref(c.ctx, gphotosScope, gphotos.TgzTipKey, "dismissed")
		c.publish(map[string]any{"type": "gphotos.changed"})
		return map[string]bool{"dismissed": true}, ok, nil

	case "gphotos.schedule.dismiss":
		_ = c.Store.SetPref(c.ctx, gphotosScope, gphotosScheduleEnded, "")
		c.publish(map[string]any{"type": "gphotos.changed"})
		return map[string]bool{"dismissed": true}, ok, nil

	case "gphotos.download":
		p, err := parse[gphotos.Request](params)
		if err != nil {
			return nil, ok, err
		}
		if !gphotos.TakeoutEndpoints.Allows(p.URL) || (p.SourceURL != "" && !gphotos.TakeoutEndpoints.Allows(p.SourceURL)) {
			return nil, ok, errors.New("not a download link")
		}
		// A part stopped half-way (Stop, a refused sign-in) carries on from its stored offset.
		p.Resume = gphotos.HandOverResume(c.ctx, c.Store, p)
		// An export paused by a refused sign-in: a part handed over with that same sign-in waits
		// too; a new sign-in lets the export run again.
		fp := cookieFingerprint(p.Cookies)
		c.gphotos.mu.Lock()
		refused, paused := c.gphotos.paused[p.ExportID]
		if paused && refused != fp {
			delete(c.gphotos.paused, p.ExportID)
		}
		c.gphotos.mu.Unlock()
		pauseIt := func() {
			if _, err := gphotos.QueuePart(c.ctx, c.Store, p, c.now()); err == nil {
				_ = gphotos.PauseForSignIn(c.ctx, c.Store, p.ExportID, c.now())
			}
			c.publish(map[string]any{"type": "gphotos.changed"})
		}
		if paused && refused == fp {
			pauseIt()
			return map[string]bool{"queued": false}, ok, nil
		}
		// Every sign-in replaces the stored session (google-photos.md "The stored Google session"),
		// and an export that waited for it is started now.
		if err := c.gphotosSaveSession(p.Cookies, p.AuthUser, p.UserAgent, p.Account, false); err != nil {
			c.log.Warn().Str("error", fmt.Sprintf("%T", err)).Msg("Couldn't keep the Google Photos sign-in")
		}
		if p.ExportID != "" {
			_ = c.Store.SetPref(c.ctx, gphotosScope, gphotosAutoPrefix+p.ExportID, "started")
			// Signed in: the export's other parts left waiting for a sign-in wait as stopped.
			_, _ = gphotos.ClearSignIn(c.ctx, c.Store, p.ExportID, c.now().UnixMilli())
			defer c.gphotosRefreshAccount()
		}
		// Kept for a restart: the cookies and links in the secret store, the queue in the database.
		if err := c.gphotosStoreHandOver(p); err != nil {
			c.log.Warn().Str("error", fmt.Sprintf("%T", err)).Msg("Couldn't keep a Takeout part for a restart")
		}
		queued := c.gphotosQueueDownload(p)
		// Refused meanwhile, by another part with the same sign-in: this one waits too.
		c.gphotos.mu.Lock()
		refused, paused = c.gphotos.paused[p.ExportID]
		c.gphotos.mu.Unlock()
		if !queued && paused && refused == fp {
			pauseIt()
		}
		return map[string]bool{"queued": queued}, ok, nil

	case "gphotos.import":
		p, err := parse[struct {
			Path string `json:"path"`
			// FD is a descriptor the app opened (a picked or watched document); the core takes its
			// own copy before answering, so the app closes its one after the call.
			FD     int    `json:"fd"`
			Name   string `json:"name"`
			Origin string `json:"origin"` // folder or file
			URI    string `json:"uri"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		f, err := openImport(p.FD, p.Path, p.Name)
		if err != nil {
			return nil, ok, err
		}
		origin := gphotos.OriginFile
		if p.Origin == gphotos.OriginFolder {
			origin = gphotos.OriginFolder
		}
		name := p.Name
		if name == "" {
			name = filepath.Base(p.Path)
		}
		progress := func(*gphotos.Part) { c.publish(map[string]any{"type": "gphotos.changed"}) }
		queued := c.gphotosEnqueue(gphotosJob{name: name, uri: p.URI, run: func(ctx context.Context) (*gphotos.Part, gphotos.Counts, error) {
			return gphotos.ImportFile(ctx, c.Store, f, name, origin, c.now, progress)
		}})
		if !queued {
			f.Close()
		}
		return map[string]bool{"queued": queued}, ok, nil

	case "gphotos.folder":
		p, err := parse[struct {
			Files []struct {
				URI  string `json:"uri"`
				Name string `json:"name"`
				Size int64  `json:"size"`
			} `json:"files"`
			// Force is Import now: parts whose last read failed are read again too.
			Force bool `json:"force"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		parts, err := gphotos.Parts(c.ctx, c.Store)
		if err != nil {
			return nil, ok, err
		}
		done := map[string]bool{}
		for _, pt := range parts {
			// A failed part is not read again on every look, only on Import now or once it changes.
			if pt.State == gphotos.StateDone || (pt.State == gphotos.StateFailed && !p.Force) {
				done[strings.ToLower(pt.Name)+"|"+fmt.Sprint(pt.Size)] = true
			}
		}
		c.gphotos.mu.Lock()
		queued := map[string]bool{}
		for k := range c.gphotos.queued {
			queued[k] = true
		}
		c.gphotos.mu.Unlock()
		read := []string{}
		for _, f := range p.Files {
			low := strings.ToLower(f.Name)
			if !takeoutName.MatchString(f.Name) || f.Size <= 0 || done[low+"|"+fmt.Sprint(f.Size)] || queued[f.Name] {
				continue
			}
			read = append(read, f.URI)
		}
		return map[string]any{"read": read}, ok, nil

	case "gphotos.network":
		p, err := parse[struct {
			Metered bool `json:"metered"`
			// Network names the default network; a change drops the downloads' connections, which
			// resume by Range on the new one. Absent from an older app: the network is unchanged.
			Network *string `json:"network"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		if p.Network != nil {
			if *p.Network != c.gphotos.net.Network() {
				c.log.Info().Bool("metered", p.Metered).Bool("connected", *p.Network != "").Msg("Google Photos downloads follow a network change")
			}
			c.gphotos.net.SetNetwork(p.Metered, *p.Network)
		} else {
			c.gphotos.net.Set(p.Metered)
		}
		return map[string]bool{"ok": true}, ok, nil

	case "gphotos.cancel":
		// Stop (and Stop all): every part stops, the part being read and those waiting, and the
		// stored sign-ins are deleted (google-photos.md "Stop, and the app stopping").
		c.gphotos.mu.Lock()
		c.gphotosCancelAllLocked()
		for _, j := range c.gphotos.queue {
			delete(c.gphotos.queued, j.name)
		}
		c.gphotos.queue = nil
		c.gphotos.mu.Unlock()
		c.gphotosDropAllTakeouts()
		if err := gphotos.StopQueued(c.ctx, c.Store, c.now()); err != nil {
			return nil, ok, err
		}
		c.publish(map[string]any{"type": "gphotos.changed"})
		// A stopped export no longer needs a sign-in (login-and-health.md "Needs attention").
		c.publishAccount(gphotos.AccountID)
		return map[string]bool{"ok": true}, ok, nil

	case "gphotos.set_settings":
		p, err := parse[struct {
			WifiOnly    *bool `json:"wifi_only"`
			DeleteAfter *bool `json:"delete_after"`
			Parallel    *int  `json:"parallel"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		if p.Parallel != nil {
			n := min(max(*p.Parallel, 1), gphotosParallelMax)
			if err = c.Store.SetPref(c.ctx, gphotosScope, "parallel", strconv.Itoa(n)); err != nil {
				return nil, ok, err
			}
			c.gphotos.mu.Lock()
			c.gphotosStartWorkersLocked()
			c.gphotos.mu.Unlock()
		}
		for key, v := range map[string]*bool{"wifi_only": p.WifiOnly, "delete_after": p.DeleteAfter} {
			if v != nil {
				if err = c.Store.SetPref(c.ctx, gphotosScope, key, gpOnOff(*v)); err != nil {
					return nil, ok, err
				}
			}
		}
		// A download waiting for Wi-Fi checks again.
		c.gphotos.net.Set(c.gphotos.net.Metered())
		return c.gphotosSettings(), ok, nil

	case "gphotos.match_local":
		p, err := parse[struct {
			Images   []gphotos.LocalImage  `json:"images"`
			Coverage *gphotos.ScanCoverage `json:"coverage"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		n, err := gphotos.MatchLocal(c.ctx, c.Store, p.Images, p.Coverage)
		if err != nil {
			return nil, ok, err
		}
		c.log.Info().Int("images", len(p.Images)).Int("matched", n).Msg("Matched Google Photos to the phone's photos")
		c.publish(map[string]any{"type": "gphotos.changed", "matched": true})
		return map[string]int{"matched": n}, ok, nil

	case "gphotos.avatars":
		p, err := parse[struct {
			PersonID int64 `json:"person_id"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		list, err := gphotos.Avatars(c.ctx, c.Store, p.PersonID)
		return map[string]any{"photos": list}, ok, err

	case "gphotos.person_photos":
		p, err := parse[struct {
			PersonID int64  `json:"person_id"`
			Other    int64  `json:"other"`
			Limit    int    `json:"limit"`
			City     string `json:"city"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		var list []gphotos.PersonPhoto
		var total int
		if p.Other != 0 {
			list, total, err = gphotos.SharedPhotos(c.ctx, c.Store, p.PersonID, p.Other, p.Limit)
		} else {
			list, total, err = gphotos.PersonPhotos(c.ctx, c.Store, p.PersonID, p.Limit, p.City)
		}
		return map[string]any{"photos": list, "total": total}, ok, err

	case "devicephotos.sync":
		// The phone's MediaStore IDs: gone ones leave the index, new ones are read next.
		p, err := parse[struct {
			IDs      []string              `json:"ids"`
			Coverage *gphotos.ScanCoverage `json:"coverage"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		fresh, removed, err := gphotos.DeviceSync(c.ctx, c.Store, p.IDs, p.Coverage)
		if err != nil {
			return nil, ok, err
		}
		c.log.Info().Int("items", len(p.IDs)).Int("new", len(fresh)).Int("removed", removed).Msg("Synced the phone's photos")
		return map[string]any{"new": fresh}, ok, nil

	case "devicephotos.add":
		p, err := parse[struct {
			Photos []gphotos.DevicePhoto `json:"photos"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		n, err := gphotos.DeviceAdd(c.ctx, c.Store, p.Photos, c.now())
		if err != nil {
			return nil, ok, err
		}
		total, geo, unread, _ := gphotos.DeviceStats(c.ctx, c.Store)
		// Counts only: never a place or a file name.
		c.log.Info().Int("added", n).Int("indexed", total).Int("with_place", geo).Int("place_unread", unread).Msg("Indexed the phone's photos")
		return map[string]int{"added": n}, ok, nil

	case "devicephotos.needs_location":
		// Pictures whose place was read without ACCESS_MEDIA_LOCATION, to read again now it is granted.
		list, err := gphotos.NeedsLocation(c.ctx, c.Store, 300)
		return map[string]any{"photos": list}, ok, err

	case "gphotos.suggestions":
		p, err := parse[struct {
			PersonID int64  `json:"person_id"`
			URI      string `json:"uri"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		var list []gphotos.Suggestion
		if p.URI != "" {
			list, err = gphotos.SuggestionsFor(c.ctx, c.Store, p.URI, c.location())
		} else {
			list, err = gphotos.Suggestions(c.ctx, c.Store, p.PersonID, 30, c.location())
		}
		return map[string]any{"suggestions": list}, ok, err

	case "gphotos.decide":
		p, err := parse[struct {
			URI      string `json:"uri"`
			PersonID int64  `json:"person_id"`
			Accept   bool   `json:"accept"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		if err = gphotos.Decide(c.ctx, c.Store, p.URI, p.PersonID, p.Accept, c.now()); err != nil {
			return nil, ok, err
		}
		c.publish(map[string]any{"type": "gphotos.changed"})
		return map[string]bool{"ok": true}, ok, nil

	case "gphotos.people":
		p, err := parse[struct {
			Sort string `json:"sort"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		list, err := gphotos.PhotoPeople(c.ctx, c.Store, p.Sort)
		return map[string]any{"people": list}, ok, err

	case "gphotos.map_photos":
		p, err := parse[struct {
			PersonID int64  `json:"person_id"`
			Since    int64  `json:"since"`
			Cell     string `json:"cell"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		// One cell's photos, for the sheet a tap on a group of photos opens.
		if p.Cell != "" {
			list, total, err := gphotos.MapPhotosIn(c.ctx, c.Store, p.PersonID, p.Since, p.Cell, 300)
			return map[string]any{"photos": list, "total": total}, ok, err
		}
		list, total, err := gphotos.MapPhotos(c.ctx, c.Store, p.PersonID, p.Since, 5000)
		return map[string]any{"photos": list, "total": total}, ok, err

	case "gphotos.map_cells":
		// The Photos layer: per-cell counts in the viewport, at the zoom's grid (google-photos.md
		// "Photos on the Map").
		p, err := parse[struct {
			PersonID int64   `json:"person_id"`
			Since    int64   `json:"since"`
			Zoom     int     `json:"zoom"`
			South    float64 `json:"south"`
			West     float64 `json:"west"`
			North    float64 `json:"north"`
			East     float64 `json:"east"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		cells, err := gphotos.MapCells(c.ctx, c.Store, gphotos.MapQuery{PersonID: p.PersonID, Since: p.Since, Zoom: p.Zoom,
			South: p.South, West: p.West, North: p.North, East: p.East})
		return map[string]any{"cells": cells}, ok, err

	case "gphotos.faces_needed":
		// People with a Google Photos name and no picture, with the phone photos to look at. The
		// log line has counts only: who has a solo photo, only group photos, or none on the phone.
		jobs, stats, err := gphotos.FacesNeeded(c.ctx, c.Store, 20)
		if err == nil {
			c.log.Info().Int("no_picture", stats.NoPicture).Int("solo", stats.Solo).Int("multi_only", stats.MultiOnly).
				Int("no_local", stats.NoLocal).Int("jobs", len(jobs)).
				Msg("Google Photos people without a picture")
		}
		return map[string]any{"jobs": jobs, "stats": stats}, ok, err

	case "gphotos.shuffle_face":
		// Shuffle in Choose photo: the face pass picks another photo for the automatic picture.
		p, err := parse[struct {
			PersonID int64 `json:"person_id"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		shuffled, err := gphotos.ShuffleFace(c.ctx, c.Store, p.PersonID)
		if err != nil {
			return nil, ok, err
		}
		if shuffled {
			c.markPeopleDirty()
		}
		return map[string]bool{"shuffled": shuffled}, ok, nil

	case "gphotos.set_face":
		// A face the app cropped on the device becomes the Google Photos identity's picture.
		p, err := parse[struct {
			NativeID      string `json:"native_id"`
			Path          string `json:"path"`
			PhotoID       int64  `json:"photo_id"`
			SourcePhotoID int64  `json:"source_photo_id"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		if c.blobs == nil {
			return nil, ok, errors.New("no blob store")
		}
		hash, err := c.blobs.PutFile(p.Path)
		if err != nil {
			return nil, ok, err
		}
		set, err := gphotos.SetFace(c.ctx, c.Store, p.NativeID, string(c.blobs.URI(hash)), p.PhotoID, p.SourcePhotoID)
		if err != nil {
			return nil, ok, err
		}
		if set {
			c.markPeopleDirty()
		}
		return map[string]bool{"set": set}, ok, nil

	case "gphotos.add":
		// Accounts → Add a network → Google Photos: the account, before any export arrives.
		if err := gphotos.EnsureAccount(c.ctx, c.Store); err != nil {
			return nil, ok, err
		}
		c.publishAccount(gphotos.AccountID)
		return map[string]bool{"ok": true}, ok, nil

	case "gphotos.forget":
		c.gphotos.mu.Lock()
		c.gphotosCancelAllLocked()
		c.gphotos.queue = nil
		c.gphotos.mu.Unlock()
		c.gphotosDropAllTakeouts()
		c.gphotosSignOut()
		_ = c.Store.SetPref(c.ctx, gphotosScope, gphotosScheduleEnded, "")
		if err := gphotos.Forget(c.ctx, c.Store); err != nil {
			return nil, ok, err
		}
		if err := gphotos.RemoveAccount(c.ctx, c.Store); err != nil {
			return nil, ok, err
		}
		c.publish(map[string]any{"type": "account.removed", "account_id": gphotos.AccountID})
		c.markPeopleDirty()
		if c.graph != nil {
			c.graph.MainChanged()
		}
		c.publish(map[string]any{"type": "gphotos.changed"})
		return map[string]bool{"ok": true}, ok, nil
	}
	return nil, false, nil
}

// gphotosStartupLooked is closed once the start's first look at new exports is done.
func (c *Core) gphotosStartupLooked() chan struct{} {
	c.gphotos.mu.Lock()
	defer c.gphotos.mu.Unlock()
	if c.gphotos.startupLooked == nil {
		c.gphotos.startupLooked = make(chan struct{})
	}
	return c.gphotos.startupLooked
}
