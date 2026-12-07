package api

import (
	"sync"
	"time"

	"maunium.net/go/mautrix/bridgev2"
)

// The shared nearby signal (battery.md "Nearby features after leaving the app"): the app's
// visibility with a grace period. Becoming visible applies at once; leaving the screen, or the
// screen turning off, applies only when the grace ends, and coming back within it cancels that.
// Every feature with an Only while the app is open mode follows this one signal: KDE Connect,
// LocalSend and IRC here, Bitchat's radio and the multicast lock on the platform through the
// nearby.visible event. No feature keeps a timer of its own.

type nearbyState struct {
	mu sync.Mutex
	// app and screenOff are the raw inputs; before any device report the screen counts as on.
	app       bool
	screenOff bool
	// on is the debounced signal; hiddenSince is when the raw input went hidden while on was true.
	on          bool
	hiddenSince time.Time
	timer       *time.Timer
}

// nearbyGrace is how long nearby features stay on after the app leaves the screen.
func (c *Core) nearbyGrace() time.Duration {
	return time.Duration(c.batterySettings().NearbyMinutes) * time.Minute
}

// noteAppVisible feeds app.visible into the nearby signal.
func (c *Core) noteAppVisible(on bool) {
	c.nearby.mu.Lock()
	c.nearby.app = on
	c.nearby.mu.Unlock()
	c.nearbyUpdate()
}

// noteScreen feeds the screen state into the nearby signal.
func (c *Core) noteScreen(on bool) {
	c.nearby.mu.Lock()
	changed := c.nearby.screenOff == on
	c.nearby.screenOff = !on
	c.nearby.mu.Unlock()
	if changed {
		c.nearbyUpdate()
	}
}

// nearbyUpdate recomputes the signal on the wall clock: from app.visible, the screen, a timer at the
// grace's end, and each timer pass (the CPU may have slept past the end).
func (c *Core) nearbyUpdate() {
	n := &c.nearby
	now := c.now()
	grace := c.nearbyGrace()
	n.mu.Lock()
	visible := n.app && !n.screenOff
	was := n.on
	if n.timer != nil {
		n.timer.Stop()
		n.timer = nil
	}
	switch {
	case visible:
		n.on, n.hiddenSince = true, time.Time{}
	case !n.on:
		n.hiddenSince = time.Time{}
	default:
		if n.hiddenSince.IsZero() {
			n.hiddenSince = now
		}
		if left := n.hiddenSince.Add(grace).Sub(now); left > 0 {
			n.timer = time.AfterFunc(left, c.nearbyUpdate)
		} else {
			n.on, n.hiddenSince = false, time.Time{}
		}
	}
	on := n.on
	running := !n.hiddenSince.IsZero()
	n.mu.Unlock()
	if on != was {
		c.applyNearby(on)
	}
	if on != was || running {
		// The policy's nearby reason counts down.
		c.battery.mu.Lock()
		c.battery.cached = nil
		c.battery.gen++
		c.battery.mu.Unlock()
	}
}

// nearbyCheck ends a grace that ran out while the CPU slept; it does nothing when none runs.
func (c *Core) nearbyCheck() {
	c.nearby.mu.Lock()
	running := !c.nearby.hiddenSince.IsZero()
	c.nearby.mu.Unlock()
	if running {
		c.nearbyUpdate()
	}
}

// nearbyNow is the signal, when the app left the screen (zero while it is on screen or the signal
// is off) and when the grace ends (zero when none runs).
func (c *Core) nearbyNow() (on bool, hiddenSince, until time.Time) {
	grace := c.nearbyGrace()
	n := &c.nearby
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.on && !n.hiddenSince.IsZero() {
		return true, n.hiddenSince, n.hiddenSince.Add(grace)
	}
	return n.on, time.Time{}, time.Time{}
}

// nearbyOn reports the signal.
func (c *Core) nearbyOn() bool {
	on, _, _ := c.nearbyNow()
	return on
}

// applyNearby hands a changed signal to every feature that follows it.
func (c *Core) applyNearby(on bool) {
	c.log.Info().Bool("visible", on).Dur("grace", c.nearbyGrace()).Msg("Nearby features follow the app")
	type visTarget struct {
		fn func(*bridgev2.Bridge, bool)
		br *bridgev2.Bridge
	}
	var targets []visTarget
	c.mu.Lock()
	for _, h := range c.bridges {
		if h.running && h.net != nil && h.net.AppVisible != nil && h.br != nil {
			targets = append(targets, visTarget{h.net.AppVisible, h.br})
		}
	}
	c.mu.Unlock()
	// Networks that keep connections only while the app is open (irc.md "Battery and connection").
	for _, t := range targets {
		t.fn(t.br, on)
	}
	c.kdeconnectSetVisible(on)
	c.localsendSetVisible(on)
	c.publish(map[string]any{"type": "nearby.visible", "visible": on})
	// An IRC connection opening or closing changes what the keepalive serves.
	c.publishNextTimer()
}
