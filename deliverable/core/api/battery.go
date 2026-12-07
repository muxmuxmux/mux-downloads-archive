package api

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"most/core/graph"
	"most/core/localmx"
	"most/core/sources/arrivals"
	"most/core/wakepolicy"
)

// The wake policy's glue (battery.md): the core gathers the policy's inputs, applies its decision
// to the connection check and the polls, records each wake-up, and answers Settings → Battery.

const batteryScope = "battery"

// policySignals are the phone's signals for the wake policy that the diagnostic log does not need.
type policySignals struct {
	Metered          bool     `json:"metered"`
	BatteryPct       *int     `json:"battery_pct"`
	DND              string   `json:"dnd"`
	DNDBypass        bool     `json:"dnd_bypass"`
	NotificationsOff bool     `json:"notifications_off"`
	MutedChannels    []string `json:"muted_channels"`
}

type batteryState struct {
	mu       sync.Mutex
	signals  policySignals
	settings *wakepolicy.Settings
	// screenOffSince is when the screen last went off; lastUnlock the last unlock report.
	screenOffSince time.Time
	lastUnlock     time.Time
	// lastPollPass is when polls last ran, kept across restarts (passLoaded: read back); wakeUntil
	// lets polls run for a short while after a device wake even when the policy holds them for
	// wake-ups.
	lastPollPass time.Time
	passLoaded   bool
	wakeUntil    time.Time
	history      *wakepolicy.History
	// cached is the last decision and when it was made; it is dropped when an input changes.
	cached   *wakepolicy.Decision
	cachedAt time.Time
	// gen counts input changes; a decision computed before the latest one is never cached, so a
	// concurrent computation cannot leave a stale decision behind (b.mu).
	gen uint64
	// loggedKey is the outcome last written to the log.
	loggedKey string
}

// decisionTTL bounds how long a cached decision is used while no input changed: night, quiet hours
// and the time since the screen went off move on their own.
const decisionTTL = 15 * time.Second

// pollWakeWindow is how long after a device wake polls may run when held for wake-ups.
const pollWakeWindow = 2 * time.Minute

func (c *Core) wakeHistory() *wakepolicy.History {
	b := &c.battery
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.history == nil {
		b.history = wakepolicy.NewHistory(wakepolicy.HistorySize, c.startedAt)
	}
	return b.history
}

// batterySettings reads the Wake-ups settings (the battery preference scope).
func (c *Core) batterySettings() wakepolicy.Settings {
	b := &c.battery
	b.mu.Lock()
	if b.settings != nil {
		s := *b.settings
		b.mu.Unlock()
		return s
	}
	b.mu.Unlock()
	s := wakepolicy.DefaultSettings()
	if prefs, err := c.Store.Prefs(c.ctx, batteryScope); err == nil {
		if v := prefs["level"]; v != "" {
			s.Level = v
		}
		if n, err := strconv.Atoi(prefs["max_minutes"]); err == nil {
			s.MaxMinutes = n
		}
		if v := prefs["night"]; v != "" {
			s.Night = v
		}
		if n, err := strconv.Atoi(prefs["nearby_minutes"]); err == nil {
			s.NearbyMinutes = n
		}
	}
	s = s.Normalize()
	b.mu.Lock()
	b.settings = &s
	b.mu.Unlock()
	return s
}

func (c *Core) setBatterySettings(level *string, maxMinutes *int, night *string, nearby *int) error {
	s := c.batterySettings()
	if level != nil {
		s.Level = *level
	}
	if maxMinutes != nil {
		s.MaxMinutes = *maxMinutes
	}
	if night != nil {
		s.Night = *night
	}
	if nearby != nil {
		s.NearbyMinutes = *nearby
	}
	s = s.Normalize()
	for k, v := range map[string]string{"level": s.Level, "max_minutes": strconv.Itoa(s.MaxMinutes), "night": s.Night,
		"nearby_minutes": strconv.Itoa(s.NearbyMinutes)} {
		if err := c.Store.SetPref(c.ctx, batteryScope, k, v); err != nil {
			return err
		}
	}
	c.battery.mu.Lock()
	c.battery.settings = &s
	c.battery.mu.Unlock()
	c.log.Info().Str("wake_level", s.Level).Int("max_minutes", s.MaxMinutes).Str("night", s.Night).
		Int("nearby_minutes", s.NearbyMinutes).Msg("Wake-up settings changed")
	c.batteryChanged()
	// A new grace applies to one that is running.
	c.nearbyUpdate()
	return nil
}

// batteryChanged drops the cached decision and re-arms the alarm, after an input changed.
func (c *Core) batteryChanged() {
	c.battery.mu.Lock()
	c.battery.cached = nil
	c.battery.gen++
	c.battery.mu.Unlock()
	c.publishNextTimer()
}

// noteDeviceSignals records the policy's signals from one device report and the screen and unlock
// times. It reports whether anything the policy reads changed.
func (c *Core) noteDeviceSignals(prev *DeviceState, st DeviceState, sig policySignals, reason string) bool {
	now := c.now()
	b := &c.battery
	b.mu.Lock()
	defer b.mu.Unlock()
	changed := prev == nil || *prev != st
	if !st.ScreenOn && (prev == nil || prev.ScreenOn || b.screenOffSince.IsZero()) {
		b.screenOffSince = now
		if prev == nil {
			// After a start, the screen counts as off since the core started.
			b.screenOffSince = c.startedAt
		}
	}
	if st.ScreenOn {
		b.screenOffSince = time.Time{}
	}
	if reason == "unlock" {
		b.lastUnlock = now
		changed = true
	}
	slices.Sort(sig.MutedChannels)
	if !signalsEqual(b.signals, sig) {
		changed = true
	}
	b.signals = sig
	if changed {
		b.cached = nil
		b.gen++
	}
	return changed
}

func signalsEqual(a, b policySignals) bool {
	pa, pb := -1, -1
	if a.BatteryPct != nil {
		pa = *a.BatteryPct
	}
	if b.BatteryPct != nil {
		pb = *b.BatteryPct
	}
	return a.Metered == b.Metered && pa == pb && a.DND == b.DND && a.DNDBypass == b.DNDBypass &&
		a.NotificationsOff == b.NotificationsOff && slices.Equal(a.MutedChannels, b.MutedChannels)
}

// keepaliveAccounts lists the running logins that take the shared keepalive.
func (c *Core) keepaliveAccounts() []wakepolicy.Account {
	var out []wakepolicy.Account
	c.mu.Lock()
	for network, h := range c.bridges {
		if !h.running || h.net == nil || h.net.Wake == nil {
			continue
		}
		for _, login := range h.br.GetAllCachedUserLogins() {
			// An IRC login closed while the app is not open needs no keepalive (irc.md).
			if h.net.KeepaliveWanted == nil || h.net.KeepaliveWanted(login) {
				out = append(out, wakepolicy.Account{ID: localmx.AccountID(network, login.ID), Network: network})
			}
		}
	}
	c.mu.Unlock()
	slices.SortFunc(out, func(a, b wakepolicy.Account) int { return strings.Compare(a.ID, b.ID) })
	return out
}

// allChatsMuted reports whether an account has chats and every one of them is muted.
func (c *Core) allChatsMuted(ctx context.Context, accountID string) bool {
	var total, unmuted int
	err := c.Store.DB.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(CASE WHEN muted = 0 THEN 1 ELSE 0 END), 0)
		FROM most_conversation WHERE account_id = ?`, accountID).Scan(&total, &unmuted)
	return err == nil && total > 0 && unmuted == 0
}

// policyInputs gathers one snapshot of the policy's inputs (battery.md "Inputs").
func (c *Core) policyInputs(s wakepolicy.Settings) wakepolicy.Inputs {
	now := c.now()
	loc := c.location()
	in := wakepolicy.Inputs{Now: now, AppVisible: c.appVisible(), BatteryPct: -1, DND: "off"}
	if st := c.lastDeviceState(); st != nil {
		in.ScreenOn, in.Idle, in.PowerSave, in.Charging, in.Network = st.ScreenOn, st.Idle, st.PowerSave, st.Charging, st.Network
	} else {
		// No platform reports (the Mac during development): count the device as in use.
		in.ScreenOn = true
	}
	b := &c.battery
	b.mu.Lock()
	sig := b.signals
	in.ScreenOffSince, in.LastUnlock = b.screenOffSince, b.lastUnlock
	b.mu.Unlock()
	in.Metered, in.DNDBypass = sig.Metered, sig.DNDBypass
	if sig.DND != "" {
		in.DND = sig.DND
	}
	if sig.BatteryPct != nil {
		in.BatteryPct = *sig.BatteryPct
	}
	if s.Night != "off" {
		in.Night = wakepolicy.InNight(s.Night, now.In(loc))
	}
	in.NearbyOn, in.AppHiddenSince, in.NearbyUntil = c.nearbyNow()
	if q, err := c.quiet(c.ctx); err == nil {
		_, in.QuietHours = q.Ceiling(now, loc)
	}
	for _, a := range c.keepaliveAccounts() {
		a.Name = networkDisplayName(a.Network)
		switch {
		case sig.NotificationsOff:
			a.Muted, a.MutedWhy = true, "Notifications off"
		case slices.Contains(sig.MutedChannels, a.ID) || slices.Contains(sig.MutedChannels, a.Network):
			a.Muted, a.MutedWhy = true, a.Name+" notifications off"
		case c.accountMuted(c.ctx, a.ID):
			a.Muted, a.MutedWhy = true, a.Name+" muted"
		case c.allChatsMuted(c.ctx, a.ID):
			a.Muted, a.MutedWhy = true, "All "+a.Name+" chats muted"
		}
		in.Accounts = append(in.Accounts, a)
	}
	return in
}

// wakeDecision is the policy's current decision, cached briefly.
func (c *Core) wakeDecision() wakepolicy.Decision {
	b := &c.battery
	b.mu.Lock()
	if b.cached != nil && time.Since(b.cachedAt) < decisionTTL {
		d := *b.cached
		b.mu.Unlock()
		return d
	}
	gen := b.gen
	b.mu.Unlock()
	s := c.batterySettings()
	d := wakepolicy.Decide(s, c.policyInputs(s))
	c.keepDecision(d, gen)
	return d
}

// keepDecision caches a fresh decision and logs it when its outcome changed, so the diagnostic log
// shows what the policy decided and why (battery.md "The policy").
func (c *Core) keepDecision(d wakepolicy.Decision, gen uint64) {
	var active []string
	muted := 0
	for _, f := range d.Factors {
		switch {
		case !f.Active:
		case strings.HasPrefix(f.ID, "muted:"):
			muted++ // account IDs stay out of the log
		default:
			active = append(active, f.ID)
		}
	}
	key := fmt.Sprintf("%s|%d|%v|%s|%d|%s|%d", d.Level, d.ConnectionSec, d.Exact, d.PollMode, d.PollEverySec, strings.Join(active, ","), muted)
	b := &c.battery
	b.mu.Lock()
	if b.gen == gen {
		// Inputs changed while this decision was computed: the next call computes it again.
		b.cached, b.cachedAt = &d, time.Now()
	}
	changed := key != b.loggedKey
	b.loggedKey = key
	b.mu.Unlock()
	if changed {
		c.log.Info().Str("wake_level", d.Level).Int64("connection_s", d.ConnectionSec).Bool("exact", d.Exact).
			Str("poll_mode", d.PollMode).Strs("active", active).Int("muted_accounts", muted).
			Str("reason", d.ConnectionReason).Str("polls", d.PollReason).Msg("Wake policy")
	}
}

// lastPollPassPref keeps when polls last ran, so a restart does not start a pass early.
const lastPollPassPref = "last_poll_pass"

// loadPollPass reads the last poll pass's time back after a start, once. A time ahead of the clock
// (the clock was set back) is ignored.
func (c *Core) loadPollPass() {
	b := &c.battery
	b.mu.Lock()
	loaded := b.passLoaded
	b.mu.Unlock()
	if loaded {
		return
	}
	var last time.Time
	if prefs, err := c.Store.Prefs(c.ctx, batteryScope); err == nil {
		if ms, err := strconv.ParseInt(prefs[lastPollPassPref], 10, 64); err == nil && ms > 0 {
			last = time.UnixMilli(ms)
		}
	}
	b.mu.Lock()
	if !b.passLoaded {
		b.passLoaded = true
		if b.lastPollPass.IsZero() && !last.After(time.Now()) {
			b.lastPollPass = last
		}
	}
	b.mu.Unlock()
}

// pollsAllowed reports whether a poll pass may run now (battery.md "Polls").
func (c *Core) pollsAllowed() bool {
	c.loadPollPass()
	d := c.wakeDecision()
	now := time.Now()
	b := &c.battery
	b.mu.Lock()
	defer b.mu.Unlock()
	if now.Before(b.wakeUntil) {
		return true
	}
	switch d.PollMode {
	case wakepolicy.PollThrottle:
		return b.lastPollPass.IsZero() || now.Sub(b.lastPollPass) >= d.PollEvery()
	case wakepolicy.PollOnWake:
		return false
	}
	return true
}

// pollsHeldUntil is when held polls may next run (0: not held; -1: only on a device wake).
func (c *Core) pollsHeldUntil() int64 {
	if c.pollsAllowed() {
		return 0
	}
	d := c.wakeDecision()
	if d.PollMode != wakepolicy.PollThrottle {
		return -1
	}
	c.battery.mu.Lock()
	defer c.battery.mu.Unlock()
	return c.battery.lastPollPass.Add(d.PollEvery()).UnixMilli()
}

func (c *Core) markPollPass() {
	now := time.Now()
	c.battery.mu.Lock()
	c.battery.lastPollPass = now
	c.battery.passLoaded = true
	c.battery.mu.Unlock()
	if err := c.Store.SetPref(c.ctx, batteryScope, lastPollPassPref, strconv.FormatInt(now.UnixMilli(), 10)); err != nil && c.ctx.Err() == nil {
		c.log.Warn().Err(err).Msg("Failed to keep the last poll pass")
	}
}

// openPollWindow lets polls run for a short while after a device wake.
func (c *Core) openPollWindow() {
	c.battery.mu.Lock()
	c.battery.wakeUntil = time.Now().Add(pollWakeWindow)
	c.battery.mu.Unlock()
}

// recordWake adds one wake-up to the history.
func (c *Core) recordWake(trigger string, ran []string, started time.Time) {
	d := c.wakeDecision()
	c.wakeHistory().Add(wakepolicy.Wake{TS: started.UnixMilli(), Trigger: trigger, Ran: ran,
		AwakeMS: time.Since(started).Milliseconds(), Reason: d.Summary})
}

// ---- Settings → Battery ----

// BatteryFeature is one background feature's row (battery.md "Settings → Battery").
type BatteryFeature struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	On      bool   `json:"on"`
	State   string `json:"state"`
	Cadence string `json:"cadence"`
	LastTS  int64  `json:"last_ts,omitempty"`
	NextTS  int64  `json:"next_ts,omitempty"`
	// Link names where its settings are: "accounts", "graph", "language", "contacts", "privacy", "".
	Link string `json:"link,omitempty"`
}

// BatterySchedule is one schedule's next due time.
type BatterySchedule struct {
	Owner string `json:"owner"`
	DueTS int64  `json:"due_ts"`
	Exact bool   `json:"exact"`
}

// BatteryStatus answers battery.status.
type BatteryStatus struct {
	Settings  wakepolicy.Settings `json:"settings"`
	Inputs    wakepolicy.Inputs   `json:"inputs"`
	Decision  wakepolicy.Decision `json:"decision"`
	Schedules []BatterySchedule   `json:"schedules"`
	// NextWakeTS is the alarm the platform holds, and whether it is exact.
	NextWakeTS    int64            `json:"next_wake_ts"`
	NextWakeExact bool             `json:"next_wake_exact"`
	LastCheckTS   int64            `json:"last_check_ts"`
	PollsHeld     int64            `json:"polls_held_until"`
	Features      []BatteryFeature `json:"features"`
	SinceTS       int64            `json:"since_ts"`
}

func (c *Core) batteryStatus() (*BatteryStatus, error) {
	c.battery.mu.Lock()
	gen := c.battery.gen
	c.battery.mu.Unlock()
	s := c.batterySettings()
	in := c.policyInputs(s)
	d := wakepolicy.Decide(s, in)
	c.keepDecision(d, gen)
	st := &BatteryStatus{Settings: s, Inputs: in, Decision: d, SinceTS: c.startedAt.UnixMilli(),
		PollsHeld: c.pollsHeldUntil()}
	dues, err := c.timerDues()
	if err != nil {
		return nil, err
	}
	for _, x := range dues {
		if x.due > 0 {
			st.Schedules = append(st.Schedules, BatterySchedule{Owner: x.owner, DueTS: x.due, Exact: x.exact})
		}
	}
	st.NextWakeTS, st.NextWakeExact, _ = c.nextWake()
	c.keepalive.mu.Lock()
	if !c.keepalive.last.IsZero() {
		st.LastCheckTS = c.keepalive.last.UnixMilli()
	}
	c.keepalive.mu.Unlock()
	st.Features = c.batteryFeatures(d)
	return st, nil
}

func (c *Core) batteryFeatures(d wakepolicy.Decision) []BatteryFeature {
	ctx := c.ctx
	accounts, _ := c.Store.ListAccounts(ctx)
	byNetwork := map[string]int{}
	for _, a := range accounts {
		byNetwork[a.Network]++
	}
	var out []BatteryFeature

	// The connection check.
	{
		f := BatteryFeature{ID: "keepalive", Title: "Connection check", Link: "accounts"}
		var names []string
		for _, a := range d.Accounts {
			if !slices.Contains(names, a.Name) {
				names = append(names, a.Name)
			}
		}
		if len(names) > 0 {
			f.On = true
			f.State = "Keeps " + strings.Join(names, ", ") + " connected"
			f.Cadence = "Every " + wakepolicy.FormatDuration(d.Connection())
			if !d.Exact {
				f.Cadence += ", inexact alarm"
			}
			f.NextTS = c.keepaliveDue()
			c.keepalive.mu.Lock()
			if !c.keepalive.last.IsZero() {
				f.LastTS = c.keepalive.last.UnixMilli()
			}
			c.keepalive.mu.Unlock()
		} else {
			f.State = "No connection needs one"
			f.Cadence = "Never"
		}
		out = append(out, f)
	}

	// Bitchat.
	{
		b := c.bitchatStatus()
		f := BatteryFeature{ID: "bitchat", Title: "Bitchat", On: b.Enabled, Link: "accounts"}
		switch {
		case !b.Enabled:
			f.State, f.Cadence = "Off", "Never"
		case b.Mode == bitchatModeAlways:
			f.State, f.Cadence = "Always: Bluetooth runs in the background", "Scans 5 s of every 15 s"
		default:
			f.State, f.Cadence = "While mux is open", "Bluetooth only while the app is on screen"+c.graceText()
		}
		if b.Running {
			f.State += " · running"
		}
		out = append(out, f)
	}

	// Local network features: the Wi-Fi multicast lock.
	{
		ls := c.localsendStatus()
		f := BatteryFeature{ID: "localsend", Title: "LocalSend", On: ls.Enabled, Link: "accounts"}
		f.State, f.Cadence = modeText(ls.Enabled, ls.Mode, ls.Running, c.graceText())
		out = append(out, f)
	}
	{
		k := c.kdeconnectStatus()
		f := BatteryFeature{ID: "kdeconnect", Title: "KDE Connect", On: k.Enabled, Link: "accounts"}
		f.State, f.Cadence = modeText(k.Enabled, k.Mode, k.Running, c.graceText())
		out = append(out, f)
	}
	{
		lan := c.lanStatus()
		f := BatteryFeature{ID: "lan", Title: "Wi-Fi multicast (Bonjour and local networks)", On: lan.Want, Link: "accounts"}
		switch {
		case !lan.Want:
			f.State, f.Cadence = "No network wants it", "Never"
		case lan.Always:
			f.State, f.Cadence = "Held for "+strings.Join(displayNames(lan.Networks), ", "), "Always, also in the background"
		default:
			f.State, f.Cadence = "Held for "+strings.Join(displayNames(lan.Networks), ", "), "While mux is open"+c.graceText()
		}
		out = append(out, f)
	}

	// Quick Share arrivals.
	{
		f := BatteryFeature{ID: "arrivals", Title: "Quick Share arrivals", On: byNetwork[arrivals.Network] > 0, Link: "accounts"}
		if f.On {
			f.State = "Watching the Quick Share folder"
			f.Cadence = "On media changes and Quick Share notifications, and every 15 min while awake; never wakes the phone"
		} else {
			f.State, f.Cadence = "Off", "Never"
		}
		out = append(out, f)
	}

	// IRC and Matrix: live connections.
	{
		f := BatteryFeature{ID: "irc", Title: "IRC", On: byNetwork["irc"] > 0, Link: "accounts"}
		kept := 0
		for _, a := range d.Accounts {
			if a.Network == "irc" {
				kept++
			}
		}
		switch {
		case !f.On:
			f.State, f.Cadence = "No account", "Never"
		case kept > 0:
			f.State, f.Cadence = strconv.Itoa(kept)+" connection(s) open", "PING at each connection check"
		default:
			f.State, f.Cadence = "Closed while mux is not open", "Opens when the app does; direct connections close"+c.graceText()
		}
		out = append(out, f)
	}
	{
		f := BatteryFeature{ID: "matrix", Title: "Matrix sync", On: byNetwork["matrix"] > 0, Link: "accounts"}
		if f.On {
			f.State, f.Cadence = strconv.Itoa(byNetwork["matrix"])+" account(s)", "Long-poll every 30 s while awake; woken at each connection check"
		} else {
			f.State, f.Cadence = "No account", "Never"
		}
		out = append(out, f)
	}
	{
		n := byNetwork["gmail"] + byNetwork["outlook"] + byNetwork["imap"] + byNetwork["pop3"]
		f := BatteryFeature{ID: "email", Title: "Email", On: n > 0, Link: "accounts"}
		if f.On {
			f.State, f.Cadence = strconv.Itoa(n)+" account(s) on IMAP IDLE", "Checked at each connection check"
		} else {
			f.State, f.Cadence = "No account", "Never"
		}
		out = append(out, f)
	}

	// Graph's Telegram polls.
	{
		on := c.graph != nil && c.graph.State() == graph.StateOn
		stories := on && c.graph.SourceOn(ctx, graph.SourceTGStories) && byNetwork["telegram"] > 0
		birthdays := on && c.graph.SourceOn(ctx, graph.SourceTGBirthdays) && byNetwork["telegram"] > 0
		sf := BatteryFeature{ID: "graph_stories", Title: "Telegram stories (Graph)", On: stories, Link: "graph",
			Cadence: "Every " + wakepolicy.FormatDuration(tgStoriesEvery) + ", at poll passes"}
		bf := BatteryFeature{ID: "graph_birthdays", Title: "Telegram birthdays (Graph)", On: birthdays, Link: "graph",
			Cadence: "Every " + wakepolicy.FormatDuration(tgBirthdaysEvery) + ", at poll passes"}
		sf.State, bf.State = onText(stories), onText(birthdays)
		if on {
			if accs, err := c.Store.ListAccountsByNetwork(ctx, "telegram"); err == nil {
				for _, a := range accs {
					if ms := c.graph.TelegramNext(ctx, graph.TGFetchStories, a.ID).UnixMilli(); ms > 0 && (sf.NextTS == 0 || ms < sf.NextTS) {
						sf.NextTS = ms
					}
					if ms := c.graph.TelegramNext(ctx, graph.TGFetchBirthdays, a.ID).UnixMilli(); ms > 0 && (bf.NextTS == 0 || ms < bf.NextTS) {
						bf.NextTS = ms
					}
				}
			}
		}
		if sf.NextTS > 0 {
			sf.LastTS = sf.NextTS - tgStoriesEvery.Milliseconds()
		}
		if bf.NextTS > 0 {
			bf.LastTS = bf.NextTS - tgBirthdaysEvery.Milliseconds()
		}
		out = append(out, sf, bf)
	}

	// Polls.
	pollNote := d.PollReason
	{
		f := BatteryFeature{ID: "github", Title: "GitHub", On: byNetwork["github"] > 0, Link: "accounts", NextTS: c.nextGitHubDue()}
		if f.On {
			f.State = strconv.Itoa(byNetwork["github"]) + " account(s)"
			f.Cadence = "Every minute while open, every 15 min in the background; " + pollNote
		} else {
			f.State, f.Cadence = "No account", "Never"
		}
		out = append(out, f)
	}
	{
		f := BatteryFeature{ID: "requests", Title: "Message requests", On: true, NextTS: c.nextRequestsDue(),
			State: "Requests on networks that are polled for them", Cadence: "Every " + wakepolicy.FormatDuration(requestsEvery) + "; " + pollNote}
		if f.NextTS > 0 {
			f.LastTS = f.NextTS - requestsEvery.Milliseconds()
		}
		out = append(out, f)
	}
	{
		f := BatteryFeature{ID: "directory", Title: "Contact directory", On: true, NextTS: c.nextDirectoryDue(), Link: "contacts",
			State: "Each account's contact list", Cadence: "Scheduled steps; " + pollNote}
		out = append(out, f)
	}
	{
		// Sender logos (sender-logos.md "Lookups and caching").
		set, _ := c.Store.LogoSettings(c.ctx)
		f := BatteryFeature{ID: "logos", Title: "Sender logos", On: set.BIMI || set.Favicon, NextTS: c.nextLogosDue(), Link: "privacy",
			State: "Authenticated email senders' brand logos", Cadence: "Every " + wakepolicy.FormatDuration(logosEvery) + ", each domain at most daily; " + pollNote}
		if !f.On {
			f.State, f.Cadence, f.NextTS = "Off", "Never", 0
		}
		c.logos.mu.Lock()
		if !c.logos.last.IsZero() {
			f.LastTS = c.logos.last.UnixMilli()
		}
		c.logos.mu.Unlock()
		out = append(out, f)
	}
	{
		// Email signatures (email.md "Signatures"): new mail soon after it arrives, older mail on the
		// charger or while the phone is not in use.
		on := c.sigs().On(c.ctx)
		f := BatteryFeature{ID: "signatures", Title: "Email signatures", On: on, NextTS: c.nextSigsDue(), Link: "contacts",
			State:   "Contact details from email signatures, on this device",
			Cadence: "Soon after new email, every " + wakepolicy.FormatDuration(sigsEvery) + "; older email on the charger; " + pollNote}
		if !on {
			f.State, f.Cadence, f.NextTS = "Off", "Never", 0
		}
		out = append(out, f)
	}
	// Tracking (tracking.md): reading new mail and texts as they arrive, its service polls and reminders.
	if c.tracking != nil {
		set := c.tracking.Settings(ctx)
		f := BatteryFeature{ID: "tracking", Title: "Tracking", On: set.Enabled, Link: "accounts", NextTS: c.nextTrackingPoll()}
		switch {
		case !set.Enabled:
			f.State, f.Cadence = "Off", "Never"
		case set.DeliveryService == "off" && set.FlightService == "off":
			f.State, f.Cadence = "Reads new emails and texts", "When they arrive; reminders on time"
		default:
			f.State = "Live updates on"
			f.Cadence = "Deliveries every 3 h (30 min out for delivery), flights hourly from a day before; " + pollNote
		}
		out = append(out, f)
	}
	out = append(out, BatteryFeature{ID: "language", Title: "Transcription and translation", On: false, Link: "language",
		State: "Only when you ask", Cadence: "Never in the background"})
	return out
}

// graceText names the nearby grace for the feature rows: ", and 3 min after leaving it".
func (c *Core) graceText() string {
	if g := c.nearbyGrace(); g > 0 {
		return ", and " + wakepolicy.FormatDuration(g) + " after leaving it"
	}
	return ""
}

func modeText(enabled bool, mode string, running bool, grace string) (state, cadence string) {
	if !enabled {
		return "Off", "Never"
	}
	state = "While mux is open"
	cadence = "Multicast lock only while the app is on screen" + grace
	if mode == "always" {
		state = "Always"
		cadence = "Multicast lock held in the background"
	}
	if running {
		state += " · running"
	}
	return state, cadence
}

func onText(on bool) string {
	if on {
		return "On"
	}
	return "Off"
}

func displayNames(ids []string) []string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = networkDisplayName(id)
	}
	return out
}

// handleBattery answers battery.status, battery.history and battery.set.
func (c *Core) handleBattery(method string, params json.RawMessage) (any, bool, error) {
	switch method {
	case "battery.status":
		st, err := c.batteryStatus()
		return st, true, err
	case "battery.history":
		return map[string]any{"wakes": c.wakeHistory().List(), "since_ts": c.wakeHistory().Since().UnixMilli()}, true, nil
	case "battery.set":
		p, err := parse[struct {
			Level      *string `json:"level"`
			MaxMinutes *int    `json:"max_minutes"`
			Night      *string `json:"night"`
			Nearby     *int    `json:"nearby_minutes"`
		}](params)
		if err != nil {
			return nil, true, err
		}
		if err = c.setBatterySettings(p.Level, p.MaxMinutes, p.Night, p.Nearby); err != nil {
			return nil, true, err
		}
		st, err := c.batteryStatus()
		return st, true, err
	}
	return nil, false, nil
}
