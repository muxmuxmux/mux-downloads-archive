package api

import (
	"testing"

	"most/core/wakepolicy"
)

// A decision computed from inputs that changed meanwhile is never cached: the next read reflects
// the change at once, whatever computed concurrently (TestPollsFollowThePolicy flaked on this).
func TestStaleDecisionIsNotCached(t *testing.T) {
	c, _ := newBareCore(t)
	call(t, c, "app.visible", map[string]bool{"visible": false})
	// A computation that starts now, before the screen goes off...
	c.battery.mu.Lock()
	gen := c.battery.gen
	c.battery.mu.Unlock()
	s := c.batterySettings()
	stale := wakepolicy.Decide(s, c.policyInputs(s))
	// ...the screen goes off under Battery Saver...
	call(t, c, "device.state", map[string]any{"screen_on": false, "power_save": true, "network": "wifi", "reason": "screen_off"})
	// ...and only then does the old computation finish.
	c.keepDecision(stale, gen)
	if d := c.wakeDecision(); d.PollMode != wakepolicy.PollOnWake {
		t.Fatalf("a stale decision was cached: %s %q", d.PollMode, d.PollReason)
	}
	if c.pollsAllowed() {
		t.Fatal("polls allowed under Battery Saver with the screen off")
	}
}
