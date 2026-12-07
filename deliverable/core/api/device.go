package api

import (
	"context"
	"sync"
	"time"

	"maunium.net/go/mautrix/bridgev2"

	"most/core/localmx"
	"most/core/networks"
)

// DeviceState is what the phone reports about itself (apps.md). It is logged on every change, so a
// dropped connection in the diagnostic log can be matched to what the phone was doing.
type DeviceState struct {
	ScreenOn  bool   `json:"screen_on"`
	Idle      bool   `json:"idle"`       // Doze
	PowerSave bool   `json:"power_save"` // battery saver
	Charging  bool   `json:"charging"`
	Network   string `json:"network"` // "wifi", "cellular", "none", ...
}

type deviceParams struct {
	DeviceState
	// The wake policy's other signals (battery.md "Inputs").
	policySignals
	// Reason names the event that caused the report, such as "network", "idle_exit" or "unlock".
	Reason string `json:"reason"`
	// Wake asks the core to check its connections now.
	Wake bool `json:"wake"`
}

// wakeTimeout bounds one wake check; the phone holds a wake lock for about this long.
const wakeTimeout = 12 * time.Second

type deviceTracker struct {
	mu    sync.Mutex
	state *DeviceState
}

// deviceState logs a changed device state and, when asked, checks every connection that can be
// checked with a keepalive, resetting the ones that do not answer.
func (c *Core) deviceState(p deviceParams) map[string]any {
	held := c.historyDevice()
	c.device.mu.Lock()
	prev := c.device.state
	changed := prev == nil || *prev != p.DeviceState
	st := p.DeviceState
	c.device.state = &st
	c.device.mu.Unlock()
	policyChanged := c.noteDeviceSignals(prev, st, p.policySignals, p.Reason)
	// The language model downloads only on Wi-Fi (suggested-replies.md "Language model").
	if prev == nil || prev.Network != st.Network {
		c.syncLanguageModel()
	}
	// The battery used per hour with the screen off and on (diagnostics.md).
	if p.BatteryPct != nil {
		c.diag.Battery(*p.BatteryPct, st.Charging, st.ScreenOn)
	}
	// Takeout downloads wait while Battery Saver is on or the battery is low (google-photos.md "Battery").
	c.gphotos.net.SetBattery(takeoutBatteryLow(st, p.BatteryPct))
	// Every report may follow a sleep that stopped the timer loop's clock: read the wall clock again.
	c.wakeReminderLoop()
	// The screen turning off starts the nearby grace like leaving the app does.
	c.noteScreen(st.ScreenOn)
	if changed || policyChanged {
		// The wake policy's signals too (battery.md "Inputs"); channels only as a count.
		battery := -1
		if p.BatteryPct != nil {
			battery = *p.BatteryPct
		}
		c.log.Info().Str("reason", p.Reason).Bool("screen_on", st.ScreenOn).Bool("idle", st.Idle).
			Bool("power_save", st.PowerSave).Bool("charging", st.Charging).Str("network", st.Network).
			Bool("metered", p.Metered).Int("battery_pct", battery).Str("dnd", p.DND).Bool("dnd_bypass", p.DNDBypass).
			Bool("notifications_off", p.NotificationsOff).Int("muted_channels", len(p.MutedChannels)).
			Msg("Device state")
	}
	if held != "" && c.historyDevice() == "" {
		// The device now allows the history pass (directory.md "History pass").
		c.runDirectory("history")
	}
	if policyChanged {
		// The wake policy's inputs changed (the screen went off, say): re-arm the alarm for the
		// next keepalive at the new interval.
		c.publishNextTimer()
	}
	if !p.Wake {
		return map[string]any{"checked": 0, "reset": 0}
	}
	started := time.Now()
	c.markKeepalive()
	// The phone woke for the user: polls the wake policy held may run now (battery.md "Polls").
	c.openPollWindow()
	// GitHub polls once when the device wakes (github.md "Sync"). Keepalive passes check
	// connections only: GitHub keeps its own cadence.
	c.wakeGitHub()
	c.runDirectory(p.Reason)
	c.pollRequests()
	checked, reset := c.wakeConnections(p.Reason)
	c.recordWake(p.Reason, []string{"keepalive", "polls"}, started)
	return map[string]any{"checked": checked, "reset": reset}
}

func (c *Core) wakeConnections(reason string) (checked, reset int) {
	type target struct {
		network string
		wake    func(context.Context, *bridgev2.UserLogin) networks.WakeResult
		reset   networks.SoftReset
		login   *bridgev2.UserLogin
	}
	var targets []target
	c.mu.Lock()
	for id, h := range c.bridges {
		if !h.running || h.net == nil || h.net.Wake == nil {
			continue
		}
		for _, login := range h.br.GetAllCachedUserLogins() {
			if login.Client != nil {
				targets = append(targets, target{id, h.net.Wake, h.net.Reset, login})
			}
		}
	}
	c.mu.Unlock()
	ctx, cancel := context.WithTimeout(c.ctx, wakeTimeout)
	defer cancel()
	var wg sync.WaitGroup
	var mu sync.Mutex
	// Native sources hold their own connections (email.md, Waking).
	wg.Add(1)
	go func() {
		defer wg.Done()
		ch, rs := c.wakeGmail(ctx)
		mu.Lock()
		checked, reset = checked+ch, reset+rs
		mu.Unlock()
	}()
	for _, t := range targets {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res := t.wake(ctx, t.login)
			didReset := res.Unanswered && c.resetUnanswered(t.network, t.login, t.reset, reason)
			mu.Lock()
			if res.Checked {
				checked++
			}
			if didReset {
				reset++
			}
			mu.Unlock()
		}()
	}
	wg.Wait()
	c.log.Debug().Str("reason", reason).Int("checked", checked).Int("reset", reset).Msg("Wake check done")
	return checked, reset
}

// lastDeviceState is the phone's last reported state, or nil.
func (c *Core) lastDeviceState() *DeviceState {
	c.device.mu.Lock()
	defer c.device.mu.Unlock()
	if c.device.state == nil {
		return nil
	}
	st := *c.device.state
	return &st
}

// resetUnanswered reconnects a login whose keepalive went unanswered, but only one that has been
// connected for a while: a login that is connecting or just reconnected (after a network change,
// say) is left to the connector, so the reset cannot race its own reconnect. It reports whether a
// reset was started.
func (c *Core) resetUnanswered(network string, login *bridgev2.UserLogin, soft networks.SoftReset, reason string) bool {
	accountID := localmx.AccountID(network, login.ID)
	log := c.log.With().Str("network", network).Str("account", accountID).Str("reason", reason).Logger()
	if !c.keeper.stable(accountID) {
		log.Info().Msg("Keepalive unanswered while the connection is (re)connecting; leaving it to the network")
		return false
	}
	log.Warn().Msg("Connection did not answer a keepalive after waking; reconnecting")
	if soft != nil {
		return soft(login)
	}
	return c.keeper.requestRestart(accountID, "keepalive")
}

// takeoutLowPct is the battery level at or below which Takeout downloads wait while not charging.
const takeoutLowPct = 15

// takeoutBatteryLow is whether Takeout downloads wait for the battery: Battery Saver is on, or the
// battery is at takeoutLowPct or less while not charging.
func takeoutBatteryLow(st DeviceState, pct *int) bool {
	return st.PowerSave || !st.Charging && pct != nil && *pct >= 0 && *pct <= takeoutLowPct
}
