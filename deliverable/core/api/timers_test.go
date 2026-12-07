package api

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"
)

// TestPollsNeverSetTheExactWake (architecture.md "Timers and wake-ups"): with only background
// polls due and the app hidden, the core asks for no exact wake-up within the next hour; the polls
// stay on its own timer loop. A snooze is due work and does set it.
func TestPollsNeverSetTheExactWake(t *testing.T) {
	clock := newTestClock(time.Date(2031, 3, 4, 2, 0, 0, 0, time.UTC)) // overnight
	c, _ := newBareCoreWith(t, clock.Now, time.UTC)
	call(t, c, "app.visible", map[string]bool{"visible": false})
	now := clock.Now()
	poll := now.Add(time.Minute).UnixMilli()
	c.requests.mu.Lock()
	c.requests.next = map[string]time.Time{"discord:1": time.UnixMilli(poll)}
	c.requests.mu.Unlock()

	nextExact := func() int64 {
		var next struct {
			DueTS int64 `json:"due_ts"`
		}
		_ = json.Unmarshal(call(t, c, "timers.next", nil), &next)
		return next.DueTS
	}
	if due := nextExact(); due != 0 && due < now.Add(time.Hour).UnixMilli() {
		t.Fatalf("an exact wake-up at %v for polls only", time.UnixMilli(due).Sub(now))
	}
	if loop, err := c.nextLoopDue(); err != nil || loop != poll {
		t.Fatalf("loop due = %d, %v; want the poll at %d", loop, err, poll)
	}

	g := groupConversation(t, c, "!g:most.local", "Fords")
	snooze := now.Add(2 * time.Hour).UnixMilli()
	call(t, c, "reminder.set", map[string]any{"thread_id": fmt.Sprintf("c:%d", g), "due_ts": snooze})
	if due := nextExact(); due != snooze {
		t.Fatalf("exact wake-up = %d, want the snooze at %d", due, snooze)
	}
}

func TestEarliestDueSkipsPolls(t *testing.T) {
	dues := []timerDue{
		{"github", 100, false},
		{"requests", 50, false},
		{"snooze", 0, true},
		{"send_later", 300, true},
		{"keepalive", 200, true},
	}
	if due, owner := earliestDue(dues, true); due != 200 || owner != "keepalive" {
		t.Fatalf("exact = %d %s", due, owner)
	}
	if due, owner := earliestDue(dues, false); due != 50 || owner != "requests" {
		t.Fatalf("any = %d %s", due, owner)
	}
	if due, owner := earliestDue(dues[:2], true); due != 0 || owner != "" {
		t.Fatalf("polls only = %d %s", due, owner)
	}
}
