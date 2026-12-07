// Package diagnostics is the core's on-device health recorder (diagnostics.md): a bounded list of
// issues kept in memory and in a rolling local file, and counters since the core started. Nothing
// here leaves the device.
package diagnostics

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
	"unicode/utf8"
)

// Thresholds and sizes (diagnostics.md "What is recorded", "How it is kept").
const (
	MaxIssues        = 500
	RollBytes        = 256 << 10
	SlowCall         = 500 * time.Millisecond
	BurstWindow      = 10 * time.Second
	BurstEvents      = 200
	DrainMinStretch  = 30 * time.Minute
	DrainIssuePerHr  = 4.0
	slowCallRepeat   = 10 * time.Minute
	maxDetail        = 300
	maxSource        = 80
	fileName         = "diagnostics.jsonl"
	rolledFileName   = "diagnostics.1.jsonl"
	summaryTopMethod = 10
)

// Issue kinds. The platform may record only the PlatformKinds.
const (
	KindSlowCall     = "slow_call"
	KindEventBurst   = "event_burst"
	KindReconnect    = "reconnect"
	KindBatteryDrain = "battery_drain"
	KindStartup      = "startup"
	KindFrames       = "frames"
	KindCrash        = "crash"
	KindExit         = "exit"
)

// PlatformKinds are the kinds diagnostics.record accepts.
var PlatformKinds = map[string]bool{KindStartup: true, KindFrames: true, KindCrash: true, KindExit: true}

// Issue is one recorded issue. It never carries message text, names, addresses or IDs.
type Issue struct {
	TS         int64  `json:"ts"`
	Kind       string `json:"kind"`
	Source     string `json:"source,omitempty"`
	Detail     string `json:"detail,omitempty"`
	DurationMS int64  `json:"duration_ms,omitempty"`
	Count      int    `json:"count,omitempty"`
}

// MethodStat counts one core method's calls since the core started.
type MethodStat struct {
	Method  string `json:"method"`
	Calls   int    `json:"calls"`
	Slow    int    `json:"slow"`
	MaxMS   int64  `json:"max_ms"`
	TotalMS int64  `json:"total_ms"`
}

// EventStat counts one event type since the core started.
type EventStat struct {
	Type  string `json:"type"`
	Count int    `json:"count"`
}

// Drain is the battery used over one stretch with the screen off or on, while not charging.
type Drain struct {
	EndTS    int64   `json:"end_ts"`
	Minutes  int     `json:"minutes"`
	Used     int     `json:"used_pct"`
	PerHour  float64 `json:"pct_per_hour"`
	ScreenOn bool    `json:"screen_on"`
}

// Summary is the health summary of diagnostics.snapshot.
type Summary struct {
	SinceTS    int64          `json:"since_ts"`
	Methods    []MethodStat   `json:"methods"`
	Events     []EventStat    `json:"events"`
	Reconnects map[string]int `json:"reconnects"`
	// Transfers are the bytes large downloads fetched since the core started, by source.
	Transfers   map[string]int64 `json:"transfers"`
	IssueCounts map[string]int   `json:"issue_counts"`
	DrainOff    *Drain           `json:"drain_screen_off,omitempty"`
	DrainOn     *Drain           `json:"drain_screen_on,omitempty"`
}

type eventWindow struct {
	count       int
	windowStart time.Time
	inWindow    int
	flagged     bool
}

type stretch struct {
	start    time.Time
	pct      int
	screenOn bool
}

// Recorder records issues and counters. Its methods are safe for concurrent use; a nil Recorder
// records nothing.
type Recorder struct {
	mu        sync.Mutex
	dir       string
	now       func() time.Time
	since     time.Time
	issues    []Issue // oldest first, at most MaxIssues
	fileBytes int64
	methods   map[string]*MethodStat
	lastSlow  map[string]time.Time
	events    map[string]*eventWindow
	reconns   map[string]int
	transfers map[string]int64
	stretch   *stretch
	drainOff  *Drain
	drainOn   *Drain
	closed    bool
}

// New opens the recorder in dir (the logs directory), reading back the issues kept there. now is
// the clock; nil uses time.Now.
func New(dir string, now func() time.Time) *Recorder {
	if now == nil {
		now = time.Now
	}
	r := &Recorder{dir: dir, now: now, since: now(), methods: map[string]*MethodStat{},
		lastSlow: map[string]time.Time{}, events: map[string]*eventWindow{}, reconns: map[string]int{},
		transfers: map[string]int64{}}
	if dir != "" {
		r.issues = append(readIssues(filepath.Join(dir, rolledFileName)), readIssues(filepath.Join(dir, fileName))...)
		if len(r.issues) > MaxIssues {
			r.issues = r.issues[len(r.issues)-MaxIssues:]
		}
		if fi, err := os.Stat(filepath.Join(dir, fileName)); err == nil {
			r.fileBytes = fi.Size()
		}
	}
	return r
}

func readIssues(path string) []Issue {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []Issue
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 4096), 64<<10)
	for sc.Scan() {
		var is Issue
		if json.Unmarshal(sc.Bytes(), &is) == nil && is.Kind != "" {
			out = append(out, is)
		}
	}
	return out
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := n
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}

// add keeps an issue in memory and appends it to the file; r.mu is held.
func (r *Recorder) add(is Issue) {
	if is.TS == 0 {
		is.TS = r.now().UnixMilli()
	}
	is.Source, is.Detail = clip(is.Source, maxSource), clip(is.Detail, maxDetail)
	r.issues = append(r.issues, is)
	if len(r.issues) > MaxIssues {
		r.issues = append(r.issues[:0:0], r.issues[len(r.issues)-MaxIssues:]...)
	}
	if r.dir == "" || r.closed {
		return
	}
	line, err := json.Marshal(is)
	if err != nil {
		return
	}
	line = append(line, '\n')
	path := filepath.Join(r.dir, fileName)
	if r.fileBytes+int64(len(line)) > RollBytes {
		if os.Rename(path, filepath.Join(r.dir, rolledFileName)) == nil {
			r.fileBytes = 0
		}
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	if n, err := f.Write(line); err == nil {
		r.fileBytes += int64(n)
	}
	_ = f.Close()
}

// Record keeps an issue the platform reports (diagnostics.record).
func (r *Recorder) Record(is Issue) error {
	if r == nil {
		return nil
	}
	if !PlatformKinds[is.Kind] {
		return fmt.Errorf("unknown diagnostics kind %q", is.Kind)
	}
	if is.DurationMS < 0 || is.Count < 0 {
		return errors.New("duration_ms and count must not be negative")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.add(is)
	return nil
}

// Call counts one core call and records it as an issue when it was slow; a method's repeated slow
// calls are recorded at most once per 10 minutes, and all of them are counted.
func (r *Recorder) Call(method string, d time.Duration) {
	if r == nil {
		return
	}
	ms := d.Milliseconds()
	r.mu.Lock()
	defer r.mu.Unlock()
	st := r.methods[method]
	if st == nil {
		st = &MethodStat{Method: method}
		r.methods[method] = st
	}
	st.Calls++
	st.TotalMS += ms
	st.MaxMS = max(st.MaxMS, ms)
	if d < SlowCall {
		return
	}
	st.Slow++
	now := r.now()
	if last, ok := r.lastSlow[method]; ok && now.Sub(last) < slowCallRepeat {
		return
	}
	r.lastSlow[method] = now
	r.add(Issue{TS: now.UnixMilli(), Kind: KindSlowCall, Source: method, DurationMS: ms, Count: st.Slow})
}

// Event counts one published event and records a burst once per 10-second window.
func (r *Recorder) Event(typ string) {
	if r == nil || typ == "" {
		return
	}
	now := r.now()
	r.mu.Lock()
	defer r.mu.Unlock()
	w := r.events[typ]
	if w == nil {
		w = &eventWindow{windowStart: now}
		r.events[typ] = w
	}
	w.count++
	if now.Sub(w.windowStart) >= BurstWindow {
		w.windowStart, w.inWindow, w.flagged = now, 0, false
	}
	w.inWindow++
	if w.inWindow > BurstEvents && !w.flagged {
		w.flagged = true
		r.add(Issue{TS: now.UnixMilli(), Kind: KindEventBurst, Source: typ,
			Detail: fmt.Sprintf("More than %d events in %d s", BurstEvents, int(BurstWindow.Seconds())), Count: w.inWindow})
	}
}

// Reconnect counts a dropped connection of network with its error code.
func (r *Recorder) Reconnect(network, code string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reconns[network]++
	r.add(Issue{Kind: KindReconnect, Source: network, Detail: code, Count: r.reconns[network]})
}

// Battery takes the phone's battery level with its screen and charging state (device.state). It
// closes a stretch when the screen turns on or off and records a heavy drain with the screen off.
func (r *Recorder) Battery(pct int, charging, screenOn bool) {
	if r == nil || pct < 0 || pct > 100 {
		return
	}
	now := r.now()
	r.mu.Lock()
	defer r.mu.Unlock()
	if charging {
		r.stretch = nil
		return
	}
	s := r.stretch
	if s != nil && s.screenOn == screenOn && pct <= s.pct {
		return
	}
	if s != nil && s.screenOn != screenOn {
		r.closeStretch(s, pct, now)
	}
	// A level above the stretch's start means it charged meanwhile: start over.
	r.stretch = &stretch{start: now, pct: pct, screenOn: screenOn}
}

func (r *Recorder) closeStretch(s *stretch, pct int, now time.Time) {
	dur := now.Sub(s.start)
	used := s.pct - pct
	if dur < DrainMinStretch || used < 0 {
		return
	}
	d := &Drain{EndTS: now.UnixMilli(), Minutes: int(dur.Minutes()), Used: used,
		PerHour: float64(used) / dur.Hours(), ScreenOn: s.screenOn}
	d.PerHour = float64(int(d.PerHour*10+0.5)) / 10
	if s.screenOn {
		r.drainOn = d
		return
	}
	r.drainOff = d
	if d.PerHour > DrainIssuePerHr {
		r.add(Issue{TS: d.EndTS, Kind: KindBatteryDrain, Source: "screen_off",
			Detail:     fmt.Sprintf("%.1f %% per hour over %d min with the screen off", d.PerHour, d.Minutes),
			DurationMS: dur.Milliseconds(), Count: used})
	}
}

// Issues answers the newest issues first, at most limit (100 when limit <= 0).
func (r *Recorder) Issues(limit int) []Issue {
	if r == nil {
		return []Issue{}
	}
	if limit <= 0 {
		limit = 100
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	n := min(limit, len(r.issues))
	out := make([]Issue, 0, n)
	for i := len(r.issues) - 1; i >= 0 && len(out) < n; i-- {
		out = append(out, r.issues[i])
	}
	return out
}

// Summary answers the counters: the methods with slow calls first, then by longest call.
func (r *Recorder) Summary() Summary {
	s := Summary{Methods: []MethodStat{}, Events: []EventStat{}, Reconnects: map[string]int{}, Transfers: map[string]int64{},
		IssueCounts: map[string]int{}}
	if r == nil {
		return s
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	s.SinceTS = r.since.UnixMilli()
	for _, m := range r.methods {
		s.Methods = append(s.Methods, *m)
	}
	sort.Slice(s.Methods, func(i, j int) bool {
		a, b := s.Methods[i], s.Methods[j]
		if a.Slow != b.Slow {
			return a.Slow > b.Slow
		}
		if a.MaxMS != b.MaxMS {
			return a.MaxMS > b.MaxMS
		}
		return a.Method < b.Method
	})
	if len(s.Methods) > summaryTopMethod {
		s.Methods = s.Methods[:summaryTopMethod]
	}
	for t, w := range r.events {
		s.Events = append(s.Events, EventStat{Type: t, Count: w.count})
	}
	sort.Slice(s.Events, func(i, j int) bool {
		if s.Events[i].Count != s.Events[j].Count {
			return s.Events[i].Count > s.Events[j].Count
		}
		return s.Events[i].Type < s.Events[j].Type
	})
	if len(s.Events) > summaryTopMethod {
		s.Events = s.Events[:summaryTopMethod]
	}
	for k, v := range r.reconns {
		s.Reconnects[k] = v
	}
	for k, v := range r.transfers {
		s.Transfers[k] = v
	}
	for _, is := range r.issues {
		s.IssueCounts[is.Kind]++
	}
	if r.drainOff != nil {
		d := *r.drainOff
		s.DrainOff = &d
	}
	if r.drainOn != nil {
		d := *r.drainOn
		s.DrainOn = &d
	}
	return s
}

// Clear removes the issues, in memory and on disk. The counters keep counting.
func (r *Recorder) Clear() error {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.issues = nil
	r.fileBytes = 0
	if r.dir == "" {
		return nil
	}
	var errs []error
	for _, name := range []string{fileName, rolledFileName} {
		if err := os.Remove(filepath.Join(r.dir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// Close stops writing the file; issues recorded afterwards stay in memory only.
func (r *Recorder) Close() {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.closed = true
	r.mu.Unlock()
}

// Transfer counts bytes a large download fetched, by source ("google_photos").
func (r *Recorder) Transfer(source string, bytes int64) {
	if r == nil || bytes <= 0 {
		return
	}
	r.mu.Lock()
	r.transfers[source] += bytes
	r.mu.Unlock()
}
