package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"most/core/sources/gmail"
	srctracking "most/core/sources/tracking"
)

// Tracking (tracking.md): deliveries, flights and bookings from stored emails and texts. The
// engine reads new items shortly after they arrive, runs the backfill once, polls the user's
// optional services at poll passes and fires its reminders as exact schedules. Logs carry counts
// only, never numbers, codes, names or text.

type trackingState struct {
	scanning atomic.Bool
	again    atomic.Bool
	polling  atomic.Bool
	looking  atomic.Bool
	// pictures is set while a picture pass runs; picturesAgain asks for one more.
	pictures      atomic.Bool
	picturesAgain atomic.Bool
	// lookbackAfter holds the lookback back after a failure (unix ms).
	lookbackAfter atomic.Int64
	kickTimer     atomic.Pointer[time.Timer]
}

func (c *Core) startTracking() {
	c.tracking = srctracking.New(srctracking.Options{
		Store: c.Store, Sink: (*sink)(c), Secrets: c.secrets, HTTP: &http.Client{Timeout: 30 * time.Second},
		Loc: c.location,
		Blobs: func(ref string) ([]byte, error) {
			if c.blobs == nil || len(ref) < 3 || strings.ContainsAny(ref, `/\.`) {
				return nil, errors.New("no blob")
			}
			return os.ReadFile(filepath.Join(c.blobs.Dir, ref[:2], ref))
		},
		PutBlob: c.putPicture, ReadBlob: c.readPicture, Logo: c.storeLogo,
	})
	if err := c.tracking.Start(c.ctx); err != nil {
		c.log.Warn().Err(err).Msg("Tracking failed to start")
		return
	}
	// Trips are gathered from what is stored, also on the update that adds them.
	_ = c.tracking.SyncTrips(c.ctx)
	c.runTrackingScan()
}

// kickTracking reads new emails and texts a moment after they arrive, coalescing bursts.
func (c *Core) kickTracking() {
	if c.tracking == nil {
		return
	}
	t := time.AfterFunc(3*time.Second, c.runTrackingScan)
	if old := c.trk.kickTimer.Swap(t); old != nil {
		old.Stop()
	}
}

// runTrackingScan runs the backfill when it is due, else reads what arrived, one run at a time.
func (c *Core) runTrackingScan() {
	if c.tracking == nil || c.ctx.Err() != nil {
		return
	}
	if !c.trk.scanning.CompareAndSwap(false, true) {
		c.trk.again.Store(true)
		return
	}
	c.sourcesWG.Add(1)
	go func() {
		defer c.sourcesWG.Done()
		for {
			c.trk.again.Store(false)
			changed := false
			if c.tracking.BackfillDue(c.ctx) {
				c.publish(map[string]any{"type": "tracking.changed"})
				started := time.Now()
				res, err := c.tracking.Backfill(c.ctx)
				if err != nil {
					c.log.Warn().Err(err).Msg("Tracking backfill failed")
				} else {
					// Counts only (safety.md).
					c.log.Info().Int("emails", res.Emails).Int("texts", res.Texts).Int("parsed", res.Parsed).Int("created", res.Created).
						Int("deliveries", res.Deliveries).Int("flights", res.Flights).Int("others", res.Others).Int("skipped", res.Skipped).
						Dur("took", time.Since(started)).Msg("Tracking backfill done")
					changed = true
				}
			} else if ch, err := c.tracking.ScanNew(c.ctx); err != nil {
				c.log.Warn().Err(err).Msg("Tracking scan failed")
			} else {
				changed = ch
			}
			if changed {
				c.tracking.UpdateAccountMessage(c.ctx)
				c.trackingChanged()
			}
			if c.ctx.Err() != nil {
				c.trk.scanning.Store(false)
				return
			}
			if c.trk.again.Load() {
				continue
			}
			c.trk.scanning.Store(false)
			// A kick between the check and the release found the scan still running and only set
			// again: take the scan back for it, unless another run already has.
			if !c.trk.again.Load() || !c.trk.scanning.CompareAndSwap(false, true) {
				return
			}
		}
	}()
}

func (c *Core) trackingChanged() {
	if c.tracking != nil {
		_ = c.tracking.SyncTrips(c.ctx)
	}
	c.markPeopleDirty()
	c.publish(map[string]any{"type": "hub.changed"})
	c.publish(map[string]any{"type": "tracking.changed"})
	c.liveChanged()
	c.publishAccount(srctracking.AccountID)
	c.publishNextTimer()
}

// fireTracking fires due reminders and archives what is over; at every timer pass.
func (c *Core) fireTracking() {
	if c.tracking == nil {
		return
	}
	n := c.tracking.FireReminders(c.ctx)
	a := c.tracking.ArchivePass(c.ctx)
	if n > 0 || a > 0 {
		c.log.Info().Int("reminders", n).Int("archived", a).Msg("Tracking reminders and archive")
		c.trackingChanged()
	}
}

// pollTracking runs the due service polls off the timer's goroutine (a poll pass).
func (c *Core) pollTracking() {
	if c.tracking == nil || c.tracking.NextPollDue(c.ctx) == 0 || c.tracking.NextPollDue(c.ctx) > time.Now().UnixMilli() {
		return
	}
	if !c.trk.polling.CompareAndSwap(false, true) {
		return
	}
	c.sourcesWG.Add(1)
	go func() {
		defer c.sourcesWG.Done()
		defer c.trk.polling.Store(false)
		if c.tracking.PollDue(c.ctx) {
			c.trackingChanged()
		}
		c.publishNextTimer()
	}()
}

// emailAccountsRunning lists the email accounts whose sessions run, for the lookback.
func (c *Core) emailAccountsRunning() map[string]*gmailHandle {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := map[string]*gmailHandle{}
	for id, h := range c.gmail {
		out[id] = h
	}
	return out
}

func (c *Core) lookbackPending() ([]string, map[string]*gmailHandle) {
	running := c.emailAccountsRunning()
	ids := make([]string, 0, len(running))
	for id, handle := range running {
		if handle.acc.Provider().Network != gmail.POP3Network {
			ids = append(ids, id)
		}
	}
	return c.tracking.LookbackPending(c.ctx, ids), running
}

// nextTrackingLookback is when the targeted lookback may run (tracking.md "Lookback"): now while an
// email account has not had it, else 0. It is a poll: it never wakes the phone.
func (c *Core) nextTrackingLookback() int64 {
	if c.tracking == nil || c.trk.looking.Load() {
		return 0
	}
	// Never in Doze or offline; leaving Doze or a network change runs a pass anyway.
	if d := c.lastDeviceState(); d != nil && (d.Idle || d.Network == "none") {
		return 0
	}
	if pending, _ := c.lookbackPending(); len(pending) == 0 {
		return 0
	}
	return max(time.Now().UnixMilli(), c.trk.lookbackAfter.Load())
}

// runTrackingLookback searches each pending email account once, off the timer's goroutine, never
// in Doze. Then Tracking reads the stored window again.
func (c *Core) runTrackingLookback() {
	due := c.nextTrackingLookback()
	if due == 0 || due > time.Now().UnixMilli() {
		return
	}
	if d := c.lastDeviceState(); d != nil && (d.Idle || d.Network == "none") {
		return
	}
	if !c.trk.looking.CompareAndSwap(false, true) {
		return
	}
	c.sourcesWG.Add(1)
	go func() {
		defer c.sourcesWG.Done()
		defer c.trk.looking.Store(false)
		pending, running := c.lookbackPending()
		stored, failed := 0, false
		for _, id := range pending {
			if c.ctx.Err() != nil {
				return
			}
			h := running[id]
			if h == nil || h.acc == nil {
				continue
			}
			started := time.Now()
			res, err := h.acc.Lookback(c.ctx, c.tracking.Settings(c.ctx).LookbackDays, srctracking.LookbackLimit)
			if err != nil {
				failed = true
				c.log.Warn().Err(err).Str("account", id).Msg("Tracking lookback failed; trying again later")
				continue
			}
			// Counts only (safety.md).
			c.log.Info().Str("account", id).Int("matched", res.Matched).Int("stored", res.Stored).Int("known", res.Known).
				Dur("took", time.Since(started)).Msg("Tracking lookback done")
			c.tracking.LookbackDone(c.ctx, id, res.Matched, res.Stored)
			stored += res.Stored
		}
		if failed {
			c.trk.lookbackAfter.Store(time.Now().Add(15 * time.Minute).UnixMilli())
		}
		if stored > 0 {
			_ = c.tracking.RescanStored(c.ctx)
			c.publish(map[string]any{"type": "hub.changed"})
		}
		c.runTrackingScan()
		c.publishNextTimer()
	}()
}

func (c *Core) nextTrackingPoll() int64 {
	if c.tracking == nil || c.trk.polling.Load() {
		return 0
	}
	return c.tracking.NextPollDue(c.ctx)
}

func (c *Core) nextTrackingReminder() int64 {
	if c.tracking == nil {
		return 0
	}
	return c.tracking.NextReminderDue(c.ctx)
}

// TrackingStatus is the tracking.status answer.
type TrackingStatus struct {
	srctracking.Settings
	srctracking.Active
	Backfill srctracking.BackfillResult  `json:"backfill"`
	Services []srctracking.ServiceStatus `json:"services"`
}

func (c *Core) trackingStatus() (*TrackingStatus, error) {
	if c.tracking == nil {
		return nil, errors.New("tracking is not running")
	}
	a, err := c.tracking.CountActive(c.ctx)
	if err != nil {
		return nil, err
	}
	return &TrackingStatus{Settings: c.tracking.Settings(c.ctx), Active: a, Backfill: c.tracking.LastBackfill(c.ctx),
		Services: c.tracking.ServiceStatuses(c.ctx)}, nil
}

func (c *Core) handleTracking(method string, params json.RawMessage) (result any, ok bool, err error) {
	if !strings.HasPrefix(method, "tracking.") {
		return nil, false, nil
	}
	ok = true
	if c.tracking == nil {
		return nil, ok, errors.New("tracking is not running")
	}
	switch method {
	case "tracking.status":
		st, err := c.trackingStatus()
		return st, ok, err
	case "tracking.set":
		p, err := parse[srctracking.Change](params)
		if err != nil {
			return nil, ok, err
		}
		if err = c.tracking.Set(c.ctx, p); err != nil {
			return nil, ok, err
		}
		if p.LookbackDays != nil {
			// A new window searches the servers and reads the mail again.
			_ = c.tracking.Rescan(c.ctx)
		}
		if p.Enabled != nil && *p.Enabled || p.LookbackDays != nil {
			c.runTrackingScan()
		}
		c.trackingChanged()
		st, err := c.trackingStatus()
		return st, ok, err
	case "tracking.set_key":
		p, err := parse[struct {
			Service string `json:"service"`
			Key     string `json:"key"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		if err = c.tracking.SetKey(c.ctx, p.Service, p.Key); err != nil {
			return nil, ok, err
		}
		c.log.Info().Str("service", p.Service).Bool("set", p.Key != "").Msg("Tracking service key changed")
		c.trackingChanged()
		st, err := c.trackingStatus()
		return st, ok, err
	case "tracking.rescan":
		if err = c.tracking.Rescan(c.ctx); err != nil {
			return nil, ok, err
		}
		c.runTrackingScan()
		st, err := c.trackingStatus()
		return st, ok, err
	case "tracking.live":
		live, err := c.trackingLive()
		return live, ok, err
	case "tracking.card":
		p, err := parse[struct {
			ConversationID int64 `json:"conversation_id"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		card, err := c.tracking.Card(c.ctx, p.ConversationID)
		return card, ok, err
	case "tracking.split_auto":
		p, err := parse[struct {
			ConversationID int64 `json:"conversation_id"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		if err = c.tracking.SplitAuto(c.ctx, p.ConversationID); err != nil {
			return nil, ok, err
		}
		c.trackingChanged()
		return nil, ok, nil
	case "tracking.mark_delivered":
		p, err := parse[struct {
			ConversationID int64 `json:"conversation_id"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		if err = c.tracking.MarkDelivered(c.ctx, p.ConversationID); err != nil {
			return nil, ok, err
		}
		// The Live Updates hear of it at once: Delivered ends one with its 10-minute notice.
		c.trackingChanged()
		card, err := c.tracking.Card(c.ctx, p.ConversationID)
		return card, ok, err
	case "tracking.trip_split", "tracking.trip_join", "tracking.trip_candidates":
		p, err := parse[struct {
			ConversationID int64 `json:"conversation_id"`
			// Into is the trip, or an item chat of the trip, to add the item to.
			Into int64 `json:"into_conversation_id"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		switch method {
		case "tracking.trip_candidates":
			list, err := c.tracking.TripCandidates(c.ctx, p.ConversationID)
			return list, ok, err
		case "tracking.trip_split":
			err = c.tracking.SplitFromTrip(c.ctx, p.ConversationID)
		default:
			err = c.tracking.JoinTrip(c.ctx, p.ConversationID, p.Into)
		}
		if err != nil {
			return nil, ok, err
		}
		c.trackingChanged()
		return nil, ok, nil
	case "tracking.refresh":
		p, err := parse[struct {
			ConversationID int64 `json:"conversation_id"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		id := c.tracking.RowOfConversation(c.ctx, p.ConversationID)
		if id == 0 {
			return nil, ok, errors.New("not a tracking chat")
		}
		changed, perr := c.tracking.Poll(c.ctx, id)
		if changed {
			c.trackingChanged()
		}
		card, err := c.tracking.Card(c.ctx, p.ConversationID)
		if perr != nil && err == nil {
			err = perr
		}
		return card, ok, err
	}
	return nil, ok, errors.New("unknown method " + method)
}
