package graph

import (
	"testing"
	"time"
)

// TestSearchIndexBackgroundKeepsNewer: a background rebuild that finishes after a newer index was
// kept does not replace it with its older one.
func TestSearchIndexBackgroundKeepsNewer(t *testing.T) {
	f := newFixture(t)
	f.person("Alice", "engaged", "whatsapp/Alice", "androidcontacts/device/Alice")
	f.on()
	if _, err := f.g.SearchIndex(f.ctx); err != nil {
		t.Fatal(err)
	}
	c := &f.g.search
	f.g.MainChanged()
	if _, err := f.g.SearchIndex(f.ctx); err != nil { // starts a background rebuild
		t.Fatal(err)
	}
	// A newer index is kept while the rebuild runs, as SearchIndexNow does after a change.
	newer := &SearchIndex{}
	c.mu.Lock()
	f.g.MainChanged()
	c.idx, c.gen = newer, f.g.gen.Load()
	c.mu.Unlock()
	deadline := time.Now().Add(5 * time.Second)
	for {
		c.mu.Lock()
		building, idx := c.building, c.idx
		c.mu.Unlock()
		if !building {
			if idx != newer {
				t.Fatal("background rebuild replaced a newer index")
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("background rebuild did not finish")
		}
		time.Sleep(time.Millisecond)
	}
}
