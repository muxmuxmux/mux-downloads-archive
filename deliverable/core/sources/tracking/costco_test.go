package tracking

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	trk "most/core/tracking"
)

// A shop whose subject names the order bare ("order 1180012345"), whose buttons go through a
// click-tracking redirect, and whose text/plain part is its HTML source again: the confirmation is
// the order, and the shipping email's UPS parcel is its parcel. Fictional order and 1Z numbers.
func TestABareOrderNumberAndAnHTMLPlainPartGiveTheOrder(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.live()
	page := func(lead, extra string) string {
		return `<html><body><table border="0" width="100%"><tr><td><p>` + lead + `</p>` + extra +
			`<p>Estimated Delivery: Thursday, December 3</p>
			<a href="https://orders.costco.ca/e/abc123?p=xyz">View order details</a>
			<p>View order details (https://www.costco.ca/OrderStatusDetailsView?orderId=1180012345)</p>
			<table border="0"><tr><td>Order Placed</td><td>Shipped</td><td>Delivered</td></tr></table></td></tr></table></body></html>`
	}
	conf := page("Thank you for ordering!", "")
	f.altPlain = conf
	f.email(f.now, "costco@orders.costco.ca", "Costco", "Your Costco.ca order 1180012345 is confirmed!", "", conf, dmarc("costco.ca"))
	ship := page("Your order has shipped!", `<p>UPS tracking number: `+upsNum+`</p>`)
	f.altPlain = ship
	f.email(f.now.Add(24*time.Hour), "costco@orders.costco.ca", "Costco", "Your Costco.ca order 1180012345 has shipped!", "", ship, dmarc("costco.ca"))
	f.scan()
	orders, parcels := f.orders(), f.all()
	if len(orders) != 1 || orders[0].status != trk.StageShipped || len(parcels) != 1 || parcels[0].status != trk.StageShipped {
		t.Fatalf("one order and its parcel: %+v %+v", orders, parcels)
	}
	if n := len(f.items(orders[0].conv)); n != 2 {
		t.Fatalf("the order holds both emails: %d", n)
	}
	oc, _ := f.e.Card(ctx, orders[0].conv)
	if len(oc.Legs) != 1 || oc.Legs[0].ConversationID != parcels[0].conv {
		t.Fatalf("the order lists its parcel: %+v", oc.Legs)
	}
	pc, _ := f.e.Card(ctx, parcels[0].conv)
	r, _ := f.e.loadRow(ctx, parcels[0].id)
	want := time.Date(2026, 12, 3, 0, 0, 0, 0, toronto)
	if pc.OrderConversationID != orders[0].conv || r == nil || !time.UnixMilli(r.card.ExpectedTS).In(toronto).Equal(want) {
		t.Fatalf("parcel: order %d, expected %v", pc.OrderConversationID, r.card.ExpectedTS)
	}
}

// The shop's emails about one UPS parcel, fictional: the shipping notice names the 1Z number; the
// out-for-delivery notice comes from another subdomain with a one-line text/plain teaser, the 1Z
// number only in its HTML, and the order number in its tracking link's path; then "was delivered".
const (
	teaserOrder = "1180012345"
	teaserLink  = "https://shipmenttracking.costco.ca/ca/odn/" + teaserOrder + "?l=en&fid=00012345678901"
)

func shopFooter() string {
	return strings.Repeat(`<p>In the past you provided Example Shop with your email address. This email is sent to you even
	if you unsubscribed, because it contains important information about your order.</p>`, 3)
}

func outForDeliveryHTML(tracking string) string {
	return `<html><body><table><tr><td><p>Today's the Day! Your shipment is out for delivery with UPS.</p>
	<p><a href="` + teaserLink + `">` + teaserLink + `</a></p>
	<p>Order Number ` + teaserOrder + `</p><p>Order Placed November 20, 2026</p>` + tracking + `
	<p><a href="` + teaserLink + `">Track My Package</a></p>
	<p><a href="https://www.costco.ca/OrderStatusDetailsView?orderId=` + teaserOrder + `">View Order</a></p>
	<p>Items Ordered: Example Patio Chair</p>` + shopFooter() + `</td></tr></table></body></html>`
}

// teaserParcel stores the shipping and out-for-delivery notices and returns the latter's blob.
func (f *fixture) teaserParcel(withNumber bool) (ofdRef string) {
	f.live()
	ship := `<html><body><p>Your order has shipped!</p><p>UPS tracking number: ` + upsNum + `</p>` + shopFooter() + `</body></html>`
	f.email(f.now, "costco@orders.costco.ca", "Costco", "Your Costco.ca order "+teaserOrder+" has shipped!", "", ship, dmarc("costco.ca"))
	f.scan()
	// The tracking number sits in inline-block columns under a zero font size, which only closes
	// the gaps between them.
	number := upsNum
	if !withNumber {
		number = "PENDING"
	}
	tracking := `<div class="two-col" style="text-align:left;font-size:0;"><div style="display:inline-block;min-width:200px">
	<table><tr><td style="display:inline-block"><span style="font-size:14px;display:inline-block">Tracking Number</span>
	<a href="` + teaserLink + `"><span style="color:#0060a9;font-size:14px;display:inline-block;">` + number + `</span></a></td></tr></table></div></div>`
	f.altPlain = "Costco.ca\r\nToday's the day! Your shipment is out for delivery with UPS. " + teaserLink
	f.email(f.now.Add(20*time.Hour), "costco@logistics.costco.ca", "Costco.ca", "Your Costco.ca Order Number "+teaserOrder+" is out for Delivery!",
		"", outForDeliveryHTML(tracking), dmarc("costco.ca"))
	ofdRef = fmt.Sprintf("blob%d", f.n)
	f.scan()
	return ofdRef
}

func (f *fixture) teaserDelivered() {
	done := `<html><body><p>Your order was delivered!</p><p><a href="https://www.costco.ca/track">Track My Package</a></p>
	<p>United Parcel Service: ` + upsNum + `</p>` + shopFooter() + `</body></html>`
	f.email(f.now.Add(28*time.Hour), "costco@orders.costco.ca", "Costco", "Your Costco.ca order "+teaserOrder+" was delivered!", "", done, dmarc("costco.ca"))
	f.scan()
}

func otherNumbers(t *testing.T, f *fixture) int {
	t.Helper()
	var n int
	if err := f.st.DB.QueryRow(`SELECT COUNT(*) FROM most_tracking_key WHERE type = 'tn' AND value <> ?`, upsNum).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// A text/plain teaser does not hide the HTML's tracking number, and the order number in the shop's
// tracking link is never a parcel: out for delivery and delivered are one parcel, which ends
// Delivered (tracking.md "Bodies", "Track buttons").
func TestATeaserPlainPartStillGivesTheHTMLTrackingNumber(t *testing.T) {
	f := newFixture(t)
	f.teaserParcel(true)
	parcels := f.all()
	if len(parcels) != 1 || parcels[0].status != trk.StageOutForDelivery {
		t.Fatalf("one parcel, out for delivery: %+v", parcels)
	}
	f.teaserDelivered()
	parcels = f.all()
	if len(parcels) != 1 || parcels[0].status != trk.StageDelivered {
		t.Fatalf("one parcel, delivered: %+v", parcels)
	}
	if n := otherNumbers(t, f); n != 0 {
		t.Fatalf("only the 1Z number is a parcel's number: %d others", n)
	}
}

// A chat an earlier reading made from a wrong number merges into the right parcel when the
// backfill reads the window again, and its wrong numbers are dropped (tracking.md "Re-reading after
// an update").
func TestReReadingMergesAParcelMadeFromAWrongNumber(t *testing.T) {
	f := newFixture(t)
	ref := f.teaserParcel(false)
	f.teaserDelivered()
	if parcels := f.all(); len(parcels) != 2 {
		t.Fatalf("without the 1Z number the link's number made a second parcel: %+v", parcels)
	}
	// The same email reads with the 1Z number now (here: its HTML states it).
	f.blobs[ref] = []byte(strings.Replace(string(f.blobs[ref]), "PENDING", upsNum, 1))
	if _, err := f.e.Backfill(context.Background()); err != nil {
		t.Fatal(err)
	}
	parcels := f.all()
	if len(parcels) != 1 || parcels[0].status != trk.StageDelivered {
		t.Fatalf("one parcel, delivered: %+v", parcels)
	}
	if n := len(f.items(parcels[0].conv)); n != 3 {
		t.Fatalf("the parcel holds the three emails: %d", n)
	}
	if n := otherNumbers(t, f); n != 0 {
		t.Fatalf("the wrong number is dropped: %d others", n)
	}
}
