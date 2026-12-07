package api

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"
)

// fakeTarget counts its runs and answers after delay with err.
func fakeTarget(key, network string, every time.Duration, delay time.Duration, err error, runs *atomic.Int32) refreshTarget {
	return refreshTarget{key: key, network: network, every: every, run: func(ctx context.Context) error {
		runs.Add(1)
		select {
		case <-time.After(delay):
			return err
		case <-ctx.Done():
			return ctx.Err()
		}
	}}
}

func statusOf(res HubRefreshResult, network string) string {
	for _, r := range res.Results {
		if r.Network == network {
			return r.Status
		}
	}
	return ""
}

// Every source runs in parallel; a failure is reported for its network only (views.md "What
// refresh does").
func TestHubRefreshFansOutInParallelAndReportsPerNetwork(t *testing.T) {
	var telegram, mail, messenger atomic.Int32
	targets := []refreshTarget{
		fakeTarget("bridge:telegram:1", "telegram", time.Minute, 50*time.Millisecond, nil, &telegram),
		fakeTarget("mail:1", "imap", 30*time.Second, 50*time.Millisecond, nil, &mail),
		fakeTarget("bridge:messenger:1", "messenger", 5*time.Minute, 50*time.Millisecond, errNoAnswer, &messenger),
	}
	var r hubRefresher
	started := time.Now()
	res := r.run(context.Background(), started, targets, time.Second)
	if took := time.Since(started); took > 500*time.Millisecond {
		t.Errorf("the targets run in parallel: took %s", took)
	}
	if statusOf(res, "telegram") != "ok" || statusOf(res, "imap") != "ok" || statusOf(res, "messenger") != "failed" {
		t.Fatalf("results: %+v", res.Results)
	}
	if telegram.Load() != 1 || mail.Load() != 1 || messenger.Load() != 1 {
		t.Errorf("each target ran once: %d %d %d", telegram.Load(), mail.Load(), messenger.Load())
	}
}

// A second pull within 30 seconds runs nothing; after it, each target keeps its own interval.
func TestHubRefreshDebounceAndPerTargetIntervals(t *testing.T) {
	var telegram, messenger atomic.Int32
	targets := []refreshTarget{
		fakeTarget("bridge:telegram:1", "telegram", time.Minute, 0, nil, &telegram),
		fakeTarget("bridge:messenger:1", "messenger", refreshEveryCautious, 0, nil, &messenger),
	}
	var r hubRefresher
	now := time.Now()
	r.run(context.Background(), now, targets, time.Second)
	if res := r.run(context.Background(), now.Add(10*time.Second), targets, time.Second); !res.Debounced {
		t.Fatalf("a second pull within the debounce is ignored: %+v", res)
	}
	res := r.run(context.Background(), now.Add(90*time.Second), targets, time.Second)
	if res.Debounced || statusOf(res, "telegram") != "ok" || statusOf(res, "messenger") != "skipped" {
		t.Fatalf("after 90 s Telegram checks again and Messenger waits for its 5 minutes: %+v", res)
	}
	res = r.run(context.Background(), now.Add(6*time.Minute), targets, time.Second)
	if statusOf(res, "messenger") != "ok" || messenger.Load() != 2 || telegram.Load() != 3 {
		t.Fatalf("after 6 minutes both run: %+v (telegram %d, messenger %d)", res, telegram.Load(), messenger.Load())
	}
}

// The wait ends at the global timeout while a slow check still runs.
func TestHubRefreshEndsAtTheTimeout(t *testing.T) {
	var slow, quick atomic.Int32
	targets := []refreshTarget{
		fakeTarget("bridge:signal:1", "signal", time.Minute, time.Hour, nil, &slow),
		fakeTarget("mail:1", "gmail", time.Minute, 0, nil, &quick),
	}
	var r hubRefresher
	started := time.Now()
	res := r.run(context.Background(), started, targets, 100*time.Millisecond)
	if took := time.Since(started); took > time.Second {
		t.Fatalf("the wait ends at the timeout: took %s", took)
	}
	if statusOf(res, "signal") != "running" || statusOf(res, "gmail") != "ok" {
		t.Fatalf("results: %+v", res.Results)
	}
}

// Meta's networks, LinkedIn and X get a connection check at most every 5 minutes (safety.md).
func TestCautiousNetworksRefreshEveryFiveMinutes(t *testing.T) {
	for _, n := range []string{"whatsapp", "messenger", "instagram", "linkedin", "x"} {
		if !cautiousRefresh[n] {
			t.Errorf("%s is refreshed cautiously", n)
		}
	}
	for _, n := range []string{"telegram", "signal", "matrix", "irc"} {
		if cautiousRefresh[n] {
			t.Errorf("%s is not a ban-risk network", n)
		}
	}
}

// Through the API: a refresh answers per target, reloads the hub and lets held polls run; a
// second pull right after is debounced.
func TestHubRefreshAPI(t *testing.T) {
	c, events := newBareCore(t)
	started := time.Now()
	var res HubRefreshResult
	if err := json.Unmarshal(call(t, c, "hub.refresh", nil), &res); err != nil || res.Debounced || res.Results == nil {
		t.Fatalf("hub.refresh: %+v, %v", res, err)
	}
	if took := time.Since(started); took > hubRefreshTimeout+time.Second {
		t.Errorf("the refresh ends within its timeout: took %s", took)
	}
	for _, network := range []string{"github", "requests", "stories", "tracking", "calendarfeed"} {
		if statusOf(res, network) == "" {
			t.Errorf("%s is part of a refresh: %+v", network, res.Results)
		}
	}
	if countType(events(), "hub.changed") == 0 {
		t.Error("the hub reloads after a refresh")
	}
	c.battery.mu.Lock()
	open := c.battery.wakeUntil.After(started)
	c.battery.mu.Unlock()
	if !open {
		t.Error("a refresh lets held polls run")
	}
	if err := json.Unmarshal(call(t, c, "hub.refresh", nil), &res); err != nil || !res.Debounced {
		t.Fatalf("a second pull at once is debounced: %+v, %v", res, err)
	}
}
