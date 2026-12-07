package wakepolicy

import (
	"sync"
	"time"
)

// HistorySize is how many wake-ups the core remembers (battery.md "Settings → Battery").
const HistorySize = 200

// Wake triggers.
const (
	TriggerAlarm     = "alarm"     // the exact or inexact alarm, for an exact schedule
	TriggerKeepalive = "keepalive" // the alarm, for the connection check only
	TriggerTimer     = "timer"     // a timer pass while the CPU was awake anyway
)

// Wake is one wake-up of the core.
type Wake struct {
	TS int64 `json:"ts"`
	// Trigger is TriggerAlarm, TriggerKeepalive, TriggerTimer or the device's reason ("screen_on",
	// "unlock", "network", "idle_exit").
	Trigger string `json:"trigger"`
	// Ran lists what ran: schedule owners ("keepalive", "snooze", "github", ...).
	Ran []string `json:"ran"`
	// AwakeMS is how long the core worked on it.
	AwakeMS int64 `json:"awake_ms"`
	// Reason is the policy's summary at the time.
	Reason string `json:"reason"`
}

// History is a fixed-size ring of the most recent wake-ups, in memory only.
type History struct {
	mu    sync.Mutex
	buf   []Wake
	next  int
	full  bool
	since time.Time
}

// NewHistory returns an empty history of size n, counting from since (the core's start).
func NewHistory(n int, since time.Time) *History {
	if n < 1 {
		n = 1
	}
	return &History{buf: make([]Wake, n), since: since}
}

// Add records a wake-up, dropping the oldest once full.
func (h *History) Add(w Wake) {
	if w.Ran == nil {
		w.Ran = []string{}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.buf[h.next] = w
	h.next = (h.next + 1) % len(h.buf)
	if h.next == 0 {
		h.full = true
	}
}

// List returns the wake-ups newest first.
func (h *History) List() []Wake {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := h.next
	if h.full {
		n = len(h.buf)
	}
	out := make([]Wake, 0, n)
	for i := 1; i <= n; i++ {
		out = append(out, h.buf[(h.next-i+len(h.buf))%len(h.buf)])
	}
	return out
}

// Since is when the history started counting.
func (h *History) Since() time.Time { return h.since }
