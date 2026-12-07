package wakepolicy

import (
	"strings"
	"testing"
	"time"
)

var now = time.Date(2031, 3, 4, 14, 0, 0, 0, time.UTC)

func tg(muted bool) Account {
	a := Account{ID: "telegram:1", Network: "telegram", Name: "Telegram", Muted: muted}
	if muted {
		a.MutedWhy = "All Telegram chats muted"
	}
	return a
}

func wa() Account { return Account{ID: "whatsapp:1", Network: "whatsapp", Name: "WhatsApp"} }

// idle is a phone lying unused with the screen off for d, on battery, on Wi-Fi.
func idle(d time.Duration) Inputs {
	return Inputs{Now: now, ScreenOffSince: now.Add(-d), DND: "off", BatteryPct: 80, Network: "wifi",
		Accounts: []Account{tg(false), wa()}}
}

func with(in Inputs, f func(*Inputs)) Inputs { f(&in); return in }

func TestDecideConnection(t *testing.T) {
	balanced := DefaultSettings()
	saver := Settings{Level: LevelSaver}
	instant := Settings{Level: LevelInstant}
	custom := Settings{Level: LevelBalanced, MaxMinutes: 4}
	cases := []struct {
		name     string
		s        Settings
		in       Inputs
		want     time.Duration
		exact    bool
		reason   string
		pollMode string
	}{
		{"just locked", balanced, idle(5 * time.Minute), time.Minute, true, "every 60 s", PollThrottle},
		{"screen off 40 min", balanced, idle(40 * time.Minute), 2 * time.Minute, true, "Screen off for 40 min ×2", PollThrottle},
		{"screen off 3 h", balanced, idle(3 * time.Hour), 4 * time.Minute, true, "×4", PollThrottle},
		{"screen off 3 h at night", balanced, with(idle(3*time.Hour), func(i *Inputs) { i.Night = true }), 8 * time.Minute, false, "Night (23:00–07:00) ×2", PollOnWake},
		{"night, DND: capped", balanced, with(idle(3*time.Hour), func(i *Inputs) { i.Night, i.DND = true, "alarms" }), 10 * time.Minute, false, "capped at 10 min", PollOnWake},
		{"DND with bypass does not stretch", balanced, with(idle(40*time.Minute), func(i *Inputs) { i.DND, i.DNDBypass = "priority", true }), 2 * time.Minute, true, "", PollThrottle},
		{"DND", balanced, with(idle(40*time.Minute), func(i *Inputs) { i.DND = "priority" }), 4 * time.Minute, true, "Do Not Disturb on ×2", PollThrottle},
		{"quiet hours", balanced, with(idle(40*time.Minute), func(i *Inputs) { i.QuietHours = true }), 4 * time.Minute, true, "Quiet hours ×2", PollThrottle},
		{"Battery Saver", balanced, with(idle(5*time.Minute), func(i *Inputs) { i.PowerSave = true }), 4 * time.Minute, true, "Battery Saver on ×4", PollOnWake},
		{"Battery Saver, long unused: capped", balanced, with(idle(3*time.Hour), func(i *Inputs) { i.PowerSave = true }), 10 * time.Minute, false, "capped", PollOnWake},
		{"low battery", balanced, with(idle(40*time.Minute), func(i *Inputs) { i.BatteryPct = 12 }), 4 * time.Minute, true, "Battery 12 % ×2", PollOnWake},
		{"Doze", balanced, with(idle(40*time.Minute), func(i *Inputs) { i.Idle = true }), 4 * time.Minute, true, "Doze ×2", PollThrottle},
		{"metered: no change", balanced, with(idle(40*time.Minute), func(i *Inputs) { i.Metered, i.Network = true, "cellular" }), 2 * time.Minute, true, "", PollThrottle},
		{"no network: cap", balanced, with(idle(5*time.Minute), func(i *Inputs) { i.Network = "none" }), 10 * time.Minute, false, "No network", PollThrottle},
		{"charging: no stretch", balanced, with(idle(3*time.Hour), func(i *Inputs) { i.Charging, i.Night, i.PowerSave = true, true, true }), time.Minute, true, "Charging → no stretch", PollWhenDue},
		{"screen on", balanced, with(idle(0), func(i *Inputs) { i.ScreenOn, i.ScreenOffSince, i.PowerSave = true, time.Time{}, true }), time.Minute, true, "Screen on", PollWhenDue},
		{"app open", balanced, with(idle(3*time.Hour), func(i *Inputs) { i.AppVisible, i.Night = true, true }), time.Minute, true, "App open", PollWhenDue},
		{"instant ignores everything", instant, with(idle(3*time.Hour), func(i *Inputs) { i.Night, i.PowerSave, i.DND = true, true, "none" }), time.Minute, true, "Instant", PollWhenDue},
		{"saver starts at 3 min", saver, idle(5 * time.Minute), 3 * time.Minute, true, "Battery saver starts at 3 min", PollOnWake},
		{"saver, screen off 40 min", saver, idle(40 * time.Minute), 6 * time.Minute, false, "", PollOnWake},
		{"custom 4 min cap", custom, with(idle(3*time.Hour), func(i *Inputs) { i.Night = true }), 4 * time.Minute, true, "capped at 4 min", PollOnWake},
		{"one network muted: the other sets the pace", balanced, with(idle(40*time.Minute), func(i *Inputs) { i.Accounts = []Account{tg(true), wa()} }), 2 * time.Minute, true, "", PollThrottle},
		{"every network muted: the cap", balanced, with(idle(40*time.Minute), func(i *Inputs) { i.Accounts = []Account{tg(true)} }), 10 * time.Minute, false, "Every network that needs a check is muted", PollThrottle},
		{"muted but screen on", balanced, with(idle(0), func(i *Inputs) { i.ScreenOn, i.Accounts = true, []Account{tg(true)} }), time.Minute, true, "", PollWhenDue},
		{"night off", Settings{Level: LevelBalanced, Night: "off"}, with(idle(40*time.Minute), func(i *Inputs) { i.Night = true }), 2 * time.Minute, true, "", PollThrottle},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d := Decide(c.s, c.in)
			// c.want is the stretched interval; an unmuted Telegram account is never checked in
			// its idle-timeout band, so it may set a shorter pace (battery.md "Connection check").
			want := c.want
			for _, a := range c.in.Accounts {
				if b, banded := IdleBand(a.Network, c.want); banded && !a.Muted && b < want {
					want = b
				}
			}
			if d.Connection() != want {
				t.Errorf("interval = %v, want %v (%s)", d.Connection(), want, d.ConnectionReason)
			}
			if d.Connection() > MaxCap {
				t.Errorf("interval %v over the 10-minute cap", d.Connection())
			}
			if d.Exact != c.exact {
				t.Errorf("exact = %v, want %v", d.Exact, c.exact)
			}
			if !strings.Contains(d.ConnectionReason, c.reason) {
				t.Errorf("reason %q lacks %q", d.ConnectionReason, c.reason)
			}
			if d.PollMode != c.pollMode {
				t.Errorf("polls = %s (%s), want %s", d.PollMode, d.PollReason, c.pollMode)
			}
			if d.ExactReason != ExactSchedulesReason {
				t.Errorf("exact schedules reason = %q", d.ExactReason)
			}
		})
	}
}

// TestCapNeverExceeded: every combination of the stretching signals stays at or under the cap, for
// every cap from 1 to 10 minutes and every level.
func TestCapNeverExceeded(t *testing.T) {
	for _, level := range []string{LevelInstant, LevelBalanced, LevelSaver} {
		for capMin := 1; capMin <= 10; capMin++ {
			s := Settings{Level: level, MaxMinutes: capMin}
			for mask := 0; mask < 1<<7; mask++ {
				in := idle(3 * time.Hour)
				in.Night = mask&1 != 0
				in.QuietHours = mask&2 != 0
				if mask&4 != 0 {
					in.DND = "none"
				}
				in.PowerSave = mask&8 != 0
				if mask&16 != 0 {
					in.BatteryPct = 5
				}
				in.Idle = mask&32 != 0
				if mask&64 != 0 {
					in.Accounts = []Account{tg(true)}
				}
				d := Decide(s, in)
				if d.Connection() > time.Duration(capMin)*time.Minute || d.Connection() < time.Minute {
					t.Fatalf("%s cap %d mask %b: %v", level, capMin, mask, d.Connection())
				}
			}
		}
	}
}

func TestFactorsListEverySignal(t *testing.T) {
	d := Decide(DefaultSettings(), with(idle(3*time.Hour), func(i *Inputs) { i.PowerSave = true; i.Accounts = []Account{tg(true), wa()} }))
	seen := map[string]Factor{}
	active := true
	for _, f := range d.Factors {
		seen[f.ID] = f
		if f.Active && !active {
			t.Fatalf("active factor %s after an inactive one", f.ID)
		}
		active = f.Active
	}
	for _, id := range []string{"instant", "app_open", "screen_on", "charging", "no_network", "last_use", "last_unlock", "night", "quiet_hours", "dnd", "power_save", "battery_low", "doze", "metered", "muted:telegram:1"} {
		if _, ok := seen[id]; !ok {
			t.Errorf("factor %s missing", id)
		}
	}
	if f := seen["power_save"]; !f.Active || f.Label != "Battery Saver on" || f.Effect != "×4" {
		t.Errorf("power_save = %+v", f)
	}
	if f := seen["night"]; f.Active || f.Label != "Night (23:00–07:00)" {
		t.Errorf("night = %+v", f)
	}
	if f := seen["muted:telegram:1"]; f.Label != "All Telegram chats muted" || f.Effect != "Telegram not kept alive between checks" {
		t.Errorf("muted = %+v", f)
	}
	if d.Accounts[0].IntervalSec != 600 || !strings.Contains(d.Accounts[0].Reason, "Telegram checked every 10 min") {
		t.Errorf("muted account = %+v", d.Accounts[0])
	}
	if !strings.Contains(d.Summary, "Battery Saver on") {
		t.Errorf("summary = %q", d.Summary)
	}
}

// TestNearbyGrace: the grace is reported, and never changes the connection check.
func TestNearbyGrace(t *testing.T) {
	in := idle(40 * time.Minute)
	in.ScreenOn, in.ScreenOffSince = true, time.Time{}
	in.NearbyOn, in.AppHiddenSince, in.NearbyUntil = true, now.Add(-time.Minute), now.Add(2*time.Minute)
	d := Decide(DefaultSettings(), in)
	if d.NearbyReason != "App closed 1 min ago → nearby features stop in 2 min" {
		t.Fatalf("reason = %q", d.NearbyReason)
	}
	if d.Connection() != time.Minute || d.ConnectionReason != "Screen on → every 60 s" {
		t.Fatalf("connection = %v %q", d.Connection(), d.ConnectionReason)
	}
	// The screen off for 40 min with a grace running: still stretched as before.
	off := idle(40 * time.Minute)
	off.NearbyOn, off.AppHiddenSince, off.NearbyUntil = true, now.Add(-40*time.Second), now.Add(20*time.Second)
	d = Decide(DefaultSettings(), off)
	base := Decide(DefaultSettings(), idle(40*time.Minute))
	if d.Connection() != base.Connection() || d.NearbyReason != "Screen off 40 s ago → nearby features stop in 20 s" {
		t.Fatalf("%v (without the grace %v) %q", d.Connection(), base.Connection(), d.NearbyReason)
	}
	open := idle(0)
	open.AppVisible, open.NearbyOn = true, true
	if d := Decide(DefaultSettings(), open); d.NearbyReason != "App open → nearby features on" {
		t.Fatalf("%q", d.NearbyReason)
	}
	if d := Decide(Settings{NearbyMinutes: 0}, idle(time.Minute)); d.NearbyReason != "App closed → nearby features off (no grace)" {
		t.Fatalf("%q", d.NearbyReason)
	}
	if FormatLeft(61*time.Second) != "2 min" || FormatLeft(59*time.Second) != "59 s" {
		t.Fatal("FormatLeft")
	}
}

func TestNoAccountsNoCheck(t *testing.T) {
	in := idle(time.Hour)
	in.Accounts = nil
	if d := Decide(DefaultSettings(), in); d.ConnectionSec != 0 || d.Summary != "No connection check" {
		t.Fatalf("%+v", d)
	}
}

func TestNight(t *testing.T) {
	cases := map[string]bool{"23:30": true, "02:00": true, "06:59": true, "07:00": false, "12:00": false, "22:59": false}
	for hm, want := range cases {
		tm, _ := time.Parse("15:04", hm)
		if got := InNight("23:00-07:00", tm); got != want {
			t.Errorf("%s: %v", hm, got)
		}
	}
	if !InNight("01:00-05:00", time.Date(2031, 1, 1, 3, 0, 0, 0, time.UTC)) || InNight("off", time.Date(2031, 1, 1, 3, 0, 0, 0, time.UTC)) {
		t.Error("same-day window")
	}
	if s := (Settings{Night: "25:00-07:00", MaxMinutes: 30, Level: "x", NearbyMinutes: 7}).Normalize(); s != DefaultSettings() {
		t.Errorf("normalize = %+v", s)
	}
}

func TestFormat(t *testing.T) {
	for d, want := range map[time.Duration]string{
		30 * time.Second: "30 s", time.Minute: "60 s", 90 * time.Second: "90 s", 8 * time.Minute: "8 min",
		10 * time.Minute: "10 min", 90 * time.Minute: "1 h 30 min", 7 * time.Hour: "7 h",
	} {
		if got := FormatDuration(d); got != want {
			t.Errorf("%v = %q, want %q", d, got, want)
		}
	}
}

func TestHistoryRing(t *testing.T) {
	h := NewHistory(3, now)
	if len(h.List()) != 0 {
		t.Fatal("not empty")
	}
	for i := int64(1); i <= 5; i++ {
		h.Add(Wake{TS: i, Trigger: TriggerKeepalive})
	}
	got := h.List()
	if len(got) != 3 || got[0].TS != 5 || got[1].TS != 4 || got[2].TS != 3 {
		t.Fatalf("ring = %+v", got)
	}
	if got[0].Ran == nil {
		t.Fatal("ran is nil")
	}
	h2 := NewHistory(HistorySize, now)
	for i := int64(0); i < HistorySize+50; i++ {
		h2.Add(Wake{TS: i})
	}
	if l := h2.List(); len(l) != HistorySize || l[0].TS != HistorySize+49 || l[HistorySize-1].TS != 50 {
		t.Fatalf("200 ring: %d %d %d", len(l), l[0].TS, l[len(l)-1].TS)
	}
}

// TestIdleTimeoutBand: Telegram, which closes idle connections after about 115 s, is never checked
// between 100 s and 5 minutes apart; under and from that band nothing changes, nor for others.
func TestIdleTimeoutBand(t *testing.T) {
	for _, c := range []struct {
		network string
		in      time.Duration
		want    time.Duration
	}{
		{"telegram", time.Minute, time.Minute},
		{"telegram", 100 * time.Second, 100 * time.Second},
		{"telegram", 2 * time.Minute, 100 * time.Second},
		{"telegram", 4*time.Minute + 59*time.Second, 100 * time.Second},
		{"telegram", 5 * time.Minute, 5 * time.Minute},
		{"telegram", 10 * time.Minute, 10 * time.Minute},
		{"whatsapp", 2 * time.Minute, 2 * time.Minute},
		{"signal", 4 * time.Minute, 4 * time.Minute},
	} {
		if got, _ := IdleBand(c.network, c.in); got != c.want {
			t.Errorf("%s %v → %v, want %v", c.network, c.in, got, c.want)
		}
	}
	// Screen off for 40 min: WhatsApp stretches to 2 min, Telegram stays at 100 s and sets the pace.
	d := Decide(DefaultSettings(), idle(40*time.Minute))
	if d.Connection() != 100*time.Second || !d.Exact ||
		!strings.Contains(d.ConnectionReason, "Screen off for 40 min ×2") ||
		!strings.HasSuffix(d.ConnectionReason, "Telegram closes idle connections after about 2 min → every 100 s") {
		t.Fatalf("decision = %v %q", d.Connection(), d.ConnectionReason)
	}
	for _, a := range d.Accounts {
		want := map[string]int64{"telegram": 100, "whatsapp": 120}[a.Network]
		if a.IntervalSec != want {
			t.Errorf("%s every %d s, want %d (%s)", a.Network, a.IntervalSec, want, a.Reason)
		}
	}
	// A muted Telegram account under a 4-minute cap is not checked every 4 minutes either.
	muted := with(idle(3*time.Hour), func(i *Inputs) { i.Accounts = []Account{tg(true)} })
	if d := Decide(Settings{Level: LevelBalanced, MaxMinutes: 4}, muted); d.Connection() != 100*time.Second {
		t.Fatalf("muted under a 4-minute cap = %v %q", d.Connection(), d.ConnectionReason)
	}
	// Night and Doze stretch to the 10-minute cap: past the band, reconnecting there is the saving.
	far := with(idle(3*time.Hour), func(i *Inputs) { i.Night, i.Idle = true, true })
	if d := Decide(DefaultSettings(), far); d.Connection() != 10*time.Minute {
		t.Fatalf("night and Doze = %v %q", d.Connection(), d.ConnectionReason)
	}
}
