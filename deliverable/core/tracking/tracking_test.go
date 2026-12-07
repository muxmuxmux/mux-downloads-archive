package tracking

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// All data here is made up: example.com shops, fictional people, test numbers and fake codes.

var toronto, _ = time.LoadLocation("America/Toronto")

// only keeps the findings of one kind.
func only(fs []Finding, kind string) []Finding {
	var out []Finding
	for _, f := range fs {
		if f.Kind == kind {
			out = append(out, f)
		}
	}
	return out
}

func msgTime() time.Time { return time.Date(2026, 12, 1, 9, 0, 0, 0, toronto) }

// uspsNumber makes a valid-looking USPS number from 21 digits by adding its check digit.
func uspsNumber(body string) string {
	sum, w := 0, 3
	for i := len(body) - 1; i >= 0; i-- {
		sum += int(body[i]-'0') * w
		w = 4 - w
	}
	return body + fmt.Sprint((10-sum%10)%10)
}

// s10Number makes a UPU S10 number with its check digit.
func s10Number(prefix, digits, country string) string {
	w := []int{8, 6, 4, 2, 3, 5, 9, 7}
	sum := 0
	for i := 0; i < 8; i++ {
		sum += int(digits[i]-'0') * w[i]
	}
	c := 11 - sum%11
	if c == 10 {
		c = 0
	} else if c == 11 {
		c = 5
	}
	return prefix + digits + fmt.Sprint(c) + country
}

const upsTest = "1Z999AA10123456784"

func TestJSONLDOrderWithParcel(t *testing.T) {
	html := `<html><head><script type="application/ld+json">
{"@context":"http://schema.org","@type":"Order","merchant":{"@type":"Organization","name":"Example Shop"},
 "orderNumber":"EX-55012","orderStatus":"http://schema.org/OrderInTransit",
 "acceptedOffer":[{"@type":"Offer","itemOffered":{"@type":"Product","name":"Blue Kettle"}},{"@type":"Offer","itemOffered":{"@type":"Product","name":"Mug"}}],
 "orderDelivery":{"@type":"ParcelDelivery","trackingNumber":"` + upsTest + `","carrier":{"@type":"Organization","name":"UPS"},
   "expectedArrivalUntil":"2026-12-04T20:00:00-05:00"}}
</script></head><body>Thanks</body></html>`
	fs := Detect(Input{Network: "gmail", TS: msgTime(), From: "orders@shop.example.com", FromName: "Example Shop", Subject: "Your order shipped",
		HTML: html, Text: "Thanks", Domain: "shop.example.com", Zone: toronto})
	if o := only(fs, KindOrder); len(o) != 1 || o[0].Order != "EX-55012" || len(o[0].Items) != 2 || o[0].Status != StageInTransit {
		t.Fatalf("the order: %+v", o)
	}
	fs = only(fs, KindDelivery)
	if len(fs) != 1 {
		t.Fatalf("findings: %+v", fs)
	}
	f := fs[0]
	if f.Kind != KindDelivery || f.Method != MethodMarkup || f.Status != StageInTransit || f.Order != "EX-55012" || f.Store != "Example Shop" {
		t.Fatalf("finding: %+v", f)
	}
	if len(f.Parcels) != 1 || f.Parcels[0].Carrier != "ups" || f.Parcels[0].Number != upsTest {
		t.Fatalf("parcels: %+v", f.Parcels)
	}
	if f.Item != "Blue Kettle" || f.MoreItems != 1 || f.ExpectedTS == 0 {
		t.Fatalf("item and date: %+v", f)
	}
	keys := f.Keys()
	if keys[0].String() != "tn:"+upsTest || keys[1].String() != "order:exampleshop:EX-55012" {
		t.Fatalf("keys: %v", keys)
	}
	c := BuildCard(1, &f.Details, toronto)
	if c.Stage != 2 || c.Links[0].URL != "https://www.ups.com/track?tracknum="+upsTest || c.Title != "📦 Example Shop: Blue Kettle" {
		t.Fatalf("card: %+v", c)
	}
}

func TestMicrodataFlightReservation(t *testing.T) {
	html := `<div itemscope itemtype="http://schema.org/FlightReservation">
  <meta itemprop="reservationNumber" content="QX7K2B"/>
  <meta itemprop="reservationStatus" content="http://schema.org/ReservationConfirmed"/>
  <div itemprop="underName" itemscope itemtype="http://schema.org/Person"><meta itemprop="name" content="Alice Example"/></div>
  <meta itemprop="airplaneSeat" content="23A"/>
  <meta itemprop="ticketToken" content="qrCode:M1EXAMPLE/ALICE"/>
  <link itemprop="checkinUrl" href="https://www.aircanada.com/checkin?pnr=QX7K2B"/>
  <div itemprop="reservationFor" itemscope itemtype="http://schema.org/Flight">
    <meta itemprop="flightNumber" content="856"/>
    <div itemprop="airline" itemscope itemtype="http://schema.org/Airline"><meta itemprop="name" content="Air Canada"/><meta itemprop="iataCode" content="AC"/></div>
    <div itemprop="departureAirport" itemscope itemtype="http://schema.org/Airport"><meta itemprop="name" content="Toronto Pearson"/><meta itemprop="iataCode" content="YYZ"/></div>
    <meta itemprop="departureTime" content="2026-12-12T18:30:00-05:00"/>
    <meta itemprop="departureTerminal" content="1"/>
    <div itemprop="arrivalAirport" itemscope itemtype="http://schema.org/Airport"><meta itemprop="name" content="London Heathrow"/><meta itemprop="iataCode" content="LHR"/></div>
    <meta itemprop="arrivalTime" content="2026-12-13T06:40:00+00:00"/>
  </div>
</div>`
	fs := Detect(Input{Network: "gmail", TS: msgTime(), From: "confirmation@aircanada.ca", Subject: "Booking confirmation", HTML: html,
		Domain: "aircanada.ca", Zone: toronto})
	if len(fs) != 1 {
		t.Fatalf("findings: %+v", fs)
	}
	f := fs[0]
	if f.Kind != KindFlight || f.Airline != "AC" || f.Number != "856" || f.Date != "2026-12-12" || f.PNR != "QX7K2B" {
		t.Fatalf("flight: %+v", f)
	}
	if f.Depart.Local != "2026-12-12T18:30" || !f.Depart.ZoneKnown || f.Arrive.Local != "2026-12-13T06:40" {
		t.Fatalf("times: %+v %+v", f.Depart, f.Arrive)
	}
	if f.CheckinURL == "" || len(f.Seats) != 1 || f.Passengers[0] != "Alice Example" || f.From.Terminal != "1" {
		t.Fatalf("details: %+v", f)
	}
	if got := Title(&f.Details); got != "✈️ AC 856 YYZ→LHR · Sat 12 Dec" {
		t.Fatalf("title %q", got)
	}
	c := BuildCard(2, &f.Details, toronto)
	if c.Barcode == nil || c.Barcode.Format != "qr" || c.Rows[0].Label != "Booking code" || !c.Rows[0].Copy {
		t.Fatalf("card: %+v", c)
	}
	if c.Segments[0].Depart != "Sat 12 Dec 18:30" || c.Segments[0].FromDetail != "Terminal 1" {
		t.Fatalf("segment: %+v", c.Segments[0])
	}
}

func TestLinksOnlyFromTheAuthenticatedDomain(t *testing.T) {
	in := &Input{Domain: "mail.example.com"}
	if safeLink(in, "https://evil.example.net/checkin", "AC") != "" {
		t.Error("a foreign host must be dropped")
	}
	if safeLink(in, "http://example.com/x", "") != "" {
		t.Error("plain http must be dropped")
	}
	if safeLink(in, "https://www.example.com/manage", "") == "" {
		t.Error("the sender's own domain is kept")
	}
	if safeLink(in, "https://www.aircanada.com/checkin", "AC") == "" {
		t.Error("the airline's own domain is kept")
	}
	if safeLink(&Input{}, "https://www.example.com/", "") != "" {
		t.Error("an unauthenticated email gives no links")
	}
}

func TestAmazonStylePlainText(t *testing.T) {
	text := "Hello Alice,\nYour package is on the way.\nArriving Tuesday\nOrder # 702-1234567-7654321\nTracking ID: TBA123456789012\n"
	fs := Detect(Input{Network: "gmail", TS: msgTime(), From: "shipment-tracking@amazon.ca", FromName: "Amazon.ca",
		Subject: `Shipped: "Wool Socks, Grey, Size M..." and 1 more item`, Text: text, Domain: "amazon.ca", Zone: toronto})
	if o := only(fs, KindOrder); len(o) != 1 || o[0].Status != StageShipped || o[0].Order != "702-1234567-7654321" {
		t.Fatalf("the order: %+v", o)
	}
	fs = only(fs, KindDelivery)
	if len(fs) != 1 {
		t.Fatalf("findings: %+v", fs)
	}
	f := fs[0]
	if f.Store != "Amazon" || f.Order != "702-1234567-7654321" || f.Status != StageShipped || f.Item != "Wool Socks, Grey, Size M" || f.MoreItems != 1 {
		t.Fatalf("finding: %+v", f)
	}
	if len(f.Parcels) != 1 || f.Parcels[0].Carrier != "amazon" {
		t.Fatalf("parcels: %+v", f.Parcels)
	}
	// Tuesday after Tue 1 Dec 2026 is the same day.
	if got := time.UnixMilli(f.ExpectedTS).In(toronto).Format("2006-01-02"); got != "2026-12-01" {
		t.Fatalf("expected %s", got)
	}
}

func TestCarrierEmailsAndNumbers(t *testing.T) {
	ups := Detect(Input{Network: "gmail", TS: msgTime(), From: "mcinfo@ups.com", FromName: "UPS", Subject: "UPS Update: Package Scheduled for Delivery Today",
		Text: "Your package is out for delivery.\nTracking Number: 1Z 999 AA1 01 2345 6784\nShipped from: Example Shop", Domain: "ups.com"})
	if len(ups) != 1 || ups[0].Status != StageOutForDelivery || ups[0].Parcels[0].Number != upsTest || ups[0].Store != "" {
		t.Fatalf("ups: %+v", ups)
	}
	fedex := Detect(Input{Network: "gmail", TS: msgTime(), From: "trackingupdates@fedex.com", Subject: "Your package has been delivered",
		Text: "FedEx tracking number 7489 1234 5678 was delivered to the front door.", Domain: "fedex.com"})
	if len(fedex) != 1 || fedex[0].Parcels[0].Number != "748912345678" || fedex[0].Parcels[0].Carrier != "fedex" || fedex[0].Status != StageDelivered {
		t.Fatalf("fedex: %+v", fedex)
	}
	usps := uspsNumber("940011189922385712345")
	us := Detect(Input{Network: "gmail", TS: msgTime(), From: "auto-reply@usps.com", Subject: "USPS® Expected Delivery",
		Text: "Tracking Number: " + usps + "\nIn transit to the next facility", Domain: "usps.com"})
	if len(us) != 1 || us[0].Parcels[0].Carrier != "usps" || us[0].Status != StageInTransit {
		t.Fatalf("usps: %+v", us)
	}
	cp := s10Number("RR", "12345678", "CA")
	ca := findParcels("Your parcel "+cp+" is on its way", "")
	if len(ca) != 1 || ca[0].Carrier != "canadapost" {
		t.Fatalf("canada post: %+v", ca)
	}
	if bad := findParcels("Your parcel RR123456780CA", ""); len(bad) != 0 && bad[0].Number == "RR123456780CA" && !s10Valid("RR123456780CA") {
		t.Fatalf("a wrong check digit is no number: %+v", bad)
	}
	// A bare 12-digit number without a carrier or a tracking word is nothing.
	if ps := findParcels("Invoice 123456789012 for your account", ""); len(ps) != 0 {
		t.Fatalf("noise: %+v", ps)
	}
	if TrackURL("fedex", "748912345678") != "https://www.fedex.com/wtrk/track/?trknbr=748912345678" {
		t.Fatal("fedex url")
	}
}

func TestAirlinePlainTextRoundTrip(t *testing.T) {
	text := `Booking reference: QX7K2B

Passenger: Alice Example

Depart
AC 856 Sat 12 Dec 2026
Toronto (YYZ) 18:30 - London Heathrow (LHR) 06:40
Seat 23A

Return
AC 857 Sun 20 Dec 2026
London Heathrow (LHR) 10:05 - Toronto (YYZ) 13:10
1 checked bag`
	fs := Detect(Input{Network: "gmail", TS: msgTime(), From: "info@aircanada.ca", FromName: "Air Canada", Subject: "Your booking confirmation QX7K2B",
		Text: text, Domain: "aircanada.ca", Zone: toronto})
	if len(fs) != 2 {
		t.Fatalf("want two flights: %+v", fs)
	}
	out, back := fs[0], fs[1]
	if out.Number != "856" || out.Date != "2026-12-12" || out.From.Code != "YYZ" || out.To.Code != "LHR" || out.PNR != "QX7K2B" {
		t.Fatalf("outbound: %+v", out)
	}
	if out.Depart.Local != "2026-12-12T18:30" || out.Arrive.Local != "2026-12-13T06:40" || !out.Depart.ZoneKnown {
		t.Fatalf("outbound times: %+v %+v", out.Depart, out.Arrive)
	}
	if back.Number != "857" || back.Date != "2026-12-20" || back.From.Code != "LHR" {
		t.Fatalf("return: %+v", back)
	}
	if out.Passengers[0] != "Alice Example" || out.Baggage == "" {
		t.Fatalf("details: %+v", out)
	}
	if out.Keys()[0].String() != "flight:AC856:2026-12-12" || out.Keys()[1].String() != "pnr:QX7K2B" {
		t.Fatalf("keys: %v", out.Keys())
	}
}

func TestAirlineChangeWithOnlyABookingCode(t *testing.T) {
	fs := Detect(Input{Network: "gmail", TS: msgTime(), From: "info@aircanada.ca", Subject: "Your flight has been delayed",
		Text: "Your flight has been delayed. Booking reference: QX7K2B. New departure time 19:05.", Domain: "aircanada.ca"})
	if len(fs) != 1 || fs[0].PNR != "QX7K2B" || fs[0].Status != FlightDelayed || fs[0].Date != "" {
		t.Fatalf("change: %+v", fs)
	}
	for _, k := range fs[0].Keys() {
		if k.Strong() {
			t.Fatalf("only a weak key: %v", fs[0].Keys())
		}
	}
}

func TestTexts(t *testing.T) {
	fs := Detect(Input{Network: "gmessages", TS: msgTime(), From: "69877", FromName: "69877",
		Text: "UPS: Your package " + upsTest + " is out for delivery today. Reply STOP to opt out."})
	if len(fs) != 1 || fs[0].Status != StageOutForDelivery || fs[0].Parcels[0].Carrier != "ups" {
		t.Fatalf("ups text: %+v", fs)
	}
	gate := Detect(Input{Network: "gmessages", TS: msgTime(), From: "Air Canada", FromName: "Air Canada",
		Text: "Air Canada: AC856 on 12 Dec now departs from gate D41. Boarding at 17:50."})
	if len(gate) != 1 || gate[0].Number != "856" || gate[0].From.Gate != "D41" || gate[0].Date != "2026-12-12" {
		t.Fatalf("gate text: %+v", gate)
	}
	for _, c := range []struct {
		handle, phone string
		want          bool
	}{
		{"69877", "", true}, {"AMAZON", "", true}, {"Air Canada", "", true}, {"+16135550101", "+16135550101", false},
		{"Bob", "+16135550102", false}, {"12", "", false}, {"1234567", "", false},
	} {
		if got := SMSSenderTrusted(c.handle, c.phone); got != c.want {
			t.Errorf("SMSSenderTrusted(%q, %q) = %v", c.handle, c.phone, got)
		}
	}
}

func TestOtherReservations(t *testing.T) {
	html := `<script type="application/ld+json">[
 {"@context":"http://schema.org","@type":"LodgingReservation","reservationNumber":"H7Q2X","reservationStatus":"http://schema.org/ReservationConfirmed",
  "underName":{"@type":"Person","name":"Alice Example"},"reservationFor":{"@type":"LodgingBusiness","name":"Hotel Example","address":{"@type":"PostalAddress","streetAddress":"1 Example Rd","addressLocality":"London"}},
  "checkinDate":"2026-12-13T15:00:00+00:00","checkoutDate":"2026-12-19T11:00:00+00:00"},
 {"@context":"http://schema.org","@type":"FoodEstablishmentReservation","reservationNumber":"T55","reservationFor":{"@type":"FoodEstablishment","name":"Example Bistro"},
  "startTime":"2026-12-14T19:30:00+00:00","partySize":"2"},
 {"@context":"http://schema.org","@type":"EventReservation","reservationNumber":"E-1","reservationFor":{"@type":"Event","name":"Example Concert","startDate":"2026-12-15T20:00:00+00:00","location":{"@type":"Place","name":"Example Hall"}},
  "reservedTicket":{"@type":"Ticket","ticketToken":"barcode128:123456"}}
]</script>`
	fs := Detect(Input{Network: "gmail", TS: msgTime(), From: "book@example.com", HTML: html, Domain: "example.com"})
	if len(fs) != 3 {
		t.Fatalf("findings: %+v", fs)
	}
	if Title(&fs[0].Details) != "🏨 Hotel Example · 13–19 Dec" || fs[0].Address != "1 Example Rd, London" {
		t.Fatalf("hotel: %q %+v", Title(&fs[0].Details), fs[0])
	}
	if fs[1].PartySize != 2 || fs[1].Kind != KindRestaurant {
		t.Fatalf("restaurant: %+v", fs[1])
	}
	if b := ParseTicketToken(fs[2].TicketToken); b == nil || b.Format != "code128" {
		t.Fatalf("event barcode: %+v", fs[2])
	}
}

func TestFoldNeverMovesBackwards(t *testing.T) {
	ev := func(ts int64, status string) Evidence {
		f := Finding{}
		f.Kind, f.Status = KindDelivery, status
		f.Parcels = []Parcel{{"ups", upsTest}}
		return Evidence{TS: ts, Finding: f}
	}
	if d := Fold([]Evidence{ev(1, StageShipped), ev(2, StageOutForDelivery), ev(3, StageInTransit)}); d.Status != StageOutForDelivery {
		t.Fatalf("backwards: %s", d.Status)
	}
	if d := Fold([]Evidence{ev(1, StageShipped), ev(2, StageException)}); d.Status != StageException {
		t.Fatalf("exception: %s", d.Status)
	}
	if d := Fold([]Evidence{ev(1, StageShipped), ev(2, StageException), ev(3, StageOutForDelivery)}); d.Status != StageOutForDelivery {
		t.Fatalf("after exception: %s", d.Status)
	}
	d := Fold([]Evidence{ev(1, StageShipped), ev(5, StageDelivered), ev(6, StageException)})
	if d.Status != StageDelivered || d.DeliveredTS != 5 {
		t.Fatalf("delivered is final: %+v", d)
	}
}

// Mark delivered makes a delivery Delivered until a real status arrives after it, even one before
// Delivered (tracking.md "Delivery", Mark delivered).
func TestMarkDeliveredHoldsUntilARealStatus(t *testing.T) {
	ev := func(ts int64, status string) Evidence {
		f := Finding{Method: MethodRules}
		f.Kind, f.Status = KindDelivery, status
		f.Parcels = []Parcel{{"ups", upsTest}}
		return Evidence{TS: ts, Finding: f}
	}
	mark := Evidence{TS: 5, Finding: MarkedDelivered(5)}
	d := Fold([]Evidence{ev(1, StageShipped), ev(2, StageOutForDelivery), mark})
	if d.Status != StageDelivered || d.DeliveredTS != 5 || !d.MarkedDelivered || len(d.Parcels) != 1 {
		t.Fatalf("marked: %+v", d)
	}
	if c := BuildCard(1, &d, toronto); !c.MarkedDelivered || c.Stage != 4 {
		t.Fatalf("card: %+v", c)
	}
	// The mark no longer counts: the stage is what the messages say, never moving backwards.
	for later, want := range map[string]string{StageOutForDelivery: StageOutForDelivery, StageException: StageException,
		StageInTransit: StageOutForDelivery} {
		d = Fold([]Evidence{ev(1, StageShipped), ev(2, StageOutForDelivery), mark, ev(9, later)})
		if d.Status != want || d.MarkedDelivered || d.DeliveredTS != 0 {
			t.Fatalf("a later %s replaces the mark: %+v", later, d)
		}
	}
	d = Fold([]Evidence{ev(1, StageShipped), mark, ev(9, StageDelivered)})
	if d.Status != StageDelivered || d.MarkedDelivered || d.DeliveredTS != 9 {
		t.Fatalf("a real delivered: %+v", d)
	}
	// A message from before the mark, read late, does not undo it.
	d = Fold([]Evidence{ev(1, StageShipped), ev(3, StageOutForDelivery), mark})
	if d.Status != StageDelivered || !d.MarkedDelivered {
		t.Fatalf("an earlier message: %+v", d)
	}
}

func TestNumbersFromCarrierLinks(t *testing.T) {
	html := `<p>Your order is on its way!</p><a href="https://www.canadapost-postescanada.ca/track-reperage/en#/details/7023210039414604">Track</a>
<a href="https://www.ups.com/track?loc=en_CA&amp;tracknum=` + upsTest + `&amp;requester=ST/">UPS</a>`
	fs := Detect(Input{Network: "gmail", TS: msgTime(), From: "store@shop.example.com", FromName: "Example Shop", Subject: "Your order is on the way",
		Text: "Your order is on its way!", HTML: html, Domain: "shop.example.com"})
	if len(fs) != 1 || len(fs[0].Parcels) != 2 || fs[0].Parcels[0].Carrier != "canadapost" || fs[0].Parcels[1].Number != upsTest {
		t.Fatalf("link parcels: %+v", fs)
	}
	if fs[0].Store != "Example Shop" || fs[0].Status != StageInTransit {
		t.Fatalf("store and stage: %+v", fs[0])
	}
}

// longFiller is a shop email's long header of offers and links, pushing the shipment far down.
var longFiller = strings.Repeat("<p>Discover our new arrivals and member offers this season, with free returns on every item.</p>\n", 60)

func TestTrackButtonInALongShopEmail(t *testing.T) {
	// A shop's own tracking page with the number in a query parameter, far below the header; the
	// order number is near the top, no tracking number is in the text.
	html := "<html><body><p>Order # 4500123987</p>" + longFiller + `<h2>Your items are on their way</h2>
<a class="button" href="https://shop.example.com/apps/track?tracking_number=` + upsTest + `&amp;utm_source=email"><span>Track your package</span></a></body></html>`
	text := "Order # 4500123987\n" + strings.Repeat("Discover our new arrivals and member offers this season, with free returns on every item.\n", 60) +
		"Your items are on their way\nTrack your package"
	fs := Detect(Input{Network: "gmail", TS: msgTime(), From: "orders@shop.example.com", FromName: "Example Shop", Subject: "An update on your order",
		Text: text, HTML: html, Domain: "shop.example.com"})
	fs = only(fs, KindDelivery)
	if len(fs) != 1 || len(fs[0].Parcels) != 1 || fs[0].Parcels[0].Carrier != "ups" || fs[0].Order != "4500123987" || fs[0].Status != StageInTransit {
		t.Fatalf("track button: %+v", fs)
	}
	// A numeric number in a redirect link is taken only when the email names its carrier.
	html2 := "<p>Order # 4500123988</p>" + longFiller + `<p>Shipped with Canada Post</p>
<a href="https://click.shop.example.com/r?tn=7023210039414605&amp;x=1">Track shipment</a>`
	fs = Detect(Input{Network: "gmail", TS: msgTime(), From: "orders@shop.example.com", FromName: "Example Shop", Subject: "Order update",
		Text: "Order # 4500123988\nShipped with Canada Post\nTrack shipment", HTML: html2, Domain: "shop.example.com"})
	fs = only(fs, KindDelivery)
	if len(fs) != 1 || len(fs[0].Parcels) != 1 || fs[0].Parcels[0].Carrier != "canadapost" {
		t.Fatalf("named carrier: %+v", fs)
	}
	fs = Detect(Input{Network: "gmail", TS: msgTime(), From: "news@shop.example.com", FromName: "Example Shop", Subject: "Weekly picks",
		Text: "New this week", HTML: `<a href="https://click.shop.example.com/r?tn=7023210039414605">Track your favourites</a>`, Domain: "shop.example.com"})
	if len(fs) != 0 {
		t.Fatalf("a newsletter with an unnamed number: %+v", fs)
	}
}

func TestAmazonStyleShipmentSection(t *testing.T) {
	// Amazon-style: no tracking number at all, the order number only in the "Track package" link,
	// and the shipment section well below the header.
	html := "<html><body>" + longFiller + `<table><tr><td>Shipment 1 of 2</td></tr><tr><td>Wool Socks</td></tr>
<tr><td><a href="https://www.amazon.ca/gp/your-account/ship-track?ie=UTF8&amp;orderId=702-1234567-7654322&amp;shipmentId=AbC12dEf3">Track package</a></td></tr></table></body></html>`
	fs := Detect(Input{Network: "gmail", TS: msgTime(), From: "shipment-tracking@amazon.ca", FromName: "Amazon.ca", Subject: "Your Amazon.ca order",
		Text: strings.Repeat("Discover our new arrivals.\n", 200) + "Shipment 1 of 2\nWool Socks\nTrack package", HTML: html, Domain: "amazon.ca"})
	if len(fs) != 1 || fs[0].Kind != KindOrder || fs[0].Order != "702-1234567-7654322" || fs[0].Store != "Amazon" || fs[0].Status != StageShipped {
		t.Fatalf("amazon shipment: %+v", fs)
	}
	if len(fs[0].Parcels) != 0 {
		t.Fatalf("the shipment ID is not a tracking number: %+v", fs[0].Parcels)
	}
}

// An Air Canada-style itinerary: each segment starts with its date, then the cities and codes, the
// times and terminals, and only then the flight number; the next segment's date follows it.
const headedItinerary = `Booking confirmation - 12 Oct 2026: Booking reference: QX7K2B

Booked on 12 Oct 2026

Departure • Sat 12 Dec 2026

Toronto
YYZ

London
LHR

18:30 06:40 +1 day

Toronto Pearson Terminal 1  London Heathrow Terminal 2

AC 856 • Operated by Air Canada

Aircraft: Boeing 787-9
Cabin: Economy

Return • Sun 20 Dec 2026

London
LHR

Toronto
YYZ

10:05 13:10

London Heathrow Terminal 2  Toronto Pearson Terminal 1

AC 857 • Operated by Air Canada

Aircraft: Boeing 787-9

Fare rules: tickets are valid until Sun 12 Dec 2027.`

func TestItineraryWithDateHeadedSegments(t *testing.T) {
	fs := Detect(Input{Network: "gmail", TS: time.Date(2026, 10, 12, 9, 0, 0, 0, toronto), From: "confirmation@aircanada.ca", FromName: "Air Canada",
		Subject: "Air Canada - Booking Confirmation", Text: headedItinerary, Domain: "aircanada.ca", Zone: toronto})
	if len(fs) != 2 {
		t.Fatalf("want two segments: %+v", fs)
	}
	out, back := fs[0], fs[1]
	if out.Number != "856" || out.Date != "2026-12-12" || out.From.Code != "YYZ" || out.To.Code != "LHR" || out.Depart.Local != "2026-12-12T18:30" {
		t.Fatalf("outbound: %+v", out.Details)
	}
	if out.Arrive.Local != "2026-12-13T06:40" {
		t.Fatalf("arrival the next day: %+v", out.Arrive)
	}
	if back.Number != "857" || back.Date != "2026-12-20" || back.From.Code != "LHR" || back.Depart.Local != "2026-12-20T10:05" {
		t.Fatalf("return: %+v", back.Details)
	}
}

func TestEuropeanDatesAndAgencies(t *testing.T) {
	fs := Detect(Input{Network: "gmail", TS: msgTime(), From: "noreply@austrian.com", FromName: "Austrian Airlines", Subject: "Your flight details",
		Text: "Booking code: ABC12D\n\n15.12.2026\nVienna (VIE) 07:10 - Toronto (YYZ) 10:45\nFlight OS 71\n", Domain: "austrian.com", Zone: toronto})
	if len(fs) != 1 || fs[0].Date != "2026-12-15" || fs[0].Airline != "OS" || fs[0].Depart.Local != "2026-12-15T07:10" {
		t.Fatalf("dd.mm.yyyy: %+v", fs)
	}
	if !Candidate("Your trip", "", "travel@expedia.com") {
		t.Fatal("agencies are read")
	}
	ag := Detect(Input{Network: "gmail", TS: msgTime(), From: "travel@expedia.com", FromName: "Expedia", Subject: "Your flight to Calgary is confirmed",
		Text: "Itinerary # 7312345678901\nWestJet 655\nFri, Dec 18\nToronto (YYZ) 7:00am - Calgary (YYC) 9:25am\nAirline confirmation: XYZ9AB", Domain: "expedia.com", Zone: toronto})
	if len(ag) != 1 || ag[0].Airline != "WS" || ag[0].Number != "655" || ag[0].Date != "2026-12-18" || ag[0].PNR != "XYZ9AB" || ag[0].To.Code != "YYC" {
		t.Fatalf("agency: %+v", ag)
	}
}

func TestMarkupWithoutTimesTakesTheTextsDate(t *testing.T) {
	html := `<div itemscope itemtype="http://schema.org/FlightReservation"><meta itemprop="reservationNumber" content="QX7K2B"/>
<div itemprop="reservationFor" itemscope itemtype="http://schema.org/Flight"><meta itemprop="flightNumber" content="856"/>
<div itemprop="airline" itemscope itemtype="http://schema.org/Airline"><meta itemprop="iataCode" content="AC"/></div>
<div itemprop="departureAirport" itemscope itemtype="http://schema.org/Airport"><meta itemprop="iataCode" content="YYZ"/></div>
<div itemprop="arrivalAirport" itemscope itemtype="http://schema.org/Airport"><meta itemprop="iataCode" content="LHR"/></div>
<meta itemprop="departureTime" content=""/><meta itemprop="boardingTime" content=""/></div></div>`
	fs := Detect(Input{Network: "gmail", TS: msgTime(), From: "info@book.example.com", FromName: "Example Travel", Subject: "Your trip",
		Text: "Your flight AC 856 on Sat 12 Dec 2026 departs at 18:30.", HTML: html, Domain: "book.example.com", Zone: toronto})
	if len(fs) != 1 || fs[0].Method != MethodMarkup || fs[0].Date != "2026-12-12" || fs[0].PNR != "QX7K2B" {
		t.Fatalf("markup with the text's date: %+v", fs)
	}
}

func TestCheckInNoticeWithoutDate(t *testing.T) {
	fs := Detect(Input{Network: "gmail", TS: msgTime(), From: "info@aircanada.ca", FromName: "Air Canada", Subject: "Check in for your trip to London",
		Text: "It's time to check in.\nYour flight AC856.\nCheck in now", Domain: "aircanada.ca"})
	if len(fs) != 1 || fs[0].Date != "" {
		t.Fatalf("check-in: %+v", fs)
	}
	if k := fs[0].Keys(); len(k) != 1 || k[0].String() != "fnum:AC856" || k[0].Strong() {
		t.Fatalf("a flight number alone only links: %v", k)
	}
}

func TestUpcomingDateOnlyFlightIsNotPast(t *testing.T) {
	d := Details{Kind: KindFlight, Airline: "AC", Number: "856", Date: "2026-12-12"}
	start, end := Window(&d)
	if start == 0 || end <= start {
		t.Fatalf("window of a date-only flight: %d %d", start, end)
	}
}

func TestCarRentalFromARentalCompany(t *testing.T) {
	vienna, _ := time.LoadLocation("Europe/Vienna")
	text := `Thanks for renting with Hertz, Alice.
Confirmation number: K12345678

Pick-up
Vienna Airport (VIE)
Sat 1 Aug 2026 at 10:00

Return
Vienna Airport (VIE)
Sat 15 Aug 2026 at 08:00

Car class: Compact (VW Golf or similar)`
	html := `<p>Your reservation</p><a href="https://www.hertz.com/rentacar/reservation/manage?conf=K12345678">Manage booking</a>`
	fs := Detect(Input{Network: "gmail", TS: time.Date(2026, 7, 2, 9, 0, 0, 0, toronto), From: "reservations@hertz.com", FromName: "Hertz",
		Subject: "Your Hertz reservation", Text: text, HTML: html, Domain: "hertz.com", Zone: toronto})
	var car *Finding
	for i := range fs {
		if fs[i].Kind == KindCar {
			car = &fs[i]
		}
	}
	if car == nil {
		t.Fatalf("no rental: %+v", fs)
	}
	if car.Company != "Hertz" || car.Confirmation != "K12345678" || car.From.Code != "VIE" || car.To.Code != "VIE" ||
		car.Start.Local != "2026-08-01T10:00" || car.End.Local != "2026-08-15T08:00" || !car.Start.ZoneKnown {
		t.Fatalf("rental: %+v", car.Details)
	}
	if got := time.UnixMilli(car.Start.TS).In(vienna).Format("15:04"); got != "10:00" {
		t.Fatalf("local at the airport: %s", got)
	}
	if car.Name != "Compact (VW Golf or similar)" || car.ManageURL == "" {
		t.Fatalf("class and link: %+v", car.Details)
	}
	c := BuildCard(1, &car.Details, toronto)
	want := map[string]string{"Confirmation": "K12345678", "Company": "Hertz", "Car class": "Compact (VW Golf or similar)",
		"Pick-up": "Sat 1 Aug 10:00 · Vienna Airport (VIE)", "Return": "Sat 15 Aug 08:00 · Vienna Airport (VIE)"}
	for _, r := range c.Rows {
		if w, ok := want[r.Label]; ok && r.Value != w {
			t.Errorf("%s: %q, want %q", r.Label, r.Value, w)
		}
		if r.Label == "Confirmation" && !r.Copy {
			t.Error("the confirmation number copies")
		}
	}
	if len(c.Links) != 1 || c.Links[0].Kind != "manage" {
		t.Fatalf("manage link: %+v", c.Links)
	}
}

func TestCarRentalMarkup(t *testing.T) {
	html := `<script type="application/ld+json">{"@context":"http://schema.org","@type":"RentalCarReservation","reservationNumber":"R-998877",
 "reservationFor":{"@type":"Car","name":"Economy","brand":{"@type":"Brand","name":"Example"},"rentalCompany":{"@type":"Organization","name":"Sixt"}},
 "pickupLocation":{"@type":"Place","name":"Toronto Pearson","iataCode":"YYZ"},"pickupTime":"2026-12-12T09:00:00",
 "dropoffLocation":{"@type":"Place","name":"Toronto Pearson","iataCode":"YYZ"},"dropoffTime":"2026-12-14T17:00:00"}</script>`
	fs := Detect(Input{Network: "gmail", TS: msgTime(), From: "noreply@book.example.com", HTML: html, Domain: "book.example.com", Zone: toronto})
	if len(fs) != 1 || fs[0].Kind != KindCar || fs[0].Company != "Sixt" || fs[0].Start.Local != "2026-12-12T09:00" || fs[0].From.Code != "YYZ" {
		t.Fatalf("markup rental: %+v", fs)
	}
}

func TestBriefPerKind(t *testing.T) {
	del := Details{Kind: KindDelivery, Status: StageInTransit, Store: "Amazon", Item: "Wool Socks", Parcels: []Parcel{{"ups", upsTest}},
		ExpectedTS: time.Date(2026, 12, 8, 0, 0, 0, 0, toronto).UnixMilli()}
	b := BuildCard(1, &del, toronto).Brief
	if b.Lead != "Amazon: Wool Socks" || b.Status != "In transit" || b.When != "ETA Tue 8 Dec" || b.Progress != 0.6 ||
		b.CopyValue != upsTest || b.TrackURL == "" || b.TrackLabel != "Track on UPS" {
		t.Fatalf("delivery: %+v", b)
	}
	fl := Details{Kind: KindFlight, Airline: "AC", Number: "856", Status: FlightOnTime, PNR: "QX7K2B",
		From: Place{Code: "YYZ", Gate: "D41"}, To: Place{Code: "LHR"}, Depart: Times{Local: "2026-12-11T09:40"}}
	b = BuildCard(2, &fl, toronto).Brief
	if b.Lead != "AC 856 YYZ→LHR" || b.When != "Fri 09:40" || b.Status != "On time" || b.Extra != "Gate D41" || b.CopyValue != "QX7K2B" || b.TrackURL != "" {
		t.Fatalf("flight: %+v", b)
	}
}

const uberReceipt = `Thanks for riding, Alice
Total CA$23.45

Trip ID: 4f2a9c1e-7b3d-4e8a

7:41 PM
100 Example Street, Toronto, ON
8:02 PM
Toronto Pearson International Airport (YYZ), Mississauga, ON

You rode with Sam
Vehicle: Toyota Prius`

func TestUberReceipt(t *testing.T) {
	fs := Detect(Input{Network: "gmail", TS: time.Date(2026, 12, 11, 20, 5, 0, 0, toronto), From: "noreply@uber.com", FromName: "Uber Receipts",
		Subject: "Your Friday evening trip with Uber", Text: uberReceipt, Domain: "uber.com", Zone: toronto,
		HTML: `<a href="https://riders.uber.com/trips/4f2a9c1e-7b3d-4e8a">View receipt</a>`})
	if len(fs) != 1 {
		t.Fatalf("findings: %+v", fs)
	}
	r := fs[0]
	if r.Kind != KindRide || r.Company != "Uber" || r.Status != StatusCompleted || r.Fare != "CA$23.45" || r.Driver != "Sam" || r.Name != "Toyota Prius" {
		t.Fatalf("ride: %+v", r.Details)
	}
	if r.Start.Local != "2026-12-11T19:41" || r.End.Local != "2026-12-11T20:02" || r.From.Name != "100 Example Street, Toronto, ON" || r.To.Code != "YYZ" {
		t.Fatalf("stops: %+v %+v %+v %+v", r.Start, r.End, r.From, r.To)
	}
	if r.Confirmation != "4f2a9c1e-7b3d-4e8a" || r.ManageURL == "" {
		t.Fatalf("trip id and receipt: %+v", r.Details)
	}
	if got := Title(&r.Details); got != "🚕 Uber · Fri 11 Dec 19:41 · 100 Example Street → Toronto Pearson" {
		t.Fatalf("title %q", got)
	}
	b := BuildCard(1, &r.Details, toronto).Brief
	if b.Lead != "Uber · 100 Example Street → Toronto Pearson" || b.When != "Fri 19:41" || b.Extra != "CA$23.45" {
		t.Fatalf("brief: %+v", b)
	}
}

func TestRidesFromTextsMarkupAndNotFood(t *testing.T) {
	sms := Detect(Input{Network: "gmessages", TS: time.Date(2026, 12, 11, 19, 35, 0, 0, toronto), From: "Lyft", FromName: "Lyft",
		Text: "Lyft: Your driver Alex is arriving in a white Toyota Camry.", Zone: toronto})
	if len(sms) != 1 || sms[0].Kind != KindRide || sms[0].Status != RideArriving || sms[0].Driver != "Alex" || sms[0].Start.Local != "2026-12-11T19:35" {
		t.Fatalf("arriving text: %+v", sms)
	}
	eats := Detect(Input{Network: "gmail", TS: msgTime(), From: "noreply@uber.com", Subject: "Your Uber Eats order", Text: "Thanks for your order. Receipt total CA$31.20", Domain: "uber.com"})
	for _, f := range eats {
		if f.Kind == KindRide {
			t.Fatalf("a food order is no ride: %+v", f)
		}
	}
	html := `<script type="application/ld+json">{"@context":"http://schema.org","@type":"TaxiReservation","reservationNumber":"TX-55",
 "provider":{"@type":"Organization","name":"Beck Taxi"},"pickupLocation":{"@type":"Place","name":"Hotel Example"},"pickupTime":"2026-12-12T05:30:00-05:00"}</script>`
	mk := Detect(Input{Network: "gmail", TS: msgTime(), From: "book@example.com", HTML: html, Domain: "example.com", Zone: toronto})
	if len(mk) != 1 || mk[0].Kind != KindRide || mk[0].Company != "Beck Taxi" || mk[0].Status != RideScheduled || mk[0].Start.Local != "2026-12-12T05:30" {
		t.Fatalf("taxi markup: %+v", mk)
	}
}

func TestRideKeysMeetWithinMinutes(t *testing.T) {
	keys := func(ts time.Time) map[string]bool {
		d := Details{Kind: KindRide, Company: "Uber", Start: Times{TS: ts.UnixMilli()}}
		out := map[string]bool{}
		for _, k := range KeysOf(&d) {
			out[k.String()] = true
		}
		return out
	}
	shared := func(a, b map[string]bool) bool {
		for k := range a {
			if b[k] {
				return true
			}
		}
		return false
	}
	base := time.Date(2026, 12, 11, 19, 0, 0, 0, time.UTC)
	for _, pair := range [][2]int{{12, 20}, {29, 31}, {44, 46}, {1, 14}} {
		if !shared(keys(base.Add(time.Duration(pair[0])*time.Minute)), keys(base.Add(time.Duration(pair[1])*time.Minute))) {
			t.Errorf("%d and %d minutes should meet", pair[0], pair[1])
		}
	}
	if shared(keys(base), keys(base.Add(2*time.Hour))) {
		t.Error("two hours apart are two rides")
	}
}

func TestFlightBriefForTheChip(t *testing.T) {
	f1 := Finding{}
	f1.Kind, f1.Airline, f1.Number, f1.Status = KindFlight, "AC", "856", FlightScheduled
	f1.From = Place{Code: "YYZ", Gate: "D41"}
	f1.Depart = Times{Local: "2026-12-11T09:40", TS: 1}
	f1.Arrive = Times{Local: "2026-12-11T21:40", TS: 2}
	f2 := f1
	f2.From = Place{Code: "YYZ", Gate: "C32"}
	d := Fold([]Evidence{{TS: 1, Finding: f1}, {TS: 2, Finding: f2}})
	b := BuildCard(1, &d, toronto).Brief
	if !b.GateChanged || b.Extra != "Gate C32" || b.DepartTS != 1 || b.ArriveTS != 2 || b.CheckinHours != 24 {
		t.Fatalf("flight brief: %+v", b)
	}
}

func TestCandidate(t *testing.T) {
	if !Candidate("Your order has shipped", "", "a@example.com") || !Candidate("Hi", "", "x@amazon.ca") {
		t.Error("candidates")
	}
	if Candidate("Lunch tomorrow?", "See you at noon", "bob@example.com") {
		t.Error("not a candidate")
	}
}

func TestNoFindingInOrdinaryMail(t *testing.T) {
	fs := Detect(Input{Network: "gmail", TS: msgTime(), From: "bob@example.com", FromName: "Bob", Subject: "Dinner",
		Text: "Call me at 613 555 0123, my flight back is next week.", Domain: "example.com"})
	if len(fs) != 0 {
		t.Fatalf("noise: %+v", fs)
	}
	if strings.Contains(fmt.Sprint(fs), "613") {
		t.Fatal("noise")
	}
}
