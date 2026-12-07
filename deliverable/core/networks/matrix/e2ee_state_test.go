//go:build goolm

package matrix

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"
)

func newTestE2EEState() *e2eeState {
	s := &e2eeState{}
	s.init()
	s.retryDelays = []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond}
	return s
}

// The key is imported and its retry runs before the placeholder is stored: the first pass finds
// nothing, a later pass finds the stored placeholder, and the session stops being looked for.
func TestRetryPendingFindsPlaceholderStoredAfterKey(t *testing.T) {
	s := newTestE2EEState()
	const session = id.SessionID("session-a")
	if !s.request(session) {
		t.Fatal("first request should look for the key")
	}
	var stored atomic.Bool
	passes := 0
	s.retryPending(context.Background(), session, func() int {
		passes++
		if passes == 1 {
			// The key's retry ran first; the placeholder is stored only now.
			stored.Store(true)
			return 0
		}
		if stored.Load() {
			return 1
		}
		return 0
	})
	if passes != 2 {
		t.Fatalf("passes = %d, want 2", passes)
	}
	if !s.request(session) {
		t.Fatal("after the retry the session should be looked for again")
	}
}

// A key nobody waited for is tried once, without delayed retries.
func TestRetryPendingSkipsSessionsNotLookedFor(t *testing.T) {
	s := newTestE2EEState()
	passes := 0
	s.retryPending(context.Background(), "session-b", func() int { passes++; return 0 })
	if passes != 1 {
		t.Fatalf("passes = %d, want 1", passes)
	}
}

// Retries are bounded, and a session whose retries ran out is no longer marked as requested.
func TestRetryPendingIsBoundedAndForgets(t *testing.T) {
	s := newTestE2EEState()
	const session = id.SessionID("session-c")
	s.request(session)
	passes := 0
	s.retryPending(context.Background(), session, func() int { passes++; return 0 })
	if want := 1 + len(s.retryDelays); passes != want {
		t.Fatalf("passes = %d, want %d", passes, want)
	}
	if !s.request(session) {
		t.Fatal("a session whose retries ran out should be looked for again")
	}
}

// Only one retry of a session runs at a time.
func TestRetryPendingRunsOncePerSession(t *testing.T) {
	s := newTestE2EEState()
	const session = id.SessionID("session-d")
	s.request(session)
	inner := 0
	s.retryPending(context.Background(), session, func() int {
		s.retryPending(context.Background(), session, func() int { inner++; return 1 })
		return 1
	})
	if inner != 0 {
		t.Fatalf("a concurrent retry of the same session ran %d passes", inner)
	}
}

func TestRequestedExpires(t *testing.T) {
	s := newTestE2EEState()
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	if !s.request("session-e") || s.request("session-e") {
		t.Fatal("a session should be looked for once within the TTL")
	}
	now = now.Add(requestTTL)
	if !s.request("session-e") {
		t.Fatal("a session should be looked for again after the TTL")
	}
	s.forget("session-e")
	if !s.request("session-e") {
		t.Fatal("a forgotten session should be looked for again")
	}
}

func TestWaitingIsCappedAndExpires(t *testing.T) {
	s := newTestE2EEState()
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	for i := 0; i < maxWaitingPerSession+5; i++ {
		s.later("session-f", &event.Event{ID: id.EventID("$e" + string(rune('a'+i%26)))})
	}
	if n := len(s.waiting["session-f"]); n != maxWaitingPerSession {
		t.Fatalf("waiting per session = %d, want %d", n, maxWaitingPerSession)
	}
	for i := 0; i < maxWaitingSessions+3; i++ {
		s.later(id.SessionID("other-"+time.Duration(i).String()), &event.Event{})
	}
	if n := len(s.waiting); n != maxWaitingSessions {
		t.Fatalf("waiting sessions = %d, want %d", n, maxWaitingSessions)
	}
	now = now.Add(waitingTTL)
	s.later("session-g", &event.Event{})
	if n := len(s.waiting); n != 1 {
		t.Fatalf("after the TTL %d sessions wait, want 1", n)
	}
	if evts := s.takeWaiting("session-g"); len(evts) != 1 {
		t.Fatalf("takeWaiting = %d events, want 1", len(evts))
	}
}
