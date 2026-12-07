package graph

import "testing"

// TestMapPhotosRemembered (graph.md "Layers"): the Photos button is off until turned on, and the
// choice is kept, also across the map's cache.
func TestMapPhotosRemembered(t *testing.T) {
	f := newFixture(t)
	f.on()
	if m, _ := f.g.Map(f.ctx); m.PhotosOn || f.g.MapPhotosOn(f.ctx) {
		t.Fatal("photos on by default")
	}
	if err := f.g.SetMapPhotosOn(f.ctx, true); err != nil {
		t.Fatal(err)
	}
	if m, _ := f.g.Map(f.ctx); !m.PhotosOn {
		t.Fatal("photos choice not kept")
	}
	if err := f.g.SetMapPhotosOn(f.ctx, false); err != nil {
		t.Fatal(err)
	}
	if m, _ := f.g.Map(f.ctx); m.PhotosOn {
		t.Fatal("photos off not kept")
	}
}
