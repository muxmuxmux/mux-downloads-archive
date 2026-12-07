package api

import (
	"strconv"
	"sync"
	"time"

	srctracking "most/core/sources/tracking"
	"most/core/store"
	trk "most/core/tracking"
)

// Android Live Updates (tracking.md "Android Live Updates"): tracking.live lists the candidates, and
// a tracking.live event follows every Tracking change and each live tick. The tick is a poll under
// the wake policy: it never sets an alarm (battery.md "Polls").

// liveState keeps the last live tick and a short-lived answer to "is anything near its window", so
// the timer loop does not read the store at every pass.
type liveState struct {
	mu      sync.Mutex
	last    int64
	any     bool
	checked time.Time
	logged  string
}

// liveRecheck is how long the "anything near its window" answer is kept.
const liveRecheck = time.Minute

// TrackingLive is the tracking.live answer.
type TrackingLive struct {
	srctracking.LiveSettings
	Entries []trk.LiveEntry `json:"entries"`
}

func (c *Core) trackingLive() (*TrackingLive, error) {
	out := &TrackingLive{Entries: []trk.LiveEntry{}}
	if c.tracking == nil {
		return out, nil
	}
	out.LiveSettings = c.tracking.Settings(c.ctx).LiveSettings
	entries, err := c.tracking.LiveCandidates(c.ctx)
	if err != nil {
		return nil, err
	}
	// A chat whose profile is off at the time gets no Live Update; quiet hours do not count, since
	// a Live Update is silent anyway (tracking.md "Rules it follows").
	m, _ := c.Store.LoadMembership(c.ctx)
	now := time.Now()
	counts := map[string]int{}
	for i := range entries {
		if m != nil {
			if conv, err := c.Store.ConversationLite(c.ctx, entries[i].ConversationID); err == nil && conv != nil {
				entries[i].Muted = m.Decide(conv, now, c.location(), nil, false).Level == store.LevelOff
			}
		}
		counts[entries[i].Kind]++
	}
	out.Entries = entries
	c.liveRemember(trk.LiveNeedsTicks(entries))
	// Counts only (safety.md), once per change.
	key := ""
	for _, k := range []string{trk.KindDelivery, trk.KindFlight, trk.KindRide} {
		key += k + ":" + strconv.Itoa(counts[k]) + " "
	}
	c.liveUpd.mu.Lock()
	changed := key != c.liveUpd.logged
	c.liveUpd.logged = key
	c.liveUpd.mu.Unlock()
	if changed {
		c.log.Info().Int("deliveries", counts[trk.KindDelivery]).Int("flights", counts[trk.KindFlight]).
			Int("rides", counts[trk.KindRide]).Msg("Live update candidates")
	}
	return out, nil
}

// liveRemember keeps whether anything near its window changes with time (needs live ticks).
func (c *Core) liveRemember(any bool) {
	c.liveUpd.mu.Lock()
	c.liveUpd.any, c.liveUpd.checked = any, time.Now()
	c.liveUpd.mu.Unlock()
}

// liveForget drops the kept answer, after a Tracking change.
func (c *Core) liveForget() {
	c.liveUpd.mu.Lock()
	c.liveUpd.checked = time.Time{}
	c.liveUpd.mu.Unlock()
}

// liveAny is whether anything is in or near its Live Update window, read again after liveRecheck.
func (c *Core) liveAny() bool {
	c.liveUpd.mu.Lock()
	fresh := !c.liveUpd.checked.IsZero() && time.Since(c.liveUpd.checked) < liveRecheck
	any := c.liveUpd.any
	c.liveUpd.mu.Unlock()
	if fresh {
		return any
	}
	if c.tracking == nil {
		return false
	}
	entries, err := c.tracking.LiveCandidates(c.ctx)
	if err != nil {
		return false
	}
	c.liveRemember(trk.LiveNeedsTicks(entries))
	return trk.LiveNeedsTicks(entries)
}

// nextLiveTick is when the next live tick is due; 0 while nothing is near its window.
func (c *Core) nextLiveTick() int64 {
	if c.tracking == nil {
		return 0
	}
	any := c.liveAny()
	c.liveUpd.mu.Lock()
	last := c.liveUpd.last
	c.liveUpd.mu.Unlock()
	return trk.NextLiveTick(time.Now().UnixMilli(), last, any)
}

// runLiveTick announces a tick when one is due, at a poll pass.
func (c *Core) runLiveTick() {
	due := c.nextLiveTick()
	now := time.Now().UnixMilli()
	if due == 0 || due > now {
		return
	}
	c.liveUpd.mu.Lock()
	c.liveUpd.last = now
	c.liveUpd.mu.Unlock()
	c.publish(map[string]any{"type": "tracking.live"})
}

// liveChanged announces a Tracking change to the Live Updates.
func (c *Core) liveChanged() {
	c.liveForget()
	c.publish(map[string]any{"type": "tracking.live"})
}
