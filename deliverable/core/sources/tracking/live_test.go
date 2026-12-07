package tracking

import (
	"context"
	"testing"
	"time"

	trk "most/core/tracking"
)

// Everything here is made up: example.com shops, test numbers and fake codes.

func TestLiveSettingsDefaults(t *testing.T) {
	f := newFixture(t)
	s := f.e.Settings(context.Background())
	if !s.LiveUpdates || !s.LiveDeliveries || !s.LiveFlights || s.LiveRides {
		t.Fatalf("defaults: %+v", s.LiveSettings)
	}
	off, on := false, true
	if err := f.e.Set(context.Background(), Change{LiveFlights: &off, LiveRides: &on}); err != nil {
		t.Fatal(err)
	}
	s = f.e.Settings(context.Background())
	if !s.LiveUpdates || !s.LiveDeliveries || s.LiveFlights || !s.LiveRides {
		t.Fatalf("after a change: %+v", s.LiveSettings)
	}
}

func TestLiveCandidatesFollowTheDeliveryAndTheSwitches(t *testing.T) {
	f := newFixture(t)
	f.live()
	ctx := context.Background()
	amazonShipped(f, f.now, pass)
	f.scan()
	f.text(f.now.Add(26*time.Hour), "69877", "", "UPS: Your package "+upsNum+" is out for delivery today.")
	f.scan()
	f.now = f.now.Add(27 * time.Hour)
	got, err := f.e.LiveCandidates(ctx)
	if err != nil || len(got) != 1 {
		t.Fatalf("candidates: %+v %v", got, err)
	}
	e := got[0]
	if e.Kind != trk.KindDelivery || e.Status != trk.StageOutForDelivery || e.Stage != 3 || e.Carrier != "UPS" ||
		e.CopyValue != upsNum || e.TrackURL != trk.TrackURL("ups", upsNum) || e.ConversationID == 0 {
		t.Fatalf("entry: %+v", e)
	}
	off := false
	if err = f.e.Set(ctx, Change{LiveDeliveries: &off}); err != nil {
		t.Fatal(err)
	}
	if got, _ = f.e.LiveCandidates(ctx); len(got) != 0 {
		t.Fatalf("deliveries off: %+v", got)
	}
	on := true
	_ = f.e.Set(ctx, Change{LiveDeliveries: &on, LiveUpdates: &off})
	if got, _ = f.e.LiveCandidates(ctx); len(got) != 0 {
		t.Fatalf("live updates off: %+v", got)
	}
	_ = f.e.Set(ctx, Change{LiveUpdates: &on})
	// Three days later (past the expected day too) the stale Out for delivery is no longer a candidate.
	f.now = f.now.Add(72 * time.Hour)
	if got, _ = f.e.LiveCandidates(ctx); len(got) != 0 {
		t.Fatalf("stale: %+v", got)
	}
}

// A shop's "out for delivery" email that names no tracking number advances the order itself; the
// order stays out for delivery (never settled as completed by its date) and gets the delivery's
// Live Update until a parcel of its own is tracked (tracking.md "What gets one").
func TestOrderOutForDeliveryWithoutParcelGetsALiveUpdate(t *testing.T) {
	f := newFixture(t)
	f.live()
	ctx := context.Background()
	f.email(f.now.Add(-10*24*time.Hour), "auto-confirm@amazon.ca", "Amazon.ca", "Your Amazon.ca order",
		"Thanks for your order.\nOrder # 702-1234567-7654321\nOak side table\nOrder Total: CA$129.99", "", pass)
	f.scan()
	if o := f.orders(); len(o) != 1 || o[0].status != trk.StageOrdered {
		t.Fatalf("a past order keeps its status, not completed: %+v", o)
	}
	f.email(f.now, "shipment-tracking@amazon.ca", "Amazon.ca", "Your package is out for delivery",
		"Good news! Your package is out for delivery today.\nOrder # 702-1234567-7654321\nOak side table", "", pass)
	f.scan()
	if o := f.orders(); len(o) != 1 || o[0].status != trk.StageOutForDelivery || len(f.all()) != 0 {
		t.Fatalf("the order is out for delivery, with no parcel: %+v %+v", o, f.all())
	}
	got, err := f.e.LiveCandidates(ctx)
	if err != nil || len(got) != 1 || got[0].Kind != trk.KindDelivery || got[0].Status != trk.StageOutForDelivery ||
		got[0].ConversationID != f.orders()[0].conv {
		t.Fatalf("the order's Live Update: %+v %v", got, err)
	}
	off := false
	_ = f.e.Set(ctx, Change{LiveDeliveries: &off})
	if got, _ = f.e.LiveCandidates(ctx); len(got) != 0 {
		t.Fatalf("follows the Delivery switch: %+v", got)
	}
}

// Once a parcel of the order is tracked, only the parcel gets the Live Update.
func TestOrderWithATrackedParcelLeavesTheLiveUpdateToIt(t *testing.T) {
	f := newFixture(t)
	f.live()
	amazonShipped(f, f.now, pass)
	f.scan()
	f.text(f.now.Add(26*time.Hour), "69877", "", "UPS: Your package "+upsNum+" is out for delivery today.")
	f.scan()
	f.now = f.now.Add(27 * time.Hour)
	got, err := f.e.LiveCandidates(context.Background())
	if err != nil || len(got) != 1 || got[0].ConversationID != f.all()[0].conv {
		t.Fatalf("one candidate, the parcel: %+v %+v", got, f.all())
	}
}

// A shop's delivery-scheduled notice and its "will be delivered today" notice are not Delivered: the
// order is out for delivery today and gets its Live Update.
func TestOrderWillBeDeliveredTodayIsOutForDelivery(t *testing.T) {
	f := newFixture(t)
	f.live()
	ctx := context.Background()
	f.email(f.now.Add(-7*24*time.Hour), "auto-confirm@amazon.ca", "Amazon.ca", "Your Amazon.ca order",
		"Thanks for your order.\nOrder # 702-1234567-7654321\nOak side table", "", pass)
	f.email(f.now.Add(-2*24*time.Hour), "shipment-tracking@amazon.ca", "Amazon.ca", "Your delivery is scheduled",
		"Your delivery is scheduled. It will be delivered to your address on Friday.\nOrder # 702-1234567-7654321", "", pass)
	f.email(f.now, "shipment-tracking@amazon.ca", "Amazon.ca", "Arriving today",
		"Your order will be delivered today between 9 AM and 1 PM.\nOrder # 702-1234567-7654321", "", pass)
	f.scan()
	if o := f.orders(); len(o) != 1 || o[0].status != trk.StageOutForDelivery {
		t.Fatalf("out for delivery, not delivered: %+v", o)
	}
	if got, _ := f.e.LiveCandidates(ctx); len(got) != 1 || got[0].Status != trk.StageOutForDelivery {
		t.Fatalf("its Live Update: %+v", got)
	}
}

// A several-box order without tracking numbers: after the first box was delivered, the second box's
// "arriving today" notice still gives the order an out-for-delivery Live Update, while the order's
// own status stays Delivered (tracking.md "What gets one").
func TestSecondBoxOfAnOrderGetsItsOwnLiveUpdate(t *testing.T) {
	f := newFixture(t)
	f.live()
	ctx := context.Background()
	f.email(f.now.Add(-7*24*time.Hour), "auto-confirm@amazon.ca", "Amazon.ca", "Your Amazon.ca order",
		"Thanks for your order.\nOrder # 702-1234567-7654321\nOak side table\nOak bench", "", pass)
	f.email(f.now.Add(-2*24*time.Hour), "shipment-tracking@amazon.ca", "Amazon.ca", "Delivered: Oak bench",
		"Your package was delivered.\nOrder # 702-1234567-7654321\nOak bench", "", pass)
	f.email(f.now, "shipment-tracking@amazon.ca", "Amazon.ca", "Arriving today",
		"Your order will be delivered today between 9 AM and 1 PM.\nOrder # 702-1234567-7654321\nOak side table", "", pass)
	f.scan()
	if o := f.orders(); len(o) != 1 || o[0].status != trk.StageDelivered {
		t.Fatalf("the order's own status stays delivered: %+v", o)
	}
	got, err := f.e.LiveCandidates(ctx)
	if err != nil || len(got) != 1 || got[0].Status != trk.StageOutForDelivery {
		t.Fatalf("the second box's Live Update: %+v %v", got, err)
	}
	// Once the second box is delivered too, the Live Update is in its end state.
	f.email(f.now.Add(3*time.Hour), "shipment-tracking@amazon.ca", "Amazon.ca", "Delivered: Oak side table",
		"Your package was delivered.\nOrder # 702-1234567-7654321\nOak side table", "", pass)
	f.scan()
	f.now = f.now.Add(3 * time.Hour)
	if got, _ = f.e.LiveCandidates(ctx); len(got) != 1 || got[0].Status != trk.StageDelivered {
		t.Fatalf("delivered end state: %+v", got)
	}
}
