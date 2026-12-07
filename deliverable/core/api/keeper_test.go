package api

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func testKeeper(restart func(accountID, reason string) error) (*loginKeeper, *time.Time, *sync.Mutex) {
	k := newLoginKeeper(restart)
	var mu sync.Mutex
	now := time.Unix(1000, 0)
	k.now = func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	k.backoff = []time.Duration{20 * time.Millisecond, 40 * time.Millisecond}
	return k, &now, &mu
}

func TestKeeperLeavesReconnectingLoginsAlone(t *testing.T) {
	k, now, mu := testKeeper(func(string, string) error { return nil })
	advance := func(d time.Duration) { mu.Lock(); *now = now.Add(d); mu.Unlock() }
	const id = "telegram:1"
	if k.stable(id) {
		t.Error("an unknown login counts as stable")
	}
	// A network change: the connector drops and reconnects on its own.
	k.onState(id, "TRANSIENT_DISCONNECT")
	advance(time.Second)
	k.onState(id, "CONNECTED")
	advance(4 * time.Second)
	if k.stable(id) {
		t.Error("a login that reconnected 4 s ago is restarted by a keepalive")
	}
	advance(12 * time.Second)
	if !k.stable(id) {
		t.Error("a login connected for 16 s is not stable")
	}
	// A repeated CONNECTED report does not reset the time.
	k.onState(id, "CONNECTED")
	if !k.stable(id) {
		t.Error("a repeated state reset the stable time")
	}
	k.onState(id, "CONNECTING")
	if k.stable(id) {
		t.Error("a connecting login is stable")
	}
}

func TestKeeperSerializesRestarts(t *testing.T) {
	release := make(chan struct{})
	var runs atomic.Int32
	k, _, _ := testKeeper(func(string, string) error { runs.Add(1); <-release; return nil })
	if !k.requestRestart("whatsapp:1", "a") {
		t.Fatal("the first restart did not start")
	}
	for i := 0; i < 5; i++ {
		if k.requestRestart("whatsapp:1", "b") {
			t.Error("a second restart started while the first runs")
		}
	}
	if !k.requestRestart("whatsapp:2", "a") {
		t.Error("another login's restart was blocked")
	}
	close(release)
	waitUntil(t, func() bool { return runs.Load() == 2 })
	waitUntil(t, func() bool { return k.requestRestart("whatsapp:1", "c") })
}

func TestKeeperRecoversUnknownErrors(t *testing.T) {
	var runs atomic.Int32
	k, _, _ := testKeeper(func(string, string) error { runs.Add(1); return nil })
	const id = "telegram:1"
	k.onState(id, "UNKNOWN_ERROR")
	waitUntil(t, func() bool { return runs.Load() >= 2 }) // it keeps trying while the error holds
	k.onState(id, "CONNECTED")
	n := runs.Load()
	time.Sleep(150 * time.Millisecond)
	if runs.Load() > n+1 { // at most one attempt already in flight
		t.Errorf("recovery went on after connecting: %d -> %d", n, runs.Load())
	}

	// Auth errors wait for the user to log in again.
	var authRuns atomic.Int32
	k2, _, _ := testKeeper(func(string, string) error { authRuns.Add(1); return nil })
	k2.onState("telegram:2", "BAD_CREDENTIALS")
	time.Sleep(100 * time.Millisecond)
	if authRuns.Load() != 0 {
		t.Error("an auth error was retried")
	}
	k.stopAll()
}

func waitUntil(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("timed out")
		}
		time.Sleep(5 * time.Millisecond)
	}
}
