package tracking

import (
	"context"
	"errors"
	"testing"
	"time"

	trk "most/core/tracking"
)

// Mark delivered (tracking.md "Delivery"): a delivery out for delivery with no delivered message is
// marked by the user, silently; the mark survives the backfill; a real status after it replaces it.
// Fictional data.
func TestMarkDeliveredUntilARealStatus(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.teaserParcel(true)
	parcels := f.all()
	if len(parcels) != 1 || parcels[0].status != trk.StageOutForDelivery {
		t.Fatalf("one parcel out for delivery: %+v", parcels)
	}
	conv := parcels[0].conv
	if c, _ := f.e.Card(ctx, conv); c == nil || !c.CanMarkDelivered || c.MarkedDelivered {
		t.Fatalf("offered on an active delivery: %+v", c)
	}
	f.now = f.now.Add(30 * time.Hour)
	notified := f.sink.notified()
	items := len(f.items(conv))
	if err := f.e.MarkDelivered(ctx, conv); err != nil {
		t.Fatal(err)
	}
	c, _ := f.e.Card(ctx, conv)
	if f.all()[0].status != trk.StageDelivered || c == nil || !c.MarkedDelivered || c.CanMarkDelivered || c.Stage != 4 {
		t.Fatalf("marked: %+v", c)
	}
	if n := len(f.items(conv)); n != items+1 {
		t.Fatalf("a Marked delivered item: %d items, was %d", n, items)
	}
	if f.sink.notified() != notified {
		t.Fatal("marking never notifies")
	}
	if err := f.e.MarkDelivered(ctx, conv); !errors.Is(err, ErrCannotMarkDelivered) {
		t.Fatalf("already delivered: %v", err)
	}
	if orders := f.orders(); len(orders) > 0 {
		if err := f.e.MarkDelivered(ctx, orders[0].conv); !errors.Is(err, ErrCannotMarkDelivered) {
			t.Fatalf("an order is no delivery: %v", err)
		}
	}
	// Reading the window again keeps it.
	if _, err := f.e.Backfill(ctx); err != nil {
		t.Fatal(err)
	}
	if p := f.all(); len(p) != 1 || p[0].status != trk.StageDelivered {
		t.Fatalf("kept by the backfill: %+v", p)
	}
	// The carrier writes the next day: the parcel is out for delivery again, and the mark no longer counts.
	f.email(f.now.Add(14*time.Hour), "mcinfo@ups.com", "UPS", "UPS Update: Package Scheduled for Delivery Today",
		"Your package is out for delivery today. Tracking Number: "+upsNum, "", dmarc("ups.com"))
	f.scan()
	c, _ = f.e.Card(ctx, conv)
	if p := f.all(); len(p) != 1 || p[0].status != trk.StageOutForDelivery || c == nil || c.MarkedDelivered || !c.CanMarkDelivered {
		t.Fatalf("a later real status replaces it: %+v %+v", p, c)
	}
}
