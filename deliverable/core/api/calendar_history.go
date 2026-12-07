package api

import (
	"encoding/json"
	"fmt"
	"time"

	"most/core/sources/devicecalendar"
)

// The device calendar's part of the history pass (directory.md "History pass"): the platform asks
// for the next window after each calendar sync, reads its instances, and sends them back; the core
// counts who attended together. One cursor per device calendar network covers all its accounts.

const (
	// calendarHistoryPage is one page: 90 days of instances.
	calendarHistoryPage = 90 * 24 * time.Hour
	// calendarHistoryYears is how far back the pass reads, the graph's horizon.
	calendarHistoryYears = 3
	calendarHistoryJob   = "calendar"
)

// calendarHistoryCursor is a network's progress, kept in the history prefs.
type calendarHistoryCursor struct {
	// Anchor is when the pass started: it reads [Anchor - 3 years, Anchor), newest first.
	Anchor int64 `json:"anchor"`
	// Reached is the oldest start read so far; Anchor before the first page.
	Reached int64 `json:"reached"`
	// Events is the instances read so far.
	Events int64  `json:"events"`
	Err    string `json:"error,omitempty"`
}

func (cur *calendarHistoryCursor) horizon() int64 {
	return time.UnixMilli(cur.Anchor).AddDate(-calendarHistoryYears, 0, 0).UnixMilli()
}

func (cur *calendarHistoryCursor) done() bool { return cur.Anchor > 0 && cur.Reached <= cur.horizon() }

// next is the window of the next page.
func (cur *calendarHistoryCursor) next() (start, end int64) {
	return max(cur.horizon(), cur.Reached-calendarHistoryPage.Milliseconds()), cur.Reached
}

func calendarHistoryKey(network string) string { return "calendar/" + network }

func (c *Core) calendarHistoryCursor(network string) (*calendarHistoryCursor, error) {
	prefs, err := c.Store.Prefs(c.ctx, historyPrefScope)
	if err != nil {
		return nil, err
	}
	cur := &calendarHistoryCursor{}
	if raw := prefs[calendarHistoryKey(network)]; raw != "" {
		if err = json.Unmarshal([]byte(raw), cur); err != nil {
			return &calendarHistoryCursor{}, nil
		}
	}
	return cur, nil
}

func (c *Core) saveCalendarHistoryCursor(network string, cur *calendarHistoryCursor) error {
	raw, err := json.Marshal(cur)
	if err != nil {
		return err
	}
	return c.Store.SetPref(c.ctx, historyPrefScope, calendarHistoryKey(network), string(raw))
}

// calendarHistoryWindow answers calendar.history_next: the window the platform should read next, or
// none while the pass is off, paused, held by the device or done.
type calendarHistoryWindow struct {
	WindowStart int64 `json:"window_start,omitempty"`
	WindowEnd   int64 `json:"window_end,omitempty"`
	Done        bool  `json:"done,omitempty"`
}

func deviceCalendarNetwork(network string) (string, error) {
	switch network {
	case "":
		return devicecalendar.NetworkAndroid, nil
	case devicecalendar.NetworkAndroid, devicecalendar.NetworkMac:
		return network, nil
	}
	return "", fmt.Errorf("unknown device calendar network %q", network)
}

func (c *Core) calendarHistoryNext(network string) (*calendarHistoryWindow, error) {
	cur, err := c.calendarHistoryCursor(network)
	if err != nil {
		return nil, err
	}
	if cur.done() {
		return &calendarHistoryWindow{Done: true}, nil
	}
	if enabled, paused := c.historySettings(); !enabled || paused || c.historyDevice() != "" {
		return &calendarHistoryWindow{}, nil
	}
	if cur.Anchor == 0 {
		now := c.now().UnixMilli()
		cur.Anchor, cur.Reached = now, now
		if err = c.saveCalendarHistoryCursor(network, cur); err != nil {
			return nil, err
		}
	}
	start, end := cur.next()
	return &calendarHistoryWindow{WindowStart: start, WindowEnd: end}, nil
}

// calendarHistoryPage counts one page the platform read. A page for any window other than the
// cursor's next one is stale and ignored.
func (c *Core) calendarHistoryPage(req *devicecalendar.Request) (*calendarHistoryWindow, error) {
	cur, err := c.calendarHistoryCursor(req.Network)
	if err != nil {
		return nil, err
	}
	if cur.Anchor == 0 || cur.done() {
		return &calendarHistoryWindow{Done: cur.done()}, nil
	}
	if enabled, paused := c.historySettings(); !enabled || paused || c.historyDevice() != "" {
		return &calendarHistoryWindow{}, nil
	}
	if start, end := cur.next(); req.WindowStart != start || req.WindowEnd != end {
		return &calendarHistoryWindow{}, nil
	}
	res, err := devicecalendar.History(c.ctx, c.Store, req, cur.Anchor)
	if err != nil {
		cur.Err = err.Error()
		_ = c.saveCalendarHistoryCursor(req.Network, cur)
		return nil, err
	}
	cur.Reached, cur.Events, cur.Err = req.WindowStart, cur.Events+int64(res.Events), ""
	if err = c.saveCalendarHistoryCursor(req.Network, cur); err != nil {
		return nil, err
	}
	c.log.Info().Str("network", req.Network).Int("events", res.Events).Int("counted", res.Counted).
		Msg("Counted calendar history page")
	if res.Counted > 0 {
		c.markPeopleDirty()
	}
	return &calendarHistoryWindow{Done: cur.done()}, nil
}

// calendarHistorySources is each device calendar account's row in history.status.
func (c *Core) calendarHistorySources(s *HistoryStatus) ([]*HistorySource, error) {
	var out []*HistorySource
	for _, network := range []string{devicecalendar.NetworkAndroid, devicecalendar.NetworkMac} {
		accs, err := c.Store.ListAccountsByNetwork(c.ctx, network)
		if err != nil {
			return nil, err
		}
		if len(accs) == 0 {
			continue
		}
		cur, err := c.calendarHistoryCursor(network)
		if err != nil {
			return nil, err
		}
		for _, a := range accs {
			src := &HistorySource{AccountID: a.ID, Network: network, Name: a.RemoteName, Job: calendarHistoryJob, Error: cur.Err}
			if src.Name == "" {
				src.Name = a.LoginID
			}
			if cur.Anchor > 0 {
				day := (24 * time.Hour).Milliseconds()
				src.Read, src.Total = (cur.Anchor-max(cur.Reached, cur.horizon()))/day, (cur.Anchor-cur.horizon())/day
				src.Percent = int(min(100, src.Read*100/max(1, src.Total)))
				if cur.Reached < cur.Anchor {
					src.Year = time.UnixMilli(cur.Reached).Year()
				}
			}
			switch {
			case !s.Enabled:
				src.State = "off"
			case cur.done():
				src.State, src.Percent = "done", 100
			case s.Paused:
				src.State = "paused"
			case cur.Err != "":
				src.State = "error"
			case s.Hold != "":
				src.State = "waiting"
			default:
				src.State = "running"
			}
			out = append(out, src)
		}
	}
	return out, nil
}
