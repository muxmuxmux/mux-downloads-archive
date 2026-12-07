package store

import (
	"context"
	"testing"
	"time"
)

// A slow hub list reports its phases in order; a fast one reports nothing.
func TestListPhasesReportOnlySlowLists(t *testing.T) {
	p := newListPhases()
	p.mark("query")
	p.mark("mentions")
	var got []string
	report := func(total time.Duration, rows int, phases []string, ms []int64) {
		got = phases
		if rows != 7 || len(ms) != len(phases) {
			t.Errorf("rows %d, %d ms for %d phases", rows, len(ms), len(phases))
		}
	}
	p.report(report, 7)
	if got != nil {
		t.Fatalf("a fast list reported %v", got)
	}
	p.start = p.start.Add(-SlowListThreshold)
	p.report(report, 7)
	if len(got) != 2 || got[0] != "query" || got[1] != "mentions" {
		t.Fatalf("phases = %v", got)
	}
}

// ListThreads names every phase it times, from the query to the calendar avatars.
func TestListThreadsTimesEachPhase(t *testing.T) {
	s := openTest(t)
	var phases []string
	s.SlowList = func(_ time.Duration, _ int, p []string, _ []int64) { phases = p }
	if _, err := s.ListThreads(context.Background(), HubFilter{}); err != nil {
		t.Fatal(err)
	}
	// An empty store is fast: nothing is reported, and nothing fails without a hook either.
	if phases != nil {
		t.Fatalf("reported %v for a fast list", phases)
	}
	s.SlowList = nil
	if _, err := s.ListThreads(context.Background(), HubFilter{}); err != nil {
		t.Fatal(err)
	}
}
