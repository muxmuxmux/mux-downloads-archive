package api

import (
	"fmt"
	"testing"
	"time"
)

func TestReminderWait(t *testing.T) {
	now := time.Date(2031, 3, 4, 9, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name string
		next int64
		want time.Duration
	}{
		{"nothing scheduled", 0, reminderBackstop},
		{"overdue", now.Add(-time.Hour).UnixMilli(), 0},
		{"soon", now.Add(3 * time.Minute).UnixMilli(), 3 * time.Minute},
		{"later than the backstop", now.Add(5 * time.Hour).UnixMilli(), reminderBackstop},
	} {
		if got := reminderWait(now, c.next); got != c.want {
			t.Errorf("%s: wait %v, want %v", c.name, got, c.want)
		}
	}
}

// The timer loop waits for the next due time on a clock that stops while the device sleeps. A
// device report after the sleep makes it read the wall clock again, so a reminder that came due
// during the sleep fires at once, across both daylight-saving changes.
func TestReminderLoopFiresAfterSleepAcrossDST(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name  string
		start time.Time
		// due is reached by sleep; the wall clock shows the same local time an hour apart in the fall.
		due time.Duration
	}{
		// 01:59 EST; 2:00 is skipped, so 03:00 EDT is a minute later.
		{"spring forward", time.Date(2031, 3, 9, 1, 59, 0, 0, ny), time.Minute},
		// 01:30 EDT; an hour later the clock shows 01:30 EST again.
		{"fall back", time.Date(2031, 11, 2, 1, 30, 0, 0, ny), time.Hour},
	} {
		t.Run(c.name, func(t *testing.T) {
			clock := newTestClock(c.start)
			core, events := newBareCoreWith(t, clock.Now, ny)
			g := groupConversation(t, core, "!dst:most.local", "Fords")
			thread := fmt.Sprintf("c:%d", g)
			due := clock.Now().Add(c.due).UnixMilli()
			call(t, core, "reminder.set", map[string]any{"thread_id": thread, "due_ts": due, "notify": true})
			fired := func() int {
				n := 0
				for _, e := range events() {
					if e["type"] == "reminder.fired" && e["thread_id"] == thread {
						n++
					}
				}
				return n
			}

			// Asleep a minute short of the due time: a wake fires nothing.
			clock.Advance(c.due - time.Minute)
			call(t, core, "device.state", map[string]any{"screen_on": true, "network": "wifi", "reason": "screen_on"})
			time.Sleep(200 * time.Millisecond)
			if n := fired(); n != 0 {
				t.Fatalf("fired %d times before its time", n)
			}
			// Asleep past the due time: the next wake fires it once, without timers.tick.
			clock.Advance(time.Minute + time.Second)
			call(t, core, "device.state", map[string]any{"screen_on": true, "network": "wifi", "reason": "unlock"})
			deadline := time.Now().Add(5 * time.Second)
			for fired() == 0 && time.Now().Before(deadline) {
				time.Sleep(20 * time.Millisecond)
			}
			if n := fired(); n != 1 {
				t.Fatalf("reminder.fired %d times after the wake", n)
			}
			if local := time.UnixMilli(due).In(ny); c.name == "spring forward" && local.Hour() != 3 {
				t.Fatalf("due at %v", local)
			}
		})
	}
}
