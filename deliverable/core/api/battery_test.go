package api

import (
	"encoding/json"
	"strconv"
	"testing"
	"time"

	"most/core/wakepolicy"
)

// TestChooseWake (battery.md "Alarms on Android"): a stretched keepalive asks for an inexact alarm
// at 4/7 of its interval after the last check, so Android's up-to-75 % delay still lands by its due time; an exact
// schedule before that due time takes the alarm instead; exact schedules are never deferred.
func TestChooseWake(t *testing.T) {
	const now = int64(1_000_000)
	min := int64(time.Minute / time.Millisecond)
	ka := timerDue{"keepalive", now + 7*min, true}
	cases := []struct {
		name  string
		dues  []timerDue
		exact bool // the keepalive interval is exact
		want  int64
		wantX bool
		owner string
	}{
		{"exact keepalive", []timerDue{ka}, true, now + 7*min, true, "keepalive"},
		{"inexact keepalive", []timerDue{ka}, false, now + 4*min, false, "keepalive"},
		{"snooze before the keepalive's due time", []timerDue{ka, {"snooze", now + 5*min, true}}, false, now + 5*min, true, "snooze"},
		{"snooze after it", []timerDue{ka, {"snooze", now + 9*min, true}}, false, now + 4*min, false, "keepalive"},
		{"polls never count", []timerDue{ka, {"github", now + min, false}}, false, now + 4*min, false, "keepalive"},
		{"overdue keepalive", []timerDue{{"keepalive", now - min, true}}, false, now, false, "keepalive"},
		{"exact schedules only", []timerDue{{"send_later", now + 3*min, true}, {"requests", now + min, false}}, false, now + 3*min, true, "send_later"},
	}
	for _, c := range cases {
		var interval int64
		if !c.exact {
			interval = 7 * min
		}
		due, exact, owner := chooseWake(now, c.dues, interval)
		if due != c.want || exact != c.wantX || owner != c.owner {
			t.Errorf("%s: %d %v %s, want %d %v %s", c.name, due-now, exact, owner, c.want-now, c.wantX, c.owner)
		}
		// The latest delivery of an inexact alarm (75 % of its delay late) never passes the keepalive.
		if !exact && due+(due-now)*3/4 > ka.due && c.dues[0].due > now {
			t.Errorf("%s: inexact alarm may land after the keepalive", c.name)
		}
	}
}

// TestInexactWakeIsStable: re-arming later asks for the same inexact time, so repeated announcements
// around a start leave one alarm.
func TestInexactWakeIsStable(t *testing.T) {
	min := int64(time.Minute / time.Millisecond)
	dues := []timerDue{{"keepalive", 10 * min, true}}
	a, _, _ := chooseWake(3*min, dues, 7*min)
	b, _, _ := chooseWake(5*min, dues, 7*min)
	if a != b || a != 7*min {
		t.Fatalf("inexact wake moved: %d then %d", a, b)
	}
}

// TestBatterySettingsAndStatus: battery.set normalizes and keeps the settings; battery.status
// answers the policy's decision and every background feature.
func TestBatterySettingsAndStatus(t *testing.T) {
	c, _ := newBareCore(t)
	var st BatteryStatus
	if err := json.Unmarshal(call(t, c, "battery.status", nil), &st); err != nil {
		t.Fatal(err)
	}
	if st.Settings != wakepolicy.DefaultSettings() || st.Decision.Level != wakepolicy.LevelBalanced {
		t.Fatalf("defaults = %+v", st.Settings)
	}
	if len(st.Features) < 10 || st.Features[0].ID != "keepalive" {
		t.Fatalf("features = %+v", st.Features)
	}
	if err := json.Unmarshal(call(t, c, "battery.set", map[string]any{"level": "saver", "max_minutes": 4, "night": "22:30-06:00"}), &st); err != nil {
		t.Fatal(err)
	}
	if st.Settings != (wakepolicy.Settings{Level: "saver", MaxMinutes: 4, Night: "22:30-06:00", NearbyMinutes: 3}) {
		t.Fatalf("set = %+v", st.Settings)
	}
	call(t, c, "battery.set", map[string]any{"max_minutes": 60})
	c.battery.settings = nil // read back from the store
	if s := c.batterySettings(); s.MaxMinutes != 10 || s.Level != "saver" {
		t.Fatalf("stored = %+v", s)
	}
}

// TestPollsFollowThePolicy (battery.md "Polls"): with the screen off and Battery Saver on, polls
// wait for a device wake and no longer drive the core's timer loop; a device wake lets them run.
func TestPollsFollowThePolicy(t *testing.T) {
	c, _ := newBareCore(t)
	call(t, c, "app.visible", map[string]bool{"visible": false})
	poll := time.Now().Add(-time.Minute).UnixMilli() // overdue
	c.requests.mu.Lock()
	c.requests.next = map[string]time.Time{"discord:1": time.UnixMilli(poll)}
	c.requests.mu.Unlock()
	if !c.pollsAllowed() {
		t.Fatal("polls held with the screen on")
	}
	call(t, c, "device.state", map[string]any{"screen_on": false, "power_save": true, "network": "wifi", "reason": "screen_off"})
	if c.pollsAllowed() {
		t.Fatal("polls allowed under Battery Saver with the screen off")
	}
	if d := c.wakeDecision(); d.PollMode != wakepolicy.PollOnWake || d.PollReason != "Battery Saver on → polls on wake only" {
		t.Fatalf("decision = %s %q", d.PollMode, d.PollReason)
	}
	if next, _ := c.nextLoopDue(); next == poll {
		t.Fatal("a held poll drives the timer loop")
	}
	call(t, c, "device.state", map[string]any{"screen_on": true, "power_save": true, "network": "wifi", "reason": "screen_on", "wake": true})
	if !c.pollsAllowed() {
		t.Fatal("polls held after a device wake")
	}
	var hist struct {
		Wakes []wakepolicy.Wake `json:"wakes"`
	}
	_ = json.Unmarshal(call(t, c, "battery.history", nil), &hist)
	if len(hist.Wakes) == 0 || hist.Wakes[0].Trigger != "screen_on" || hist.Wakes[0].Reason == "" {
		t.Fatalf("history = %+v", hist.Wakes)
	}
}

// TestThrottledPolls: Balanced with the screen off lets one poll pass run, then holds the next for
// 30 minutes.
func TestThrottledPolls(t *testing.T) {
	c, _ := newBareCore(t)
	call(t, c, "app.visible", map[string]bool{"visible": false})
	call(t, c, "battery.set", map[string]any{"night": "off"})
	call(t, c, "device.state", map[string]any{"screen_on": false, "network": "wifi", "reason": "screen_off"})
	if d := c.wakeDecision(); d.PollMode != wakepolicy.PollThrottle {
		t.Fatalf("poll mode = %s (%s)", d.PollMode, d.PollReason)
	}
	if !c.pollsAllowed() {
		t.Fatal("the first pass is held")
	}
	c.markPollPass()
	if c.pollsAllowed() {
		t.Fatal("a second pass within 30 minutes")
	}
	if held := c.pollsHeldUntil(); held < time.Now().Add(29*time.Minute).UnixMilli() {
		t.Fatalf("held until %v", time.UnixMilli(held))
	}
}

// TestThrottleAcrossRestart: the last poll pass is kept, so a core restarted within the throttle's
// 30 minutes holds its polls instead of starting a pass at once (battery.md "Polls").
func TestThrottleAcrossRestart(t *testing.T) {
	dir := t.TempDir()
	clock := newTestClock(time.Now())
	screenOff := func(c *Core) {
		call(t, c, "app.visible", map[string]bool{"visible": false})
		call(t, c, "battery.set", map[string]any{"night": "off"})
		call(t, c, "device.state", map[string]any{"screen_on": false, "network": "wifi", "reason": "screen_off"})
	}
	c1 := openCore(t, dir, clock, nil)
	screenOff(c1.Core)
	if !c1.pollsAllowed() {
		t.Fatal("the first pass is held")
	}
	c1.markPollPass()
	c1.Shutdown()

	c2 := openCore(t, dir, clock, nil)
	defer c2.Shutdown()
	screenOff(c2.Core)
	if d := c2.wakeDecision(); d.PollMode != wakepolicy.PollThrottle {
		t.Fatalf("poll mode = %s (%s)", d.PollMode, d.PollReason)
	}
	if c2.pollsAllowed() {
		t.Fatal("a restart started a poll pass within 30 minutes of the last")
	}
	if held := c2.pollsHeldUntil(); held < time.Now().Add(29*time.Minute).UnixMilli() {
		t.Fatalf("held until %v", time.UnixMilli(held))
	}

	// A kept time ahead of the clock (the clock was set back) does not hold polls.
	if err := c2.Store.SetPref(c2.ctx, batteryScope, lastPollPassPref, strconv.FormatInt(time.Now().Add(time.Hour).UnixMilli(), 10)); err != nil {
		t.Fatal(err)
	}
	c2.battery.mu.Lock()
	c2.battery.lastPollPass, c2.battery.passLoaded = time.Time{}, false
	c2.battery.mu.Unlock()
	if !c2.pollsAllowed() {
		t.Fatal("a last pass in the future held polls")
	}
}

// TestUnlockAndScreenOffSince: the core records when the screen went off and the last unlock.
func TestUnlockAndScreenOffSince(t *testing.T) {
	c, _ := newBareCore(t)
	call(t, c, "device.state", map[string]any{"screen_on": true, "network": "wifi", "reason": "unlock"})
	call(t, c, "device.state", map[string]any{"screen_on": false, "network": "cellular", "reason": "screen_off", "battery_pct": 12,
		"dnd": "alarms", "dnd_bypass": true, "metered": true, "notifications_off": true, "muted_channels": []string{"telegram", "whatsapp:1"}})
	sig := c.battery.signals
	if !sig.DNDBypass || !sig.Metered || !sig.NotificationsOff || len(sig.MutedChannels) != 2 {
		t.Fatalf("signals = %+v", sig)
	}
	in := c.policyInputs(c.batterySettings())
	if in.LastUnlock.IsZero() || in.ScreenOffSince.IsZero() || in.BatteryPct != 12 || in.DND != "alarms" || in.ScreenOn || !in.Metered || !in.DNDBypass {
		t.Fatalf("inputs = %+v", in)
	}
}
