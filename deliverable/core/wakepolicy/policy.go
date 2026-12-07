// Package wakepolicy decides how often background work may wake a sleeping phone (battery.md "The
// policy"). It is a pure function of a snapshot of the phone's and the user's state, so the rules can
// be reviewed and tested in one place; the core gathers the inputs and applies the decision.
package wakepolicy

import (
	"fmt"
	"slices"
	"time"
)

// Levels of the Wake-ups slider (battery.md "Settings").
const (
	LevelInstant  = "instant"
	LevelBalanced = "balanced"
	LevelSaver    = "saver"
)

const (
	// MinInterval is the connection check while the phone is in use: under Telegram's ~115 s idle
	// timeout with room for a late alarm (chat-networks.md "Telegram keepalive").
	MinInterval = 60 * time.Second
	// SaverStart is where Battery saver starts before the factors.
	SaverStart = 3 * time.Minute
	// MaxCap is the longest the connection check ever waits (battery.md "The cap").
	MaxCap = 10 * time.Minute
	// PollPassEvery is how often polls may run at keepalive passes while Balanced stretches.
	PollPassEvery = 30 * time.Minute
	// InexactFrom is the interval from which the connection check uses an inexact alarm.
	InexactFrom = 5 * time.Minute
	// RecentUse and LongUnused bound the screen-off factor.
	RecentUse  = 15 * time.Minute
	LongUnused = 2 * time.Hour
	// LowBattery is the battery level, in percent, from which the policy stretches.
	LowBattery = 15
)

// Settings are the user's Wake-ups settings.
type Settings struct {
	Level string `json:"level"`
	// MaxMinutes is the cap, 1 to 10.
	MaxMinutes int `json:"max_minutes"`
	// Night is "HH:MM-HH:MM", or "off".
	Night string `json:"night"`
	// NearbyMinutes is how long nearby features stay on after the app leaves the screen: 0 (off),
	// 1, 3, 5 or 10 (battery.md "Nearby features after leaving the app").
	NearbyMinutes int `json:"nearby_minutes"`
}

// NearbyChoices are the values of NearbyMinutes.
var NearbyChoices = []int{0, 1, 3, 5, 10}

// DefaultSettings are Balanced, a 10-minute cap and nights from 23:00 to 07:00.
func DefaultSettings() Settings {
	return Settings{Level: LevelBalanced, MaxMinutes: 10, Night: "23:00-07:00", NearbyMinutes: 3}
}

// Normalize fixes out-of-range values to the defaults.
func (s Settings) Normalize() Settings {
	d := DefaultSettings()
	if s.Level != LevelInstant && s.Level != LevelBalanced && s.Level != LevelSaver {
		s.Level = d.Level
	}
	if s.MaxMinutes < 1 || s.MaxMinutes > 10 {
		s.MaxMinutes = d.MaxMinutes
	}
	if !slices.Contains(NearbyChoices, s.NearbyMinutes) {
		s.NearbyMinutes = d.NearbyMinutes
	}
	if s.Night == "" {
		s.Night = d.Night
	} else if s.Night != "off" {
		if _, _, ok := ParseNight(s.Night); !ok {
			s.Night = d.Night
		}
	}
	return s
}

// Cap is the longest connection check interval.
func (s Settings) Cap() time.Duration {
	return time.Duration(s.Normalize().MaxMinutes) * time.Minute
}

// Account is one connection that takes a keepalive.
type Account struct {
	ID      string `json:"id"`
	Network string `json:"network"`
	// Name is the network's display name, for the reasons ("Telegram").
	Name string `json:"name"`
	// Muted: the account is muted, every chat on it is muted, or its notification channel is off.
	Muted bool `json:"muted"`
	// MutedWhy says which of these, for the reason ("All Telegram chats muted").
	MutedWhy string `json:"muted_why,omitempty"`
}

// Inputs is one snapshot of everything the policy reads (battery.md "Inputs").
type Inputs struct {
	Now        time.Time `json:"now"`
	AppVisible bool      `json:"app_visible"`
	ScreenOn   bool      `json:"screen_on"`
	// ScreenOffSince is when the screen last went off (zero when on or unknown).
	ScreenOffSince time.Time `json:"screen_off_since"`
	// LastUnlock is the last unlock the core saw (zero when unknown).
	LastUnlock time.Time `json:"last_unlock"`
	// DND is the interruption filter: "off", "priority", "alarms" or "none".
	DND string `json:"dnd"`
	// DNDBypass: a message channel of most may bypass Do Not Disturb.
	DNDBypass  bool `json:"dnd_bypass"`
	PowerSave  bool `json:"power_save"`
	Charging   bool `json:"charging"`
	BatteryPct int  `json:"battery_pct"` // -1 when unknown
	Idle       bool `json:"idle"`        // Doze
	// Network is "wifi", "cellular", "none", ... ("" when unknown).
	Network string `json:"network"`
	Metered bool   `json:"metered"`
	// Night is whether Now is inside the Night hours; QuietHours whether inside notification quiet
	// hours. The core computes both in the phone's time zone.
	Night      bool `json:"night"`
	QuietHours bool `json:"quiet_hours"`
	// Accounts are the connections that take a keepalive.
	Accounts []Account `json:"accounts"`
	// NearbyOn is the shared nearby signal (the app's visibility with the grace period);
	// AppHiddenSince is when the app left the screen (zero while it is on screen) and NearbyUntil
	// when the grace ends (zero when none runs).
	NearbyOn       bool      `json:"nearby_on"`
	AppHiddenSince time.Time `json:"app_hidden_since"`
	NearbyUntil    time.Time `json:"nearby_until"`
}

// Factor is one signal the policy considered: whether it applies now and what it does.
type Factor struct {
	ID     string `json:"id"`
	Active bool   `json:"active"`
	// Label is the signal and its state ("Battery Saver on", "Screen off for 2 h").
	Label string `json:"label"`
	// Effect is what it does to the decision ("×4", "no stretch", "every 60 s").
	Effect string `json:"effect"`
	// Multiplier is the stretch factor it contributed (1 when none).
	Multiplier int `json:"multiplier"`
}

// AccountDecision is one connection's own interval.
type AccountDecision struct {
	Account
	IntervalSec int64  `json:"interval_s"`
	Reason      string `json:"reason"`
}

// Poll modes.
const (
	PollWhenDue  = "when_due"
	PollThrottle = "throttle" // at most every PollPassEvery
	PollOnWake   = "on_wake"
)

// Decision is the policy's output (battery.md "The policy").
type Decision struct {
	Level string `json:"level"`
	// LevelLabel names the level in force ("Balanced, up to 10 min").
	LevelLabel string `json:"level_label"`
	// Stretched is false when an override (Instant, app open, screen on, charging) keeps 60 s.
	Stretched bool `json:"stretched"`
	// ConnectionSec is the connection check's interval (0 when no connection needs one).
	ConnectionSec    int64             `json:"connection_s"`
	ConnectionReason string            `json:"connection_reason"`
	Exact            bool              `json:"exact"` // whether the connection check needs an exact alarm
	Accounts         []AccountDecision `json:"accounts"`
	PollMode         string            `json:"poll_mode"`
	PollEverySec     int64             `json:"poll_every_s"`
	PollReason       string            `json:"poll_reason"`
	ExactReason      string            `json:"exact_reason"`
	// NearbyReason says whether nearby features run, and for how long ("App closed 1 min ago →
	// nearby features stop in 2 min").
	NearbyReason string `json:"nearby_reason"`
	// Factors lists every signal, active ones first in rule order, then the inactive ones.
	Factors []Factor `json:"factors"`
	// Summary is one line for the wake history ("Screen off · Night → every 8 min").
	Summary string `json:"summary"`
}

// Connection is the connection check interval.
func (d Decision) Connection() time.Duration { return time.Duration(d.ConnectionSec) * time.Second }

// PollEvery is the minimum time between poll passes while throttled.
func (d Decision) PollEvery() time.Duration { return time.Duration(d.PollEverySec) * time.Second }

// ExactSchedulesReason is the one rule for exact schedules.
const ExactSchedulesReason = "Snoozes, send later, reminders and calendar always wake on time"

// Decide applies the rules of battery.md "The policy" to in under s.
func Decide(s Settings, in Inputs) Decision {
	s = s.Normalize()
	capD := s.Cap()
	d := Decision{Level: s.Level, ExactReason: ExactSchedulesReason}
	switch s.Level {
	case LevelInstant:
		d.LevelLabel = "Instant"
	case LevelSaver:
		d.LevelLabel = "Battery saver, up to " + FormatDuration(capD)
	default:
		d.LevelLabel = "Balanced, up to " + FormatDuration(capD)
	}

	var factors []Factor
	add := func(id string, active bool, label, effect string, mult int) {
		if mult < 1 {
			mult = 1
		}
		factors = append(factors, Factor{ID: id, Active: active, Label: label, Effect: effect, Multiplier: mult})
	}

	// Rules 1 to 4: overrides that keep 60 s.
	override := ""
	add("instant", s.Level == LevelInstant, "Instant", "every 60 s", 1)
	if s.Level == LevelInstant {
		override = "Instant"
	}
	add("app_open", in.AppVisible, onOff(in.AppVisible, "App open", "App closed"), "every 60 s", 1)
	if override == "" && in.AppVisible {
		override = "App open"
	}
	add("screen_on", in.ScreenOn, onOff(in.ScreenOn, "Screen on", "Screen off"), "every 60 s", 1)
	if override == "" && in.ScreenOn {
		override = "Screen on"
	}
	add("charging", in.Charging, onOff(in.Charging, "Charging", "On battery"), "no stretch", 1)
	if override == "" && in.Charging {
		override = "Charging"
	}

	// Rule 5: no network.
	noNet := in.Network == "none"
	add("no_network", noNet, onOff(noNet, "No network", "Network "+orUnknown(in.Network)), "checked every "+FormatDuration(capD), 1)

	// Rules 7 to 9: last use.
	lastUse := in.ScreenOffSince
	if in.LastUnlock.After(lastUse) {
		lastUse = in.LastUnlock
	}
	useMult, useEffect := 1, "no stretch"
	unused := time.Duration(0)
	if !in.ScreenOn && !lastUse.IsZero() {
		unused = in.Now.Sub(lastUse)
		switch {
		case unused >= LongUnused:
			useMult, useEffect = 4, "×4"
		case unused >= RecentUse:
			useMult, useEffect = 2, "×2"
		}
	}
	unlockLabel := "No unlock seen since start"
	if !in.LastUnlock.IsZero() {
		unlockLabel = "Last unlock " + FormatAgo(in.Now.Sub(in.LastUnlock)) + " ago"
	}
	useLabel := "Screen off for " + FormatAgo(unused)
	if in.LastUnlock.After(in.ScreenOffSince) {
		useLabel = "Last used " + FormatAgo(unused) + " ago"
	}
	if in.ScreenOn || lastUse.IsZero() {
		useLabel = "In use"
	}
	add("last_use", !in.ScreenOn && useMult > 1, useLabel, useEffect, useMult)
	add("last_unlock", !in.LastUnlock.IsZero(), unlockLabel, "counts as use", 1)

	nightLabel := "Night"
	if s.Night != "off" {
		nightLabel = "Night (" + nightText(s.Night) + ")"
	} else {
		nightLabel = "Night hours off"
	}
	night := in.Night && s.Night != "off"
	add("night", night, nightLabel, "×2", 2)
	add("quiet_hours", in.QuietHours, onOff(in.QuietHours, "Quiet hours", "Not in quiet hours"), "×2", 2)

	dndOn := in.DND != "" && in.DND != "off"
	dndActive := dndOn && !in.DNDBypass
	dndLabel := "Do Not Disturb off"
	dndEffect := "×2"
	if dndOn {
		dndLabel = "Do Not Disturb on"
		if in.DNDBypass {
			dndEffect = "no stretch (mux's messages may bypass it)"
		}
	}
	add("dnd", dndActive, dndLabel, dndEffect, 2)
	add("power_save", in.PowerSave, onOff(in.PowerSave, "Battery Saver on", "Battery Saver off"), "×4", 4)
	low := in.BatteryPct >= 0 && in.BatteryPct <= LowBattery
	battLabel := "Battery level unknown"
	if in.BatteryPct >= 0 {
		battLabel = fmt.Sprintf("Battery %d %%", in.BatteryPct)
	}
	add("battery_low", low, battLabel, "×2", 2)
	add("doze", in.Idle, onOff(in.Idle, "Doze", "Not in Doze"), "×2", 2)
	meteredLabel := "Unmetered network"
	if in.Metered {
		meteredLabel = "Mobile data"
		if in.Network == "wifi" {
			meteredLabel = "Metered Wi-Fi"
		}
	}
	add("metered", in.Metered, meteredLabel, "no change", 1)

	// Connection interval.
	start := MinInterval
	if s.Level == LevelSaver {
		start = SaverStart
	}
	var interval time.Duration
	var reason string
	var labels []string
	switch {
	case override != "":
		interval = MinInterval
		reason = override + " → every 60 s"
		if override == "Charging" {
			reason = "Charging → no stretch, every 60 s"
		}
	case noNet:
		interval = capD
		reason = "No network → checked every " + FormatDuration(capD)
		labels = append(labels, "No network")
	default:
		d.Stretched = true
		mult := 1
		for _, f := range factors {
			if f.Active && f.Multiplier > 1 {
				mult *= f.Multiplier
				labels = append(labels, f.Label)
			}
		}
		interval = start * time.Duration(mult)
		if s.Level == LevelSaver {
			reason = "Battery saver starts at " + FormatDuration(start)
		} else {
			reason = "Balanced starts at 60 s"
		}
		for _, f := range factors {
			if f.Active && f.Multiplier > 1 {
				reason += " · " + f.Label + " " + f.Effect
			}
		}
		if interval > capD {
			interval = capD
			reason += " → capped at " + FormatDuration(capD)
		} else {
			reason += " → every " + FormatDuration(interval)
		}
	}
	if interval > capD {
		interval = capD
	}

	// Per account: a muted network waits for the cap unless an override applies.
	var shortest time.Duration
	shortestBanded := false
	for _, a := range in.Accounts {
		ad := AccountDecision{Account: a, IntervalSec: int64(interval / time.Second), Reason: reason}
		if a.Muted && override == "" {
			why := a.MutedWhy
			if why == "" {
				why = a.Name + " muted"
			}
			ad.IntervalSec = int64(capD / time.Second)
			ad.Reason = why + " → " + a.Name + " checked every " + FormatDuration(capD)
			add("muted:"+a.ID, true, why, a.Name+" not kept alive between checks", 1)
		}
		// A network that closes idle connections is never checked just past its timeout.
		iv, banded := IdleBand(a.Network, time.Duration(ad.IntervalSec)*time.Second)
		if banded {
			ad.IntervalSec = int64(iv / time.Second)
			ad.Reason = a.Name + " closes idle connections after about 2 min → " + a.Name + " checked every " + FormatDuration(iv)
		}
		d.Accounts = append(d.Accounts, ad)
		if shortest == 0 || iv < shortest || iv == shortest && banded {
			shortest, shortestBanded = iv, banded
		}
	}
	if len(in.Accounts) > 0 {
		d.ConnectionSec = int64(shortest / time.Second)
		switch {
		case shortest == interval:
		case shortestBanded:
			reason += " · " + IdleBandNote(shortest)
		default:
			reason = "Every network that needs a check is muted → every " + FormatDuration(shortest)
		}
		d.ConnectionReason = reason
		d.Exact = shortest < InexactFrom
	} else {
		d.ConnectionReason = "No connection needs a check"
	}

	// Polls.
	switch {
	case override != "":
		d.PollMode, d.PollReason = PollWhenDue, override+" → polls when due"
	case s.Level == LevelSaver:
		d.PollMode, d.PollReason = PollOnWake, "Battery saver → polls on wake only"
	case in.PowerSave:
		d.PollMode, d.PollReason = PollOnWake, "Battery Saver on → polls on wake only"
	case night:
		d.PollMode, d.PollReason = PollOnWake, "Night → polls on wake only"
	case low:
		d.PollMode, d.PollReason = PollOnWake, battLabel+" → polls on wake only"
	default:
		d.PollMode, d.PollReason = PollThrottle, "Screen off → polls at most every "+FormatDuration(PollPassEvery)
		d.PollEverySec = int64(PollPassEvery / time.Second)
	}

	// Nearby features (battery.md "Nearby features after leaving the app"): only reported here; they
	// never change the connection check.
	grace := time.Duration(s.NearbyMinutes) * time.Minute
	switch {
	case in.NearbyOn && !in.NearbyUntil.IsZero():
		closed := "App closed " + FormatAgo(in.Now.Sub(in.AppHiddenSince)) + " ago"
		if !in.ScreenOn {
			closed = "Screen off " + FormatAgo(in.Now.Sub(in.AppHiddenSince)) + " ago"
		}
		d.NearbyReason = closed + " → nearby features stop in " + FormatLeft(in.NearbyUntil.Sub(in.Now))
		add("nearby", true, closed, "nearby features stop in "+FormatLeft(in.NearbyUntil.Sub(in.Now)), 1)
	case in.NearbyOn:
		d.NearbyReason = "App open → nearby features on"
		add("nearby", false, "Nearby features on", "while the app is open", 1)
	case grace == 0:
		d.NearbyReason = "App closed → nearby features off (no grace)"
		add("nearby", false, "Nearby features off", "stop when the app closes", 1)
	default:
		d.NearbyReason = "App closed → nearby features off"
		add("nearby", false, "Nearby features off", "stay on "+FormatDuration(grace)+" after the app closes", 1)
	}

	// Under an override nothing stretches: the stretching signals are listed, but not as active.
	if override != "" {
		for i, f := range factors {
			if f.Active && (f.Multiplier > 1 || f.ID == "no_network") {
				factors[i].Active = false
				factors[i].Effect = f.Effect + " (not while " + override + ")"
			}
		}
	}
	// Active factors first, each group in rule order.
	for _, f := range factors {
		if f.Active {
			d.Factors = append(d.Factors, f)
		}
	}
	for _, f := range factors {
		if !f.Active {
			d.Factors = append(d.Factors, f)
		}
	}

	switch {
	case len(in.Accounts) == 0:
		d.Summary = "No connection check"
	case override != "":
		d.Summary = override + " → every 60 s"
	default:
		head := "Screen off"
		if len(labels) > 0 {
			head = joinDot(labels)
		}
		d.Summary = head + " → every " + FormatDuration(d.Connection())
	}
	return d
}

// ParseNight reads "HH:MM-HH:MM" into minutes after midnight.
func ParseNight(s string) (start, end int, ok bool) {
	var h1, m1, h2, m2 int
	if n, err := fmt.Sscanf(s, "%d:%d-%d:%d", &h1, &m1, &h2, &m2); err != nil || n != 4 {
		return 0, 0, false
	}
	if h1 < 0 || h1 > 23 || h2 < 0 || h2 > 23 || m1 < 0 || m1 > 59 || m2 < 0 || m2 > 59 {
		return 0, 0, false
	}
	start, end = h1*60+m1, h2*60+m2
	return start, end, start != end
}

// InNight reports whether t (in its own location) is inside the night hours.
func InNight(night string, t time.Time) bool {
	start, end, ok := ParseNight(night)
	if !ok {
		return false
	}
	m := t.Hour()*60 + t.Minute()
	if start < end {
		return m >= start && m < end
	}
	return m >= start || m < end
}

func nightText(night string) string {
	start, end, ok := ParseNight(night)
	if !ok {
		return night
	}
	return fmt.Sprintf("%02d:%02d–%02d:%02d", start/60, start%60, end/60, end%60)
}

// FormatDuration writes an interval the way the page shows it: "60 s", "3 min", "1 h 30 min".
func FormatDuration(d time.Duration) string {
	switch {
	case d < 2*time.Minute && d%time.Minute != 0 || d < time.Minute:
		return fmt.Sprintf("%d s", int64(d/time.Second))
	case d == time.Minute:
		return "60 s"
	case d < time.Hour:
		m := int64(d / time.Minute)
		if s := int64((d % time.Minute) / time.Second); s != 0 {
			return fmt.Sprintf("%d min %d s", m, s)
		}
		return fmt.Sprintf("%d min", m)
	default:
		h, m := int64(d/time.Hour), int64((d%time.Hour)/time.Minute)
		if m == 0 {
			return fmt.Sprintf("%d h", h)
		}
		return fmt.Sprintf("%d h %d min", h, m)
	}
}

// FormatLeft writes a remaining time, rounded up to the minute from a minute: "2 min", "40 s".
func FormatLeft(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%d s", max(0, int64((d+time.Second-1)/time.Second)))
	}
	return fmt.Sprintf("%d min", int64((d+time.Minute-1)/time.Minute))
}

// FormatAgo writes an elapsed time coarsely: "30 s", "14 min", "2 h", "3 d".
func FormatAgo(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%d s", max(0, int64(d/time.Second)))
	case d < time.Hour:
		return fmt.Sprintf("%d min", int64(d/time.Minute))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d h", int64(d/time.Hour))
	default:
		return fmt.Sprintf("%d d", int64(d/(24*time.Hour)))
	}
}

func onOff(on bool, yes, no string) string {
	if on {
		return yes
	}
	return no
}

func orUnknown(s string) string {
	switch s {
	case "":
		return "unknown"
	case "wifi":
		return "Wi-Fi"
	}
	return s
}

func joinDot(xs []string) string {
	out := ""
	for i, x := range xs {
		if i > 0 {
			out += " · "
		}
		out += x
	}
	return out
}

// Networks whose server closes a connection idle for about two minutes (battery.md "Connection
// check", Idle timeouts): Telegram, about 115 s (chat-networks.md "Telegram keepalive").
var idleTimeoutNetworks = map[string]bool{"telegram": true}

// The band an idle-timeout network is never checked in: just past the timeout every check would
// reconnect, which costs more than checking under it; from IdleBandHigh on, reconnects are rare
// enough to save.
const (
	IdleBandLow  = 100 * time.Second
	IdleBandHigh = 5 * time.Minute
)

// IdleBandNote explains the band in the connection check's reason.
func IdleBandNote(iv time.Duration) string {
	return "Telegram closes idle connections after about 2 min → every " + FormatDuration(iv)
}

// IdleBand is the interval for an account of network checked every iv: IdleBandLow, with ok, when
// the network closes idle connections and iv falls between IdleBandLow and IdleBandHigh.
func IdleBand(network string, iv time.Duration) (time.Duration, bool) {
	if idleTimeoutNetworks[network] && iv > IdleBandLow && iv < IdleBandHigh {
		return IdleBandLow, true
	}
	return iv, false
}
