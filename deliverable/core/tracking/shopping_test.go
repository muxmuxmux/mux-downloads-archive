package tracking

import (
	"strings"
	"testing"
	"time"
)

// Shopping detection (shopping.md), on fictional emails: example names, example numbers.

func shopEmail(from, name, subject, text, html string) []Finding {
	_, domain, _ := cutAt(from)
	return Detect(Input{Network: "gmail", TS: msgTime(), From: from, FromName: name, Subject: subject, Text: text, HTML: html, Domain: domain, Zone: toronto})
}

func cutAt(addr string) (string, string, bool) {
	for i := len(addr) - 1; i >= 0; i-- {
		if addr[i] == '@' {
			return addr[:i], addr[i+1:], true
		}
	}
	return addr, "", false
}

func oneOrder(t *testing.T, fs []Finding) Finding {
	t.Helper()
	o := only(fs, KindOrder)
	if len(o) != 1 {
		t.Fatalf("want one order: %+v", fs)
	}
	return o[0]
}

func TestOrdersPerStore(t *testing.T) {
	cases := []struct {
		from, name, subject, text, store, order, status, total string
	}{
		{"auto-confirm@amazon.ca", "Amazon.ca", "Your Amazon.ca order of \"Wool Socks\"", "Thanks for your order, Alice.\nOrder # 702-1234567-7654321\nWool Socks\nQuantity: 2\nOrder Total: CA$31.98",
			"Amazon", "702-1234567-7654321", StageOrdered, "CA$31.98"},
		{"help@walmart.ca", "Walmart", "We've received your order", "Order# 2000123-45678\nOrder total: $54.20", "Walmart", "2000123-45678", StageOrdered, "$54.20"},
		{"orders@costco.ca", "Costco", "Your Costco.ca order has shipped", "Order Number: 1180012345\nYour order has shipped", "Costco", "1180012345", StageShipped, ""},
		{"orders@bestbuy.ca", "Best Buy", "Thanks for your order", "Order number: BBY01-806512345678\nTotal: $129.99", "Best Buy", "BBY01-806512345678", StageOrdered, "$129.99"},
		{"orders@target.com", "Target", "Thanks for shopping with us", "Order #102000123456\nTotal $18.40", "Target", "102000123456", StageOrdered, "$18.40"},
		{"noreply@canadiantire.ca", "Canadian Tire", "Your order is ready for pickup", "Order number: 912345678\nYour order is ready for pickup.", "Canadian Tire", "912345678", StagePickup, ""},
		{"noreply@ikea.ca", "IKEA", "Order confirmation", "Order number: 1234567890\nTotal: $249.00", "IKEA", "1234567890", StageOrdered, "$249.00"},
		{"ebay@ebay.ca", "eBay", "Order confirmed: Example Camera Lens", "Order number: 12-34567-89012\nTotal: C $89.00", "eBay", "12-34567-89012", StageOrdered, ""},
		{"transaction@etsy.com", "Etsy", "Your Etsy Purchase from ExampleShop (3012345678)", "Thanks for your order!\nOrder #3012345678\nOrder total: CA$42.00", "Etsy", "3012345678", StageOrdered, "CA$42.00"},
		{"transaction@vinted.ca", "Vinted", "Your order is confirmed", "Order ID: 123456789\nTotal: $25.00", "Vinted", "123456789", StageOrdered, "$25.00"},
		{"orders@poshmark.ca", "Poshmark", "Order confirmation", "Order #ab12cd34ef\nOrder ID: 5f1234567890\nTotal: $40.00", "Poshmark", "", StageOrdered, "$40.00"},
	}
	for _, c := range cases {
		o := oneOrder(t, shopEmail(c.from, c.name, c.subject, c.text, ""))
		if o.Store != c.store || c.order != "" && o.Order != c.order || o.Status != c.status || c.total != "" && o.Total != c.total {
			t.Errorf("%s: %+v", c.store, o.Details)
		}
	}
	a := oneOrder(t, shopEmail(cases[0].from, cases[0].name, cases[0].subject, cases[0].text, ""))
	if len(a.Items) != 1 || a.Items[0].Name != "Wool Socks" || a.Items[0].Qty != 2 {
		t.Fatalf("items: %+v", a.Items)
	}
}

func TestCrossBorderTrackingNumbers(t *testing.T) {
	for _, c := range []struct{ from, text, carrier string }{
		{"transaction@notice.aliexpress.com", "Your order has shipped\nOrder ID: 8123456789012345\nTracking number: LP00123456789012 (Cainiao)", "cainiao"},
		{"orders@temu.com", "Your package has shipped\nOrder ID: PO-211-01234567890123456\nTracking number: YT2512345678901234 YunExpress", "yunexpress"},
		{"noreply@shein.com", "Your order has shipped\nOrder number: GSH12345678\nTracking number 4PX3000123456789CN", "4px"},
	} {
		fs := shopEmail(c.from, "Shop", "Shipped", c.text, "")
		d := only(fs, KindDelivery)
		if len(d) != 1 || d[0].Parcels[0].Carrier != c.carrier || TrackURL(c.carrier, d[0].Parcels[0].Number) == "" {
			t.Errorf("%s: %+v", c.carrier, fs)
		}
		if len(only(fs, KindOrder)) != 1 {
			t.Errorf("%s: the order too", c.carrier)
		}
	}
	if ps := findParcels("Tracking: "+s10Number("UA", "12345678", "YP"), ""); len(ps) != 1 || ps[0].Carrier != "yanwen" {
		t.Errorf("yanwen: %+v", ps)
	}
}

func TestOrdersWithNothingShippedAreNotShopping(t *testing.T) {
	for _, c := range []struct{ from, subject, text string }{
		{"billing@registrar.example.com", "Order confirmation", "Thanks for your order!\nOrder #123456\nexample.org domain renewal, 1 year\nTotal: $12.00"},
		{"tickets@events.example.com", "Your order", "Order #987654321\nGeneral admission × 2\nTotal: $40.00"},
		{"bob@gmail.com", "Re: order", "Order #1001 — did it ship to you yet?"},
	} {
		if o := only(shopEmail(c.from, "Example", c.subject, c.text, ""), KindOrder); len(o) != 0 {
			t.Errorf("%s: %+v", c.from, o)
		}
	}
	// Two Shopify shops sending through Shopify's mail are two stores.
	a := oneOrder(t, shopEmail("store+1@shopifyemail.com", "Example Coffee", "Order #1001 confirmed", "Order #1001\nShipping address: 1 Example Street", ""))
	b := oneOrder(t, shopEmail("store+2@shopifyemail.com", "Example Tea", "Order #1001 confirmed", "Order #1001\nShipping address: 1 Example Street", ""))
	if a.StoreKey == b.StoreKey || a.Keys()[0] == b.Keys()[0] {
		t.Fatalf("two shops: %s %s", a.StoreKey, b.StoreKey)
	}
	// The same unknown shop with something shipped is an order.
	if o := only(shopEmail("orders@nursery.example.com", "Example Nursery", "Order confirmation",
		"Order #4567\nShipping address: 1 Example Street\nTotal: $55.00", ""), KindOrder); len(o) != 1 {
		t.Fatal("an unknown shop's order with shipping")
	}
}

func TestBareOrderNumbers(t *testing.T) {
	o := oneOrder(t, shopEmail("costco@orders.costco.ca", "Costco", "Your Costco.ca order 1180012345 is confirmed!",
		"Thank you for ordering!\nView order details (https://www.costco.ca/OrderStatusDetailsView?orderId=1180012345)", ""))
	if o.Order != "1180012345" || o.Status != StageOrdered {
		t.Fatalf("subject: %+v", o.Details)
	}
	// Only the text's order page names it, the subject not.
	o = oneOrder(t, shopEmail("costco@orders.costco.ca", "Costco", "Thanks for ordering",
		"Thank you for your order!\nView order details (https://www.costco.ca/OrderStatusDetailsView?orderId=1180054321)", ""))
	if o.Order != "1180054321" {
		t.Fatalf("text address: %+v", o.Details)
	}
	// Another sender's subject with a bare number is no order.
	if fs := only(shopEmail("news@example.com", "Example", "Your order 12345678 is confirmed!", "Thanks!", ""), KindOrder); len(fs) != 0 {
		t.Fatalf("unknown sender: %+v", fs)
	}
}

// A shop's tracking page carries the order in its path: with no tracking number in the text, the
// order number is still never a parcel, even though the email names UPS (tracking.md "Track
// buttons").
func TestTheOrderInAShopsTrackingLinkIsNoParcel(t *testing.T) {
	link := "https://shipmenttracking.costco.ca/ca/odn/1180012345?l=en"
	html := `<p>Your shipment is out for delivery with UPS.</p><p>Order Number 1180012345</p><p><a href="` + link + `">Track My Package</a></p>`
	for _, f := range only(shopEmail("costco@logistics.costco.ca", "Costco.ca", "Your Costco.ca Order Number 1180012345 is out for Delivery!",
		"Your shipment is out for delivery with UPS.\nOrder Number 1180012345", html), KindDelivery) {
		for _, p := range f.Parcels {
			if p.Number == "1180012345" {
				t.Fatalf("the order number became a parcel: %+v", f.Parcels)
			}
		}
	}
}

func TestShopifyTemplate(t *testing.T) {
	html := `<img src="https://cdn.shopify.com/s/files/1/0000/0001/files/logo.png"><a href="https://shop.example.com/12345/orders/0123456789abcdef0123456789abcdef">View your order</a>`
	text := "Thank you for your purchase!\nOrder #1001\nGround Coffee × 2\nTravel Mug × 1\nTotal $46.00 CAD"
	o := oneOrder(t, shopEmail("store@coffee.example.com", "Example Coffee", "Order #1001 confirmed", text, html))
	if o.Store != "Example Coffee" || o.Order != "1001" || len(o.Items) != 2 || o.Items[0].Qty != 2 || o.Total != "$46.00" {
		t.Fatalf("shopify: %+v", o.Details)
	}
	// The shipping template, from the same shop, joins the same order.
	ship := shopEmail("store@coffee.example.com", "Example Coffee", "A shipment from order #1001 is on the way",
		"A shipment from order #1001 is on the way\nUPS tracking number: "+upsTest, html)
	if so := oneOrder(t, ship); so.Keys()[0] != o.Keys()[0] || so.Status != StageInTransit {
		t.Fatalf("shipping: %+v", so)
	}
	if d := only(ship, KindDelivery); len(d) != 1 || d[0].Order != "1001" {
		t.Fatalf("its parcel: %+v", d)
	}
}

func TestReturnsAndRefunds(t *testing.T) {
	base := "Order # 702-1234567-7654321\n"
	for _, c := range []struct{ subject, text, status string }{
		{"Your return has been created", "We've started your return.", ReturnStarted},
		{"Your return label", "Drop off by Fri 18 Dec 2026 at any UPS Store.", ReturnLabel},
		{"Return received", "We've received your return.", ReturnReceived},
		{"Your refund has been issued", "A refund of CA$23.45 has been issued to your card.", Refunded},
		{"Replacement order", "We're sending a replacement order for Wool Socks.", Replacement},
		{"Your order has been cancelled", "Your order has been cancelled.", StatusCancelled},
	} {
		o := oneOrder(t, shopEmail("returns@amazon.ca", "Amazon.ca", c.subject, base+c.text, ""))
		if o.Status != c.status {
			t.Errorf("%s: %s", c.subject, o.Status)
		}
		if c.status == Refunded && o.Refund != "CA$23.45" {
			t.Errorf("refund amount: %+v", o.Details)
		}
		if c.status == ReturnLabel && time.UnixMilli(o.ReturnBy).In(toronto).Format("2006-01-02") != "2026-12-18" {
			t.Errorf("drop off by: %+v", o.ReturnBy)
		}
	}
	if TypeOfStatus(KindOrder, ReturnLabel) != TypeReturns || TypeOfStatus(KindOrder, Refunded) != TypeOrders {
		t.Fatal("an open return is a return")
	}
	// The store's usual window, as an estimate, from delivery.
	d := Details{Kind: KindOrder, StoreKey: "amazon"}
	delivered := time.Date(2026, 12, 1, 12, 0, 0, 0, toronto).UnixMilli()
	by, est := ReturnWindow(&d, delivered)
	if !est || by != delivered+30*24*3600*1000 {
		t.Fatalf("estimated window: %d %v", by, est)
	}
	d.ReturnBy = delivered + 10
	if by, est = ReturnWindow(&d, delivered); est || by != delivered+10 {
		t.Fatal("a stated date wins")
	}
}

func TestFoodPaymentsWatchesAndListings(t *testing.T) {
	for _, c := range []struct{ from, name, subject, text string }{
		{"orders@instacart.ca", "Instacart", "Your order from Example Grocer", "Order #123456789\nTotal: $64.12"},
		{"noreply@doordash.com", "DoorDash", "Order Confirmation for Alice from Example Pizza", "Order #ABC12345\nTotal: $28.50"},
		{"noreply@skipthedishes.com", "SkipTheDishes", "Your order is on the way", "Order #4567890\nTotal $31.00"},
		{"uber.canada@uber.com", "Uber Eats", "Your Uber Eats order with Example Thai", "Thanks for your order\nOrder #8A2B3C\nTotal CA$27.40"},
	} {
		fs := shopEmail(c.from, c.name, c.subject, c.text, "")
		if len(only(fs, KindRide)) != 0 {
			t.Fatalf("%s: a food order is never a ride", c.name)
		}
		if o := oneOrder(t, fs); !o.Food {
			t.Errorf("%s: food: %+v", c.name, o.Details)
		}
	}
	pp := oneOrder(t, shopEmail("service@paypal.ca", "PayPal", "Receipt for your payment to Example Coffee",
		"Receipt for your payment to Example Coffee\nTransaction ID: 5AB12345CD6789012\nTotal $46.00 CAD", ""))
	if pp.Payment != "PayPal" || pp.Store != "Example Coffee" || pp.Total != "$46.00" || pp.Confirmation != "5AB12345CD6789012" {
		t.Fatalf("paypal: %+v", pp.Details)
	}
	kl := oneOrder(t, shopEmail("noreply@klarna.com", "Klarna", "Your purchase with Example Store", "Your purchase with Example Store\nTotal: $120.00", ""))
	if kl.Payment != "Klarna" || kl.Store != "Example Store" {
		t.Fatalf("klarna: %+v", kl.Details)
	}
	for _, from := range []string{"alerts@keepa.com", "alerts@camelcamelcamel.com"} {
		fs := shopEmail(from, "Price alert", "Price drop: Example Headphones", "Price drop for \"Example Headphones\"\nNow $79.99\nhttps://www.amazon.ca/dp/B0EXAMPLE1", "")
		w := only(fs, KindPriceWatch)
		if len(w) != 1 || w[0].Name != "Example Headphones" || w[0].Total != "$79.99" || w[0].Confirmation != "B0EXAMPLE1" {
			t.Fatalf("%s: %+v", from, fs)
		}
	}
	k := only(shopEmail("post@kijiji.ca", "Bob via Kijiji", "Re: Example bike for sale", "Bob replied to your ad.\nAd ID: 1700123456\nIs it still available?", ""), KindListing)
	if len(k) != 1 || k[0].Company != "Kijiji" || k[0].Confirmation != "1700123456" || k[0].Passengers[0] != "Bob" {
		t.Fatalf("kijiji: %+v", k)
	}
	cl := only(shopEmail("abc123@reply.craigslist.org", "Alice", "Example couch", "Hi, is the couch still available?\nhttps://toronto.craigslist.org/fuo/d/example-couch/7712345678.html", ""), KindListing)
	if len(cl) != 1 || cl[0].Company != "Craigslist" || cl[0].Confirmation != "7712345678" ||
		cl[0].ManageURL != "https://toronto.craigslist.org/fuo/d/example-couch/7712345678.html" {
		t.Fatalf("craigslist: %+v", cl)
	}
	if c := BuildCard(1, &cl[0].Details, toronto); len(c.Links) != 1 || c.Links[0].Label != "Reply in Craigslist" {
		t.Fatalf("reply in the site: %+v", c.Links)
	}
	// A seller message relayed by Amazon names the order: it joins it.
	sm := oneOrder(t, shopEmail("seller-example@marketplace.amazon.ca", "Example Seller", "Message from seller Example Seller",
		"You have a new message from the seller.\nOrder # 702-1234567-7654321\nYour item ships tomorrow.", ""))
	if sm.Order != "702-1234567-7654321" || sm.Line != "Seller message" {
		t.Fatalf("seller message: %+v", sm)
	}
}

func TestOrderCard(t *testing.T) {
	d := Details{Kind: KindOrder, Store: "Amazon", StoreKey: "amazon", Order: "702-1234567-7654321", Status: Refunded, Refund: "CA$23.45",
		Total: "CA$31.98", Items: []OrderItem{{"Wool Socks", 2}}, Start: Times{Local: "2026-12-01T09:00"}}
	d.Item = "Wool Socks"
	c := BuildCard(1, &d, toronto)
	want := map[string]string{"Store": "Amazon", "Order number": "702-1234567-7654321", "Item": "2 × Wool Socks", "Total": "CA$31.98", "Refund": "CA$23.45"}
	got := map[string]string{}
	for _, r := range c.Rows {
		got[r.Label] = r.Value
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s: %q want %q", k, got[k], v)
		}
	}
	if c.Title != "🛍️ Amazon: Wool Socks" || c.StatusLabel != "Refunded" || c.Brief.CopyValue != d.Order {
		t.Fatalf("card: %+v", c)
	}
}

func TestIKEAOrderEstimateUsesItsLabelAndWindow(t *testing.T) {
	day := time.Date(2026, 12, 11, 0, 0, 0, 0, toronto)
	placement := "Thank you for your order.\nOrder number: 804661523\nOrder date: December 1, 2026\n"
	dateBlock := "Estimated delivery date:\r\nFriday, December 11, 2026"
	full := dateBlock + "\r\n10:15 – 14:30"
	for _, tc := range []struct {
		name, host, text string
		start, end       time.Time
	}{
		{"complete, repeated preview", "orders.ikea.com", dateBlock + "\n\n" + full, day.Add(10*time.Hour + 15*time.Minute), day.Add(14*time.Hour + 30*time.Minute)},
		{"date only", "ikea.ca", dateBlock, day, time.Time{}},
		{"reverse range", "ikea.ca", dateBlock + "\n17:00-08:00", day, time.Time{}},
		{"unrelated clock range", "ikea.ca", dateBlock + "\nContact our support team\n09:30-11:00", day, time.Time{}},
		{"conflicting dates", "ikea.ca", full + "\n\nEstimated delivery date:\nDecember 12, 2026", time.Time{}, time.Time{}},
		{"conflicting times", "ikea.ca", full + "\n\n" + dateBlock + "\n12:30-14:45", day, time.Time{}},
		{"missing explicit date", "ikea.ca", "Estimated delivery date:\nContact support\n10:00-16:00", time.Time{}, time.Time{}},
		{"unsupported retailer shape", "walmart.ca", full, time.Time{}, time.Time{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			findings := shopEmail("orders@"+tc.host, "Store", "Your order 804661523", placement+tc.text, "")
			order := oneOrder(t, findings)
			ms := func(at time.Time) int64 {
				if at.IsZero() {
					return 0
				}
				return at.UnixMilli()
			}
			if order.ExpectedTS != ms(tc.start) || order.ExpectedEnd != ms(tc.end) {
				t.Fatalf("estimate = %d–%d, want %d–%d", order.ExpectedTS, order.ExpectedEnd, ms(tc.start), ms(tc.end))
			}
			if len(only(findings, KindDelivery)) > 0 {
				t.Fatal("an estimated order must not create a parcel")
			}
		})
	}
}

func TestIKEADeliveryConfirmationSeparatesPickupGuidanceFromStatus(t *testing.T) {
	const checkout = "Order number: 804661523\nFor Click & Collect please wait for an email telling you the order is\nready for pickup before visiting.\n"
	body := checkout + strings.Repeat("Details of your purchase.\n", 130) +
		"Truck delivery\n\nEstimated delivery date:\nFriday, December 11, 2026\n10:15–14:30"
	const link = `<a href="https://orders.example.com/status">Track order</a>`
	for _, test := range []struct {
		name, subject, suffix, status string
		hasEstimate                   bool
	}{
		{"checkout confirmation", "Order 804661523", "", StageOrdered, true},
		{"separate pickup notice", "Order 804661523 is ready for pickup", "", StagePickup, false},
		{"explicit pickup body", "Order 804661523", "\n\nYour order is ready for pickup.", StagePickup, false},
		{"explicit shipment subject", "Order 804661523 has shipped", "", StageShipped, true},
		{"explicit shipment body", "Order 804661523", "\nYour order has shipped.", StageShipped, true},
		{"explicit cancellation", "Order 804661523 has been cancelled", "", StatusCancelled, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			findings := shopEmail("orders@ikea.com", "IKEA", test.subject, body+test.suffix, link)
			order := oneOrder(t, findings)
			if order.Status != test.status || (order.ExpectedTS != 0) != test.hasEstimate || (order.ExpectedEnd != 0) != test.hasEstimate {
				t.Fatalf("order status or estimate is incorrect: %s, %d–%d", order.Status, order.ExpectedTS, order.ExpectedEnd)
			}
			if len(only(findings, KindDelivery)) > 0 {
				t.Fatal("a general tracking link must not create a parcel")
			}
		})
	}
}
