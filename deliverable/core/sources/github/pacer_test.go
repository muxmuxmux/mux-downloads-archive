package github

import (
	"context"
	"testing"
	"time"
)

// TestPacerUsesATenth (github.md "Pacing"): at GitHub's 5,000 an hour the pass gets about 500 REST
// requests an hour, after a starting quarter of its 10-minute bucket, however hard it asks.
func TestPacerUsesATenth(t *testing.T) {
	now := time.Date(2026, 11, 25, 9, 0, 0, 0, time.UTC)
	p := NewPacer(func() time.Time { return now })
	p.Observe(ResourceREST, 5000, -1, time.Time{})
	start := now
	taken := 0
	for now.Sub(start) < 3*time.Hour {
		if w := p.Take(ResourceREST, 1); w > 0 {
			now = now.Add(w)
			continue
		}
		taken++
	}
	// 3 hours × 500 plus the starting quarter of 10 minutes' refill (about 21).
	if taken < 1500 || taken > 1525 {
		t.Fatalf("%d requests in 3 hours", taken)
	}
	// GraphQL has its own bucket, refilled from its own limit.
	p.Observe(ResourceGraphQL, 2000, -1, time.Time{})
	g := 0
	for p.Take(ResourceGraphQL, 1) == 0 {
		g++
	}
	if g != 8 { // a quarter of 10 minutes at 200 an hour
		t.Fatalf("graphql start = %d", g)
	}
	st := p.Status()
	if st[0].PerHour != 500 || st[1].PerHour != 200 {
		t.Fatalf("status = %+v", st)
	}
}

// TestPacerStaysUnderATenthOfWhatIsLeft (github.md "Pacing"): in one rate-limit window the pass
// uses at most 10% of the remaining GitHub reported, then waits for the reset; a 304 is free.
func TestPacerStaysUnderATenthOfWhatIsLeft(t *testing.T) {
	now := time.Date(2026, 11, 25, 9, 0, 0, 0, time.UTC)
	p := NewPacer(func() time.Time { return now })
	reset := now.Add(40 * time.Minute)
	p.Observe(ResourceREST, 5000, 5000, reset)
	now = now.Add(10 * time.Minute) // the bucket fills to 83
	p.Observe(ResourceREST, 5000, 300, reset)
	taken := 0
	var wait time.Duration
	for {
		if wait = p.Take(ResourceREST, 1); wait > 0 {
			break
		}
		taken++
	}
	// The window was first seen with 5,000 left: its allowance is 500, so the bucket binds.
	if taken != 83 {
		t.Fatalf("taken %d", taken)
	}
	// A new window seen with only 300 left allows 30.
	reset2 := reset.Add(time.Hour)
	now = reset.Add(15 * time.Minute)
	p.Observe(ResourceREST, 5000, 300, reset2)
	taken = 0
	for {
		if wait = p.Take(ResourceREST, 1); wait > 0 {
			break
		}
		taken++
	}
	if taken != 30 || wait < 40*time.Minute {
		t.Fatalf("taken %d, wait %v", taken, wait)
	}
	p.Refund(ResourceREST, 1)
	if p.Take(ResourceREST, 1) != 0 {
		t.Fatal("a refunded 304 did not give its token back")
	}
}

// TestPeoplePassIsPaced (github.md "Pacing"): a whole pass never spends faster than its buckets
// allow; the fake clock moves only when the pacer makes the pass wait.
func TestPeoplePassIsPaced(t *testing.T) {
	ctx := context.Background()
	pf := newPeopleFixture(t)
	pf.gh.People.Limit = 120 // 12 an hour: the pass must wait
	start := pf.now
	// The runner retries a paused pass after pausedRetry; here the clock moves instead.
	for i := 0; ; i++ {
		err := pf.acc.PeoplePass(ctx)
		if err == nil {
			break
		}
		if err != errPaused || i > 200 {
			t.Fatal(err)
		}
		pf.now = pf.now.Add(pausedRetry)
	}
	rest := pf.requests("GET ") - pf.gh.NotModified
	gql := pf.requests("POST /graphql")
	hours := pf.now.Sub(start).Hours()
	// Each resource: at most 12 an hour, plus what its bucket held before GitHub said the limit.
	if float64(rest) > 12*hours+21 || float64(gql) > 12*hours+21 || gql == 0 || rest != 0 {
		t.Fatalf("%d REST and %d GraphQL in %.2f h", rest, gql, hours)
	}
}
