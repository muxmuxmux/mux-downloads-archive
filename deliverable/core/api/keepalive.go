package api

import (
	"sync"
	"time"

	"most/core/wakepolicy"
)

// Connection keepalive (chat-networks.md, "Telegram keepalive"; apps.md, "Background connection").
// Go's timers stop while the phone's CPU sleeps, so the networks' own keepalives stop too and the
// servers close idle sockets (Telegram after about 115 s). The core therefore asks to be woken
// through the shared timer and then sends one keepalive on every connection that can take one. How
// often is the wake policy's decision: 60 s while the phone is in use, stretched up to the cap while
// it is not (battery.md).

type keepaliveState struct {
	mu   sync.Mutex
	last time.Time
}

// hasKeepaliveTargets reports whether any running network with a keepalive has a login.
func (c *Core) hasKeepaliveTargets() bool {
	return len(c.keepaliveAccounts()) > 0
}

// keepaliveInterval is the wake policy's connection check interval, 0 when nothing needs one.
func (c *Core) keepaliveInterval() time.Duration {
	return c.wakeDecision().Connection()
}

// keepaliveDue is when the next keepalive is due, or 0 when nothing needs one.
func (c *Core) keepaliveDue() int64 {
	every := c.keepaliveInterval()
	if every <= 0 {
		return 0
	}
	c.keepalive.mu.Lock()
	defer c.keepalive.mu.Unlock()
	if c.keepalive.last.IsZero() {
		c.keepalive.last = time.Now()
	}
	return c.keepalive.last.Add(every).UnixMilli()
}

// markKeepalive records that every connection was just checked (a wake check counts too).
func (c *Core) markKeepalive() {
	c.keepalive.mu.Lock()
	c.keepalive.last = time.Now()
	c.keepalive.mu.Unlock()
}

// keepaliveSlack is how early a pass may run the keepalive: 5 s at 60 s, and the last half of a
// stretched interval, so a wake-up for something else (or an inexact alarm) serves it too
// (battery.md "Alarms on Android").
func keepaliveSlack(every time.Duration) time.Duration {
	if every <= wakepolicy.MinInterval {
		return 5 * time.Second
	}
	return every / 2
}

// runKeepaliveIfDue sends the keepalives when they are due and reports whether it did. Early calls
// (an alarm right after the loop ran them) do nothing.
func (c *Core) runKeepaliveIfDue(reason string) bool {
	due := c.keepaliveDue()
	if due == 0 || time.Until(time.UnixMilli(due)) > keepaliveSlack(c.keepaliveInterval()) {
		return false
	}
	c.markKeepalive()
	c.wakeConnections(reason)
	return true
}
