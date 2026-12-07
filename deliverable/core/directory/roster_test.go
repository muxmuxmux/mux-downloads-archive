package directory

import (
	"context"
	"testing"
	"time"
)

// rosterFake is a target with one paged roster job.
type rosterFake struct {
	fakeTarget
	pages int
	steps []string
	fail  error
	wait  time.Duration
}

func (r *rosterFake) RosterJobs() []RosterJob {
	return []RosterJob{{Name: "groups", Every: 7 * 24 * time.Hour, Pause: 10 * time.Minute, DayBudget: 3}}
}

func (r *rosterFake) RosterStep(_ context.Context, job, cursor string) (RosterStep, error) {
	r.steps = append(r.steps, cursor)
	if r.fail != nil {
		return RosterStep{}, r.fail
	}
	n := len(cursor)
	if n+1 >= r.pages {
		return RosterStep{Done: true, Changed: true, Wait: r.wait}, nil
	}
	return RosterStep{Next: cursor + "x", Changed: true}, nil
}

// A roster job runs its pages a pause apart within its daily budget, then waits for its interval; a
// rate limit stops it and the account's directory with it.
func TestRosterJobPacing(t *testing.T) {
	ctx := context.Background()
	st, clk := openStore(t), newClock()
	rf := &rosterFake{fakeTarget: fakeTarget{network: "whatsapp", account: "whatsapp:fixtures"}, pages: 5}
	imported := 0
	s := &Sync{Store: st, Targets: func() []Target { return []Target{rf} }, Now: clk.now, Imported: func() { imported++ }}
	s.RunDue(ctx)
	s.RunDue(ctx) // the pause has not passed
	if len(rf.steps) != 1 || imported != 1 {
		t.Fatalf("steps %v imported %d", rf.steps, imported)
	}
	for i := 0; i < 4; i++ {
		clk.add(11 * time.Minute)
		s.RunDue(ctx)
	}
	if len(rf.steps) != 3 {
		t.Fatalf("daily budget of 3 not kept: %v", rf.steps)
	}
	clk.add(24 * time.Hour)
	s.RunDue(ctx)
	clk.add(11 * time.Minute)
	s.RunDue(ctx)
	if len(rf.steps) != 5 || rf.steps[4] != "xxxx" {
		t.Fatalf("run not resumed: %v", rf.steps)
	}
	clk.add(24 * time.Hour)
	s.RunDue(ctx)
	if len(rf.steps) != 5 {
		t.Fatalf("finished run repeated before its interval: %v", rf.steps)
	}
	clk.add(7 * 24 * time.Hour)
	rf.fail = &RateLimitError{Wait: 3 * time.Hour}
	s.RunDue(ctx)
	state, _ := LoadState(ctx, st, rf.account, rf.network)
	if !state.BackingOff(clk.now()) || len(rf.steps) != 6 {
		t.Fatalf("rate limit did not back the account off: %+v %v", state, rf.steps)
	}
	clk.add(time.Hour)
	s.RunDue(ctx)
	if len(rf.steps) != 6 {
		t.Fatalf("stepped during backoff: %v", rf.steps)
	}
	if d := s.NextDue(ctx); d < clk.now().Add(time.Hour).UnixMilli() {
		t.Fatalf("next due %v within backoff", time.UnixMilli(d))
	}
}

// A job with nothing to ask looks again after its Wait, and an account that is off makes no roster
// reads.
func TestRosterJobWaitAndOff(t *testing.T) {
	ctx := context.Background()
	st, clk := openStore(t), newClock()
	rf := &rosterFake{fakeTarget: fakeTarget{network: "whatsapp", account: "whatsapp:fixtures"}, pages: 1, wait: 30 * time.Minute}
	s := &Sync{Store: st, Targets: func() []Target { return []Target{rf} }, Now: clk.now}
	s.RunDue(ctx)
	clk.add(31 * time.Minute)
	s.RunDue(ctx)
	if len(rf.steps) != 2 {
		t.Fatalf("wait not honoured: %v", rf.steps)
	}
	if _, err := SetModeFor(ctx, st, rf.account, rf.network, ModeOff); err != nil {
		t.Fatal(err)
	}
	clk.add(time.Hour)
	s.RunDue(ctx)
	if len(rf.steps) != 2 {
		t.Fatalf("roster read while off: %v", rf.steps)
	}
}

// historyFake is a target with one history job, finished after pages steps.
type historyFake struct {
	fakeTarget
	pages int
	steps []string
}

func (h *historyFake) RosterJobs() []RosterJob {
	return []RosterJob{{Name: "history", Pause: time.Minute, DayBudget: 100, History: true}}
}

func (h *historyFake) RosterStep(_ context.Context, _, cursor string) (RosterStep, error) {
	h.steps = append(h.steps, cursor)
	n := int64(len(cursor) + 1)
	if int(n) >= h.pages {
		return RosterStep{Done: true, Read: n * 100, Total: int64(h.pages) * 100}, nil
	}
	return RosterStep{Next: cursor + "x", Read: n * 100, Total: int64(h.pages) * 100, Reached: 1000 - n}, nil
}

// A history job runs only while the gate is open, keeps its progress, and never runs again once
// finished.
func TestHistoryJobGateAndProgress(t *testing.T) {
	ctx := context.Background()
	st, clk := openStore(t), newClock()
	hf := &historyFake{fakeTarget: fakeTarget{network: "gmail", account: "gmail:fixtures"}, pages: 3}
	open := false
	s := &Sync{Store: st, Targets: func() []Target { return []Target{hf} }, Now: clk.now,
		Gate: func(j RosterJob, _ time.Time) bool { return open && j.History }}
	s.RunDue(ctx)
	if len(hf.steps) != 0 || s.NextDue(ctx) != 0 {
		t.Fatalf("ran with the gate closed: %v", hf.steps)
	}
	open = true
	for range 5 {
		s.RunDue(ctx)
		clk.add(2 * time.Minute)
	}
	if len(hf.steps) != 3 {
		t.Fatalf("steps %v", hf.steps)
	}
	state, err := LoadState(ctx, st, "gmail:fixtures", "gmail")
	if err != nil {
		t.Fatal(err)
	}
	if r := state.Rosters["history"]; r.Read != 300 || r.Total != 300 || r.Reached != 998 || r.Open {
		t.Fatalf("progress %+v", r)
	}
	clk.add(400 * 24 * time.Hour)
	s.RunDue(ctx)
	if len(hf.steps) != 3 {
		t.Fatalf("finished pass ran again: %v", hf.steps)
	}
}
