package api

import (
	"encoding/json"
	"runtime"
	"time"

	"most/core/directory"
)

// The history pass (directory.md "History pass"): history jobs run in the directory scheduler only
// while the user's switch is on, the pass is not paused, and the device allows background work.

const (
	historyPrefScope = "history"
	historyEnabled   = "enabled"
	historyPaused    = "paused"
)

// historyLowBattery is the battery level at or below which the pass waits unless charging.
const historyLowBattery = 20

// historySettings reads the switch (on by default) and the pause.
func (c *Core) historySettings() (enabled, paused bool) {
	prefs, err := c.Store.Prefs(c.ctx, historyPrefScope)
	if err != nil {
		return true, false
	}
	return prefs[historyEnabled] != "off", prefs[historyPaused] == "on"
}

// historyDevice says why the device holds the pass now, "" when it allows it.
func (c *Core) historyDevice() string {
	st := c.lastDeviceState()
	c.battery.mu.Lock()
	sig := c.battery.signals
	c.battery.mu.Unlock()
	return historyHold(runtime.GOOS == "android", st, sig)
}

// historyHold is the device gate: "" or the reason it is closed.
func historyHold(android bool, st *DeviceState, sig policySignals) string {
	if st == nil {
		if android {
			return "device"
		}
		return ""
	}
	switch {
	case st.Network == "none":
		return "offline"
	case sig.Metered:
		return "metered"
	case st.PowerSave:
		return "battery_saver"
	}
	if !android {
		return ""
	}
	switch {
	case !st.Charging && sig.BatteryPct != nil && *sig.BatteryPct <= historyLowBattery:
		return "low_battery"
	case !st.Charging && (st.ScreenOn || st.Idle):
		return "in_use"
	}
	return ""
}

// historyNight says whether a Night job may run: from 22:00 to 07:00 local time, or on the charger.
func historyNight(now time.Time, charging bool) bool {
	h := now.Local().Hour()
	return charging || h >= 22 || h < 7
}

// historyGate is the scheduler's gate for history jobs.
func (c *Core) historyGate(j directory.RosterJob, now time.Time) bool {
	if enabled, paused := c.historySettings(); !enabled || paused {
		return false
	}
	if c.historyDevice() != "" {
		return false
	}
	if j.Night {
		st := c.lastDeviceState()
		return historyNight(now, st != nil && st.Charging)
	}
	return true
}

// HistorySource is one account's history job in history.status.
type HistorySource struct {
	AccountID string `json:"account_id"`
	Network   string `json:"network"`
	Name      string `json:"name"`
	Job       string `json:"job"`
	// State is running, waiting, paused, off, done or error.
	State   string `json:"state"`
	Read    int64  `json:"read"`
	Total   int64  `json:"total,omitempty"`
	Percent int    `json:"percent,omitempty"`
	// Year is the oldest year read so far, 0 before the first page.
	Year  int    `json:"year,omitempty"`
	Error string `json:"error,omitempty"`
}

// HistoryStatus answers history.status.
type HistoryStatus struct {
	Enabled bool `json:"enabled"`
	Paused  bool `json:"paused"`
	// Hold is why the device holds the pass now: offline, metered, battery_saver, low_battery,
	// in_use or device (no report yet); "" when it may run.
	Hold    string           `json:"hold,omitempty"`
	Sources []*HistorySource `json:"sources"`
}

func (c *Core) historyStatus() (*HistoryStatus, error) {
	enabled, paused := c.historySettings()
	out := &HistoryStatus{Enabled: enabled, Paused: paused, Hold: c.historyDevice(), Sources: []*HistorySource{}}
	for _, t := range c.schedulerTargets() {
		rt, ok := t.(directory.RosterTarget)
		if !ok {
			continue
		}
		st, err := directory.LoadState(c.ctx, c.Store, t.AccountID(), t.Network())
		if err != nil {
			return nil, err
		}
		for _, j := range rt.RosterJobs() {
			if !j.History {
				continue
			}
			out.Sources = append(out.Sources, historySourceOf(t, st, j, out))
		}
	}
	cals, err := c.calendarHistorySources(out)
	if err != nil {
		return nil, err
	}
	out.Sources = append(out.Sources, cals...)
	return out, nil
}

func historySourceOf(t directory.Target, st *directory.State, j directory.RosterJob, s *HistoryStatus) *HistorySource {
	src := &HistorySource{AccountID: t.AccountID(), Network: t.Network(), Name: networkDisplayName(t.Network()), Job: j.Name}
	r := st.Rosters[j.Name]
	if r == nil {
		r = &directory.RosterState{}
	}
	src.Read, src.Total, src.Error = r.Read, r.Total, r.Err
	if r.Total > 0 {
		src.Percent = int(min(100, r.Read*100/r.Total))
	}
	if r.Reached > 0 {
		src.Year = time.UnixMilli(r.Reached).Year()
	}
	switch {
	case st.Mode == directory.ModeOff || !s.Enabled:
		src.State = "off"
	case j.Every == 0 && !r.Open && r.LastDone > 0:
		src.State, src.Percent = "done", 100
	case s.Paused:
		src.State = "paused"
	case r.Err != "":
		src.State = "error"
	case s.Hold != "":
		src.State = "waiting"
	default:
		src.State = "running"
	}
	return src
}

func (c *Core) handleHistory(method string, params json.RawMessage) (result any, ok bool, err error) {
	switch method {
	case "history.status":
		res, err := c.historyStatus()
		return res, true, err
	case "history.set":
		p, err := parse[struct {
			Enabled *bool `json:"enabled"`
			Paused  *bool `json:"paused"`
		}](params)
		if err != nil {
			return nil, true, err
		}
		onOff := func(b bool) string {
			if b {
				return "on"
			}
			return "off"
		}
		if p.Enabled != nil {
			if err = c.Store.SetPref(c.ctx, historyPrefScope, historyEnabled, onOff(*p.Enabled)); err != nil {
				return nil, true, err
			}
		}
		if p.Paused != nil {
			if err = c.Store.SetPref(c.ctx, historyPrefScope, historyPaused, onOff(*p.Paused)); err != nil {
				return nil, true, err
			}
		}
		c.runDirectory("history")
		c.publishNextTimer()
		res, err := c.historyStatus()
		return res, true, err
	}
	return nil, false, nil
}
