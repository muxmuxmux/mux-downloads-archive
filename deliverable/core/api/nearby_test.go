package api

import (
	"strings"
	"testing"
	"time"
)

// nearbyEvents lists the nearby.visible events published so far.
func nearbyEvents(events func() []map[string]any) []bool {
	var out []bool
	for _, e := range events() {
		if e["type"] == "nearby.visible" {
			out = append(out, e["visible"] == true)
		}
	}
	return out
}

// TestNearbyGrace (battery.md "Nearby features after leaving the app"): becoming visible applies at
// once; leaving starts the grace; coming back within it cancels the stop; the stop happens when the
// grace ends on the wall clock, even if the CPU slept past it.
func TestNearbyGrace(t *testing.T) {
	clock := newTestClock(time.Date(2031, 3, 4, 14, 0, 0, 0, time.UTC))
	c, events := newBareCoreWith(t, clock.Now, time.UTC)

	call(t, c, "app.visible", map[string]bool{"visible": true})
	if !c.nearbyOn() {
		t.Fatal("not on when the app became visible")
	}
	// Away for 2 minutes, then back: still on, and no stop was published.
	call(t, c, "app.visible", map[string]bool{"visible": false})
	clock.Advance(2 * time.Minute)
	c.nearbyCheck()
	if !c.nearbyOn() {
		t.Fatal("off within the grace")
	}
	if d := c.wakeDecision(); !strings.HasPrefix(d.NearbyReason, "App closed 2 min ago → nearby features stop in 1 min") {
		t.Fatalf("reason = %q", d.NearbyReason)
	}
	call(t, c, "app.visible", map[string]bool{"visible": true})
	clock.Advance(5 * time.Minute)
	c.nearbyCheck()
	if !c.nearbyOn() {
		t.Fatal("a return within the grace did not cancel the stop")
	}
	if got := nearbyEvents(events); len(got) != 1 || !got[0] {
		t.Fatalf("events = %v, want one on", got)
	}

	// Away past the grace: off, once.
	call(t, c, "app.visible", map[string]bool{"visible": false})
	clock.Advance(3*time.Minute + time.Second)
	c.nearbyCheck() // the next timer pass after the CPU slept
	if c.nearbyOn() {
		t.Fatal("still on after the grace")
	}
	if got := nearbyEvents(events); len(got) != 2 || got[1] {
		t.Fatalf("events = %v, want on then off", got)
	}
	// The connection check does not follow the grace: the app's real visibility does.
	if c.wakeDecision().ConnectionReason == "App open → every 60 s" {
		t.Fatal("the grace kept the App open rule")
	}
}

// TestNearbyScreenOff: the screen turning off with the app open starts the same grace.
func TestNearbyScreenOff(t *testing.T) {
	clock := newTestClock(time.Date(2031, 3, 4, 14, 0, 0, 0, time.UTC))
	c, _ := newBareCoreWith(t, clock.Now, time.UTC)
	call(t, c, "device.state", map[string]any{"screen_on": true, "network": "wifi", "reason": "screen_on"})
	call(t, c, "app.visible", map[string]bool{"visible": true})
	call(t, c, "device.state", map[string]any{"screen_on": false, "network": "wifi", "reason": "screen_off"})
	clock.Advance(time.Minute)
	c.nearbyCheck()
	if !c.nearbyOn() {
		t.Fatal("off within the grace after the screen went off")
	}
	if d := c.wakeDecision(); !strings.HasPrefix(d.NearbyReason, "Screen off 1 min ago") {
		t.Fatalf("reason = %q", d.NearbyReason)
	}
	clock.Advance(2*time.Minute + time.Second)
	c.nearbyCheck()
	if c.nearbyOn() {
		t.Fatal("still on after the grace with the screen off")
	}
	// Screen on again with the app still in front: on at once.
	call(t, c, "device.state", map[string]any{"screen_on": true, "network": "wifi", "reason": "screen_on"})
	if !c.nearbyOn() {
		t.Fatal("not on when the screen came back on")
	}
}

// TestNearbyGraceOff: with the setting Off, leaving stops at once; a changed grace applies to a
// running one.
func TestNearbyGraceOff(t *testing.T) {
	clock := newTestClock(time.Date(2031, 3, 4, 14, 0, 0, 0, time.UTC))
	c, _ := newBareCoreWith(t, clock.Now, time.UTC)
	call(t, c, "app.visible", map[string]bool{"visible": true})
	call(t, c, "app.visible", map[string]bool{"visible": false})
	clock.Advance(2 * time.Minute)
	call(t, c, "battery.set", map[string]any{"nearby_minutes": 1}) // 1 min already passed
	if c.nearbyOn() {
		t.Fatal("a shorter grace did not end the running one")
	}
	call(t, c, "battery.set", map[string]any{"nearby_minutes": 0})
	call(t, c, "app.visible", map[string]bool{"visible": true})
	call(t, c, "app.visible", map[string]bool{"visible": false})
	if c.nearbyOn() {
		t.Fatal("Off kept nearby features on")
	}
	call(t, c, "battery.set", map[string]any{"nearby_minutes": 7})
	if s := c.batterySettings(); s.NearbyMinutes != 3 {
		t.Fatalf("an invalid grace was kept: %d", s.NearbyMinutes)
	}
}
