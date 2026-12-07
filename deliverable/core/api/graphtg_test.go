package api

import (
	"context"
	"errors"
	"testing"
	"time"

	"maunium.net/go/mautrix/bridgev2"

	"most/core/graph"
	"most/core/networks"
	"most/core/store"
)

// errFlood stands for Telegram's FLOOD_WAIT (3077).
var errFlood = errors.New("rpc error code 420: FLOOD_WAIT (3077)")

// TestGraphTelegramSchedule (graph.md "Telegram stories and birthdays"): starting never fetches;
// fetches keep their spacing across a restart; a FLOOD_WAIT stops every Graph call to Telegram until
// it has passed ×1.5.
func TestGraphTelegramSchedule(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := context.Background()
	// The core's own poll stays out of the way: it is marked running (after any pass the start
	// began has finished), so only this test's passes touch the schedule.
	for {
		c.graphTG.mu.Lock()
		if !c.graphTG.running {
			c.graphTG.running = true
			c.graphTG.mu.Unlock()
			break
		}
		c.graphTG.mu.Unlock()
		time.Sleep(10 * time.Millisecond)
	}
	t.Cleanup(func() { c.graphTG.mu.Lock(); c.graphTG.running = false; c.graphTG.mu.Unlock() })
	// The test's Graph is its own handle on graph.db with a fake clock; the core's Graph, which
	// background work reads on the real clock, is never touched.
	now := time.Date(2026, 11, 24, 17, 25, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	open := func() *graph.Graph {
		g, err := graph.New(c.cfg.DataDir, c.db.RawDB)
		if err != nil {
			t.Fatal(err)
		}
		g.Now = clock
		return g
	}
	g := open()
	if err := c.Store.UpsertAccount(ctx, &store.Account{ID: "telegram:1", Kind: "chat", Network: "telegram", BridgeID: "telegram", LoginID: "1"}); err != nil {
		t.Fatal(err)
	}
	c.graphTGLogin = func(*store.Account) (*bridgev2.UserLogin, error) { return &bridgev2.UserLogin{}, nil }
	stories, birthdays := 0, 0
	flood := false
	hooks := networks.GraphHooks{
		TelegramStories: func(context.Context, *bridgev2.UserLogin, int, int, map[string]bool) ([]networks.TelegramStory, networks.TelegramCalls, error) {
			stories++
			if flood {
				return nil, networks.TelegramCalls{Lists: 1}, errFlood
			}
			return nil, networks.TelegramCalls{Lists: 1}, nil
		},
		TelegramBirthdays: func(context.Context, *bridgev2.UserLogin) ([]networks.TelegramBirthday, error) {
			birthdays++
			return nil, nil
		},
		FloodWait: func(err error) (time.Duration, bool) {
			if errors.Is(err, errFlood) {
				return 3077 * time.Second, true
			}
			return 0, false
		},
	}
	pass := func() { c.runGraphTelegram(ctx, g, true, true, hooks) }
	expect := func(step string, s, b int) {
		t.Helper()
		if stories != s || birthdays != b {
			t.Fatalf("%s: %d stories and %d birthdays calls, want %d and %d", step, stories, birthdays, s, b)
		}
	}

	pass()
	expect("app start", 0, 0)
	now = now.Add(10 * time.Minute)
	pass()
	expect("restarts within the first hour", 0, 0)
	now = now.Add(51 * time.Minute)
	pass()
	expect("first fetch, an hour after first sight", 1, 1)
	pass()
	expect("right after", 1, 1)

	// A core restart: a fresh Graph reads the schedule back from graph.db.
	g.Close()
	g = open()
	t.Cleanup(func() { g.Close() })
	now = now.Add(20 * time.Minute)
	pass()
	expect("restart inside the spacing", 1, 1)

	// Stories come due again; Telegram answers FLOOD_WAIT.
	now = now.Add(30 * time.Minute)
	flood = true
	pass()
	expect("flood", 2, 1)
	notBefore := g.TelegramFloodUntil(ctx)
	if want := now.Add(time.Duration(1.5 * float64(3077*time.Second))); !notBefore.Equal(want) {
		t.Fatalf("not before %v, want %v", notBefore, want)
	}
	flood = false
	for _, step := range []time.Duration{45 * time.Minute, 30 * time.Minute} { // still under 77 minutes in all
		now = now.Add(step)
		pass()
		expect("inside the flood wait", 2, 1)
	}
	// The flood wait survives a restart too.
	g.Close()
	g = open()
	if !g.TelegramFloodUntil(ctx).Equal(notBefore) {
		t.Fatal("flood wait lost on restart")
	}
	now = notBefore.Add(time.Minute)
	pass()
	expect("after the flood wait", 3, 1)
}

// TestGraphTelegramBirthdaysFloodWait: a FLOOD_WAIT answering the birthdays read stops every Graph
// call to Telegram, birthdays included, until it has passed ×1.5.
func TestGraphTelegramBirthdaysFloodWait(t *testing.T) {
	// Longer than the birthdays spacing, so only the flood wait can hold the next call back.
	const longFlood = 8 * time.Hour
	c, _ := newBareCore(t)
	ctx := context.Background()
	for {
		c.graphTG.mu.Lock()
		if !c.graphTG.running {
			c.graphTG.running = true
			c.graphTG.mu.Unlock()
			break
		}
		c.graphTG.mu.Unlock()
		time.Sleep(10 * time.Millisecond)
	}
	t.Cleanup(func() { c.graphTG.mu.Lock(); c.graphTG.running = false; c.graphTG.mu.Unlock() })
	now := time.Date(2026, 11, 24, 17, 25, 0, 0, time.UTC)
	g, err := graph.New(c.cfg.DataDir, c.db.RawDB)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { g.Close() })
	g.Now = func() time.Time { return now }
	if err := c.Store.UpsertAccount(ctx, &store.Account{ID: "telegram:1", Kind: "chat", Network: "telegram", BridgeID: "telegram", LoginID: "1"}); err != nil {
		t.Fatal(err)
	}
	c.graphTGLogin = func(*store.Account) (*bridgev2.UserLogin, error) { return &bridgev2.UserLogin{}, nil }
	birthdays := 0
	flood := true
	hooks := networks.GraphHooks{
		TelegramStories: func(context.Context, *bridgev2.UserLogin, int, int, map[string]bool) ([]networks.TelegramStory, networks.TelegramCalls, error) {
			return nil, networks.TelegramCalls{}, nil
		},
		TelegramBirthdays: func(context.Context, *bridgev2.UserLogin) ([]networks.TelegramBirthday, error) {
			birthdays++
			if flood {
				return nil, errFlood
			}
			return nil, nil
		},
		FloodWait: func(err error) (time.Duration, bool) {
			if errors.Is(err, errFlood) {
				return longFlood, true
			}
			return 0, false
		},
	}
	pass := func() { c.runGraphTelegram(ctx, g, false, true, hooks) }

	pass() // first sight schedules the first fetch an hour out
	now = now.Add(time.Hour)
	pass()
	if birthdays != 1 {
		t.Fatalf("%d birthdays calls, want 1", birthdays)
	}
	notBefore := g.TelegramFloodUntil(ctx)
	if want := now.Add(time.Duration(1.5 * float64(longFlood))); !notBefore.Equal(want) {
		t.Fatalf("not before %v, want %v", notBefore, want)
	}
	flood = false
	// Past the birthdays spacing but still inside the flood wait: no call.
	now = now.Add(graph.TelegramSpacing[graph.TGFetchBirthdays] + time.Minute)
	if !now.Before(notBefore) {
		t.Fatal("the test's flood wait should outlast the birthdays spacing")
	}
	pass()
	if birthdays != 1 {
		t.Fatalf("inside the flood wait: %d birthdays calls, want 1", birthdays)
	}
	now = notBefore.Add(graph.TelegramSpacing[graph.TGFetchBirthdays])
	pass()
	if birthdays != 2 {
		t.Fatalf("after the flood wait: %d birthdays calls, want 2", birthdays)
	}
}
