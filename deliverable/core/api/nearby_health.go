package api

import (
	"runtime"
	"sync"
	"time"

	"most/core/sources/netwatch"
)

// Self-healing for LocalSend and KDE Connect (localsend.md and kdeconnect.md "Self-healing"):
// network events from the platform and, in the background, the existing wake-ups drive the checks.
// While the app is on screen each network runs its own 30-second check.

// nearbyMaintainEvery is how often a background wake-up may run the checks.
const nearbyMaintainEvery = 15 * time.Minute

type nearbyHealthState struct {
	mu           sync.Mutex
	watcher      *netwatch.Watcher
	lastMaintain time.Time
	// watch opens the platform's network watcher; nil is netwatch.Watch on macOS.
	watch func(func()) (*netwatch.Watcher, error)
}

// nearbyNetworkChanged is a network event: both networks rejoin, announce and probe, and
// LocalSend's state is published again.
func (c *Core) nearbyNetworkChanged() {
	if peer, _ := c.localsendPeer(); peer != nil {
		peer.NetworkChanged()
		go c.publishLocalSendState()
	}
	if node, _ := c.kdeconnectNode(); node != nil {
		node.NetworkChanged()
	}
}

// nearbyMaintain runs the checks once on a background wake-up, at most every 15 wall-clock minutes. On
// screen the networks' own checks run instead.
func (c *Core) nearbyMaintain() {
	if c.nearbyOn() {
		return
	}
	peer, _ := c.localsendPeer()
	node, _ := c.kdeconnectNode()
	if peer == nil && node == nil {
		return
	}
	// Wall-clock time: Go's monotonic clock stops while Android sleeps, so 15 monotonic minutes
	// could be hours in Doze. Round(0) drops the monotonic reading.
	now := c.now().Round(0)
	h := &c.nearbyHealth
	h.mu.Lock()
	if !h.lastMaintain.IsZero() && !now.Before(h.lastMaintain) && now.Sub(h.lastMaintain) < nearbyMaintainEvery {
		h.mu.Unlock()
		return
	}
	h.lastMaintain = now
	h.mu.Unlock()
	if peer != nil {
		peer.Maintain()
	}
	if node != nil {
		node.Maintain()
	}
}

// nearbyWatchSync runs the network watcher only while LocalSend or KDE Connect runs, on platforms
// whose Core watches the network itself (macOS). Android reports changes from the app.
func (c *Core) nearbyWatchSync() {
	peer, _ := c.localsendPeer()
	node, _ := c.kdeconnectNode()
	want := peer != nil || node != nil
	h := &c.nearbyHealth
	h.mu.Lock()
	defer h.mu.Unlock()
	watch := h.watch
	if watch == nil {
		if runtime.GOOS != "darwin" {
			want = false
		}
		watch = netwatch.Watch
	}
	switch {
	case want && h.watcher == nil:
		w, err := watch(c.nearbyNetworkChanged)
		if err != nil {
			c.log.Warn().Str("error", err.Error()).Msg("Nearby networks: no network watcher; changes follow the app")
			return
		}
		h.watcher = w
	case !want && h.watcher != nil:
		w := h.watcher
		h.watcher = nil
		go func() { _ = w.Close() }()
	}
}
