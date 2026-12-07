package tracking

import (
	"context"
	"strings"
	"testing"
	"time"

	"most/core/store"
	trk "most/core/tracking"
)

// Shopping in the engine (shopping.md), on fictional emails.

func dmarc(domain string) string { return "mx.google.com; dmarc=pass header.from=" + domain }

func TestAnOrderListsItsParcelAndReturnWindow(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.live()
	f.email(f.now, "auto-confirm@amazon.ca", "Amazon.ca", `Your Amazon.ca order of "Wool Socks"`,
		"Thanks for your order.\nOrder # 702-1234567-7654321\nWool Socks\nQuantity: 2\nOrder Total: CA$31.98", "", pass)
	amazonShipped(f, f.now.Add(time.Hour), pass)
	f.email(f.now.Add(48*time.Hour), "mcinfo@ups.com", "UPS", "UPS Update: Delivered",
		"Tracking Number: "+upsNum+"\nYour package was delivered.", "", upsAuth)
	f.scan()
	orders, parcels := f.orders(), f.all()
	if len(orders) != 1 || len(parcels) != 1 || parcels[0].status != trk.StageDelivered {
		t.Fatalf("one order, one parcel: %+v %+v", orders, parcels)
	}
	oc, _ := f.e.Card(ctx, orders[0].conv)
	if len(oc.Legs) != 1 || oc.Legs[0].ConversationID != parcels[0].conv || oc.Legs[0].What != "UPS" {
		t.Fatalf("parcels: %+v", oc.Legs)
	}
	// Amazon's usual 30 days from delivery, marked an estimate.
	delivered := f.now.Add(48 * time.Hour)
	if !oc.ReturnEstimated || time.UnixMilli(oc.ReturnBy).Sub(delivered) < 29*24*time.Hour {
		t.Fatalf("return by: %v %v", time.UnixMilli(oc.ReturnBy), oc.ReturnEstimated)
	}
	if pc, _ := f.e.Card(ctx, parcels[0].conv); pc.OrderConversationID != orders[0].conv {
		t.Fatal("the parcel names its order")
	}
	// The reminder is off by default; on, it is due three days before the window closes.
	if due := f.e.NextReminderDue(ctx); due != 0 {
		t.Fatalf("off by default: %v", time.UnixMilli(due))
	}
	on := true
	_ = f.e.Set(ctx, Change{ReturnWindowReminder: &on, CheckinReminder: new(bool)})
	if due := f.e.NextReminderDue(ctx); due != oc.ReturnBy-3*24*3600*1000 {
		t.Fatalf("return window reminder at %v", time.UnixMilli(due))
	}
	// A refund closes it.
	f.email(f.now.Add(72*time.Hour), "returns@amazon.ca", "Amazon.ca", "Your refund has been issued",
		"Order # 702-1234567-7654321\nA refund of CA$31.98 has been issued.", "", pass)
	f.scan()
	if o := f.orders(); o[0].status != trk.Refunded || f.e.NextReminderDue(ctx) != 0 {
		t.Fatalf("refunded: %+v", o)
	}
}

func TestAnOpenReturnIsAReturn(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.live()
	f.email(f.now, "returns@amazon.ca", "Amazon.ca", "Your return label",
		"Order # 702-1234567-7654321\nDrop off by Fri 18 Dec 2026 at any UPS Store.", "", pass)
	f.scan()
	o := f.orders()
	if len(o) != 1 || o[0].status != trk.ReturnLabel {
		t.Fatalf("return: %+v", o)
	}
	oc, _ := f.e.Card(ctx, o[0].conv)
	if oc.ReturnEstimated || time.UnixMilli(oc.ReturnBy).In(toronto).Day() != 18 {
		t.Fatalf("stated drop-off date: %v", time.UnixMilli(oc.ReturnBy))
	}
	// Never archived while the return is open.
	f.now = f.now.Add(60 * 24 * time.Hour)
	_ = f.e.ArchivePass(ctx)
	if f.orders()[0].archived {
		t.Fatal("an open return stays")
	}
}

func TestFoodOrdersAreArchivedTheNextDayAndAreNotRides(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.live()
	f.email(f.now, "uber.canada@uber.com", "Uber Eats", "Your Uber Eats order with Example Thai",
		"Thanks for your order\nOrder #8A2B3C\nTotal CA$27.40", "", dmarc("uber.com"))
	f.email(f.now, "noreply@doordash.com", "DoorDash", "Order Confirmation for Alice from Example Pizza",
		"Order #ABC12345\nTotal: $28.50", "", dmarc("doordash.com"))
	f.scan()
	if len(f.query(`t.kind = 'ride'`)) != 0 || len(f.orders()) != 2 {
		t.Fatalf("two food orders: %+v", f.query(`1`))
	}
	f.now = f.now.Add(25 * time.Hour)
	if n := f.e.ArchivePass(ctx); n != 2 {
		t.Fatalf("archived %d", n)
	}
}

func TestAPaymentReceiptJoinsItsOrder(t *testing.T) {
	f := newFixture(t)
	f.live()
	shop := `<img src="https://cdn.shopify.com/s/files/1/0000/0001/files/logo.png">`
	f.email(f.now, "store@coffee.example.com", "Example Coffee", "Order #1001 confirmed", "Thank you for your purchase!\nOrder #1001\nGround Coffee × 2\nTotal $46.00 CAD", shop,
		dmarc("coffee.example.com"))
	f.email(f.now.Add(time.Minute), "service@paypal.ca", "PayPal", "Receipt for your payment to Example Coffee",
		"Receipt for your payment to Example Coffee\nTransaction ID: 5AB12345CD6789012\nTotal $46.00 CAD", "", dmarc("paypal.ca"))
	// A receipt for another amount stays its own.
	f.email(f.now.Add(2*time.Minute), "service@paypal.ca", "PayPal", "Receipt for your payment to Example Coffee",
		"Receipt for your payment to Example Coffee\nTransaction ID: 7CD12345EF6789012\nTotal $12.00 CAD", "", dmarc("paypal.ca"))
	f.scan()
	o := f.orders()
	if len(o) != 2 {
		t.Fatalf("the order with its receipt, and another payment: %+v", o)
	}
	if n := len(f.items(o[0].conv)); n != 2 {
		t.Fatalf("the order holds the receipt: %d", n)
	}
}

func TestPriceWatchIsOptIn(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.live()
	alert := func() {
		f.email(f.now, "alerts@keepa.com", "Keepa", "Price drop: Example Headphones",
			"Price drop for \"Example Headphones\"\nNow $79.99\nhttps://www.amazon.ca/dp/B0EXAMPLE1", "", dmarc("keepa.com"))
		f.scan()
	}
	alert()
	if n := len(f.query(`t.kind = 'pricewatch'`)); n != 0 {
		t.Fatal("off by default")
	}
	on := true
	_ = f.e.Set(ctx, Change{PriceWatch: &on})
	alert()
	alert()
	if w := f.query(`t.kind = 'pricewatch'`); len(w) != 1 || len(f.items(w[0].conv)) != 2 {
		t.Fatalf("one watch per product: %+v", w)
	}
}

func TestMarketplaceRepliesAreOneThreadPerAdAndPerson(t *testing.T) {
	f := newFixture(t)
	f.live()
	for i, who := range []string{"Bob", "Bob", "Carol"} {
		f.email(f.now.Add(time.Duration(i)*time.Minute), "post@kijiji.ca", who+" via Kijiji", "Re: Example bike for sale",
			who+" replied to your ad.\nAd ID: 1700123456\nIs it still available?", "", dmarc("kijiji.ca"))
	}
	f.scan()
	l := f.query(`t.kind = 'listing'`)
	if len(l) != 2 {
		t.Fatalf("a thread per person: %+v", l)
	}
	// Read-only: Reply by email opens the latest relayed email's thread.
	c, _ := f.e.Card(context.Background(), l[0].conv)
	if c.ReplyConversationID == 0 || c.ReplyConversationID == l[0].conv {
		t.Fatalf("reply thread: %d", c.ReplyConversationID)
	}
}

func TestASellerMessageJoinsItsOrderWithReplyByEmail(t *testing.T) {
	f := newFixture(t)
	f.live()
	f.email(f.now, "auto-confirm@amazon.ca", "Amazon.ca", `Your Amazon.ca order of "Wool Socks"`,
		"Order # 702-1234567-7654321\nOrder Total: CA$31.98", "", pass)
	f.scan()
	if c, _ := f.e.Card(context.Background(), f.orders()[0].conv); c.ReplyConversationID != 0 {
		t.Fatal("no seller message yet")
	}
	f.email(f.now.Add(time.Hour), "seller-example@marketplace.amazon.ca", "Example Seller", "Message from seller Example Seller",
		"You have a new message from the seller.\nOrder # 702-1234567-7654321\nYour item ships tomorrow.", "", dmarc("marketplace.amazon.ca"))
	f.scan()
	o := f.orders()
	if len(o) != 1 || len(f.items(o[0].conv)) != 2 {
		t.Fatalf("the message joins the order: %+v", o)
	}
	if c, _ := f.e.Card(context.Background(), o[0].conv); c.ReplyConversationID == 0 {
		t.Fatal("reply by email")
	}
}

func TestCrossBorderParcelJoinsItsOrder(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.live()
	f.email(f.now, "transaction@notice.aliexpress.com", "AliExpress", "Order confirmed",
		"Order ID: 8123456789012345\nTotal: CA$12.34", "", dmarc("aliexpress.com"))
	f.email(f.now.Add(24*time.Hour), "transaction@notice.aliexpress.com", "AliExpress", "Your order has shipped",
		"Your order has shipped\nOrder ID: 8123456789012345\nTracking number: LP00123456789012 (Cainiao)", "", dmarc("aliexpress.com"))
	f.scan()
	o, p := f.orders(), f.all()
	if len(o) != 1 || len(p) != 1 {
		t.Fatalf("one order, one parcel: %+v %+v", o, p)
	}
	if oc, _ := f.e.Card(ctx, o[0].conv); len(oc.Legs) != 1 || oc.Legs[0].What != "Cainiao" {
		t.Fatalf("its parcel: %+v", oc.Legs)
	}
}

func TestIKEANoticePersistsItsDeliveryWindowOnTheOrder(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.live()
	const from = "orders@notice.ikea.com"
	const subject = "Your IKEA order 804661523"
	const checkout = "Order number: 804661523\nFor Click & Collect please wait for an email telling you your order is\nready for pickup before visiting the store.\n"
	const prefix = "Your order details\nOrder number: 804661523\n\nEstimated delivery date:\n"
	// The stored email text ends before the delivery estimate in the raw MIME.
	f.stored = checkout
	f.altPlain = checkout + strings.Repeat("Details of your purchase.\n", 130) +
		"Truck delivery\n\nEstimated delivery date:\nFriday, December 11, 2026\n10:15-14:30"
	f.email(f.now, from, "IKEA", subject, "", `<a href="https://orders.example.com/status">Track order</a>`, dmarc("notice.ikea.com"))
	f.email(f.now.Add(time.Hour), from, "IKEA", "Invoice for your order", "Order number: 804661523\nThank you for your purchase.", "", dmarc("notice.ikea.com"))
	f.email(f.now.Add(2*time.Hour), from, "IKEA", subject, prefix+"Saturday, December 12, 2026\n11:00-19:00", "",
		"mx.google.com; dmarc=fail header.from=notice.ikea.com")
	f.scan()
	orders := f.orders()
	if len(orders) != 1 || len(f.all()) != 0 || orders[0].status != trk.StageOrdered {
		t.Fatalf("wanted one placed order and no parcel: %+v", orders)
	}
	if _, err := f.st.DB.Exec(`UPDATE most_tracking_source
		SET finding=json_set(json_remove(finding,'$.expected_ts','$.expected_end'),'$.status','pickup')
		WHERE tracking_id=? AND json_extract(finding,'$.expected_ts')>0`, orders[0].id); err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.DB.Exec(`UPDATE most_tracking SET status='pickup',
		card=json_set(json_remove(card,'$.expected_ts','$.expected_end'),'$.status','pickup') WHERE id=?`,
		orders[0].id); err != nil {
		t.Fatal(err)
	}
	if err := f.st.SetSourceState(ctx, AccountID, "backfill", "13"); err != nil || !f.e.BackfillDue(ctx) {
		t.Fatalf("the saved order needs a local re-scan: %v", err)
	}
	if _, err := f.e.Backfill(ctx); err != nil || f.e.BackfillDue(ctx) {
		t.Fatalf("local backfill did not settle: %v", err)
	}
	if after := f.orders(); len(after) != 1 || after[0].id != orders[0].id || after[0].status != trk.StageOrdered || len(f.all()) != 0 {
		t.Fatalf("the saved order should be updated in place: %+v", after)
	}
	card, err := f.e.Card(ctx, orders[0].conv)
	if err != nil {
		t.Fatal(err)
	}
	day := time.Date(2026, 12, 11, 0, 0, 0, 0, toronto)
	outlook, err := f.st.CalendarDeliveryEstimates(ctx, store.GlobalProfile, day.UnixMilli(),
		day.AddDate(0, 0, 1).UnixMilli(), f.now, toronto, toronto)
	if err != nil || len(outlook) != 1 {
		t.Fatalf("stored order should produce one estimate: %+v, %v", outlook, err)
	}
	entry := outlook[0]
	if entry.ConversationID != orders[0].conv || entry.AllDay || entry.Start != day.Add(10*time.Hour+15*time.Minute).UnixMilli() ||
		entry.End != day.Add(14*time.Hour+30*time.Minute).UnixMilli() || entry.Source == nil || entry.Source.ItemID <= 0 {
		t.Fatalf("Calendar lost explicit IKEA source times or provenance: %+v", entry)
	}
	for _, row := range card.Rows {
		if row.Label == "Expected delivery" && row.Value == "Fri 11 Dec · 10:15–14:30" {
			return
		}
	}
	t.Fatalf("trusted delivery window missing after scan: %+v", card.Rows)
}
