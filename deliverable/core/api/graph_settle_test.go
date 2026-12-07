package api

import (
	"testing"
	"time"

	"most/core/people"
)

// People changes during a sync refresh open Graph and Map screens once they settle, and a burst
// of changes publishes one graph.changed rather than one per regroup.
func TestPeopleChangesPublishSettledGraphChanged(t *testing.T) {
	quiet, most := graphSettleQuiet, graphSettleMax
	graphSettleQuiet, graphSettleMax = 100*time.Millisecond, time.Second
	t.Cleanup(func() { graphSettleQuiet, graphSettleMax = quiet, most })
	c, events := newBareCore(t)
	count := func() int {
		n := 0
		for _, e := range events() {
			if e["type"] == "graph.changed" {
				n++
			}
		}
		return n
	}
	before := count()
	for range 5 {
		c.publishPeopleChange(&people.Change{Persons: true})
		time.Sleep(20 * time.Millisecond)
	}
	if count() != before {
		t.Fatal("graph.changed published before the changes settled")
	}
	deadline := time.Now().Add(5 * time.Second)
	for count() == before && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(300 * time.Millisecond)
	if got := count() - before; got != 1 {
		t.Fatalf("graph.changed published %d times after one settled burst", got)
	}
	c.publishPeopleChange(&people.Change{Conversations: []int64{1}})
	deadline = time.Now().Add(5 * time.Second)
	for count()-before < 2 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if count()-before != 2 {
		t.Fatal("a group membership change did not refresh Graph")
	}
}
