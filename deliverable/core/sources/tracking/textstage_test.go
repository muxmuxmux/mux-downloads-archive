package tracking

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	trk "most/core/tracking"
)

// Texts that state a delivery stage without a tracking number (tracking.md "Texts"). Everything is
// fictional: example.com shops, 555-01xx numbers and test tracking numbers.

const (
	upsNum2  = "1Z999AA10123456795"
	tollFree = "+18885550100"
	// shopLink is a shop's tracking page with the order number in its path.
	shopLink = "https://shipmenttracking.example.com/ca/odn/1180012345?l=en&fid=12345678901234"
)

// shopShipped stores the shop's authenticated shipping email for order 1180012345.
func shopShipped(f *fixture, at time.Time, numbers ...string) {
	body := "Your order has shipped!\nOrder number: 1180012345\nArriving tomorrow\n"
	for _, n := range numbers {
		body += "UPS tracking number: " + n + "\n"
	}
	f.email(at, "orders@shop.example.com", "Example Shop", "Your order has shipped", body, "", dmarc("shop.example.com"))
}

// lastConv is the conversation of the fixture's newest text.
func (f *fixture) lastConv() int64 {
	var id int64
	if err := f.st.DB.QueryRow(`SELECT conversation_id FROM most_item ORDER BY id DESC LIMIT 1`).Scan(&id); err != nil {
		f.t.Fatal(err)
	}
	return id
}

func (f *fixture) folded(conv int64) bool {
	var n int
	_ = f.st.DB.QueryRow(`SELECT COUNT(*) FROM most_tracking_folded WHERE conversation_id = ?`, conv).Scan(&n)
	return n == 1
}

func (f *fixture) sources(id int64) (all, authed int) {
	_ = f.st.DB.QueryRow(`SELECT COUNT(*), COALESCE(SUM(authenticated), 0) FROM most_tracking_source WHERE tracking_id = ?`, id).Scan(&all, &authed)
	return
}

func TestTollFreeAndCarrierSenders(t *testing.T) {
	if !trk.SMSSenderTrusted("+1 888 555 0100", "") || !trk.SMSSenderTrusted("Example Shop", tollFree) || !trk.SMSSenderTrusted(tollFree, tollFree) {
		t.Fatal("a toll-free sender is a business sender")
	}
	if trk.SMSSenderTrusted("+16135550101", "+16135550101") || trk.SMSSenderTrusted("Bob", "+18895550101") {
		t.Fatal("another phone number is not")
	}
	if trk.SMSCarrier("69877") != "ups" || trk.SMSCarrier("12345") != "" {
		t.Fatal("UPS's short code names UPS")
	}
}

// The shop's toll-free text with its order number in the link and no tracking number joins the
// order's one parcel, moves it to Out for delivery, and is folded out of the hub.
func TestShopTextWithOrderLinkJoinsItsParcel(t *testing.T) {
	f := newFixture(t)
	f.live()
	shopShipped(f, f.now, upsNum)
	f.scan()
	f.text(f.now.Add(25*time.Hour), tollFree, tollFree, "Today's the day! Your shipment is out for delivery with UPS. "+shopLink)
	conv := f.lastConv()
	f.scan()
	got := f.all()
	if len(got) != 1 || got[0].status != trk.StageOutForDelivery {
		t.Fatalf("parcel: %+v", got)
	}
	if all, authed := f.sources(got[0].id); all != 2 || authed != 2 {
		t.Fatalf("sources: %d, authenticated %d", all, authed)
	}
	if !f.folded(conv) {
		t.Fatal("the text chat folds into the delivery")
	}
	if len(f.orders()) != 1 {
		t.Fatalf("orders: %+v", f.orders())
	}
}

// An order shipped in two parcels both on their way: the text cannot say which, so it stays.
func TestShopTextForAnOrderOfTwoParcelsStays(t *testing.T) {
	f := newFixture(t)
	f.live()
	shopShipped(f, f.now, upsNum)
	shopShipped(f, f.now.Add(time.Hour), upsNum2)
	f.scan()
	parcels := f.all()
	if len(parcels) != 2 {
		t.Fatalf("two parcels: %+v", parcels)
	}
	f.text(f.now.Add(25*time.Hour), tollFree, tollFree, "Today's the day! Your shipment is out for delivery with UPS. "+shopLink)
	conv := f.lastConv()
	f.scan()
	for _, p := range f.all() {
		if p.status != trk.StageShipped {
			t.Fatalf("a parcel moved: %+v", p)
		}
		if all, _ := f.sources(p.id); all != 1 {
			t.Fatalf("the text was linked: %+v", p)
		}
	}
	if f.folded(conv) {
		t.Fatal("the text stays in the hub")
	}
}

// UPS's short code without a number: the one UPS delivery expected that day takes it; two such
// deliveries, or one expected another day, take nothing.
func TestCarrierTextWithoutNumberJoinsTheDaysOnlyDelivery(t *testing.T) {
	ups := func(f *fixture, at time.Time) {
		f.text(at, "69877", "", "UPS: Your package is out for delivery today. Track: https://www.ups.com/WebTracking?loc=en_US")
	}
	t.Run("one", func(t *testing.T) {
		f := newFixture(t)
		f.live()
		amazonShipped(f, f.now, pass) // "Arriving Thursday": 3 Dec
		f.scan()
		ups(f, time.Date(2026, 12, 3, 8, 0, 0, 0, toronto))
		f.scan()
		if got := f.all(); len(got) != 1 || got[0].status != trk.StageOutForDelivery {
			t.Fatalf("parcel: %+v", got)
		}
	})
	t.Run("another day", func(t *testing.T) {
		f := newFixture(t)
		f.live()
		amazonShipped(f, f.now, pass)
		f.scan()
		ups(f, time.Date(2026, 12, 2, 8, 0, 0, 0, toronto))
		f.scan()
		if got := f.all(); len(got) != 1 || got[0].status != trk.StageShipped {
			t.Fatalf("parcel: %+v", got)
		}
	})
	t.Run("two", func(t *testing.T) {
		f := newFixture(t)
		f.live()
		amazonShipped(f, f.now, pass)
		f.email(f.now, "orders@shop.example.com", "Example Shop", "Your order has shipped",
			"Order number: 55501\nUPS tracking number: "+upsNum2+"\nArriving Thursday", "", dmarc("shop.example.com"))
		f.scan()
		ups(f, time.Date(2026, 12, 3, 8, 0, 0, 0, toronto))
		f.scan()
		for _, p := range f.all() {
			if p.status != trk.StageShipped {
				t.Fatalf("a parcel moved: %+v", p)
			}
		}
	})
}

// From a regular phone number the text is not authenticated: by its link token it is linked as
// Not verified and moves nothing; by carrier and day alone it links nothing.
func TestUnverifiedTextWithoutNumber(t *testing.T) {
	f := newFixture(t)
	f.live()
	shopShipped(f, f.now, upsNum)
	f.scan()
	f.text(f.now.Add(25*time.Hour), "+16135550101", "+16135550101", "Your shipment is out for delivery with UPS. "+shopLink)
	f.text(f.now.Add(25*time.Hour), "+16135550102", "+16135550102", "Your UPS package is out for delivery today.")
	f.scan()
	got := f.all()
	if len(got) != 1 || got[0].status != trk.StageShipped {
		t.Fatalf("parcel: %+v", got)
	}
	if all, authed := f.sources(got[0].id); all != 2 || authed != 1 {
		t.Fatalf("sources: %d, authenticated %d", all, authed)
	}
}

// A toll-free text linked before toll-free senders counted is authenticated on the re-read: the
// card moves, its item loses "Not verified", and the text chat folds.
func TestReReadAuthenticatesAnEarlierTollFreeText(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.live()
	shopShipped(f, f.now, upsNum)
	f.scan()
	f.text(f.now.Add(25*time.Hour), tollFree, tollFree, "Today's the day! Your shipment is out for delivery with UPS. "+shopLink+"&tn="+upsNum)
	conv := f.lastConv()
	f.scan()
	got := f.all()
	// As an earlier version stored it.
	if _, err := f.st.DB.Exec(`UPDATE most_tracking_source SET authenticated = 0 WHERE item_native_id LIKE '$sms%'`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.DB.Exec(`UPDATE most_item SET payload = json_set(payload, '$.authenticated', json('false')) WHERE kind = 'tracking' AND native_id LIKE '%$sms%'`); err != nil {
		t.Fatal(err)
	}
	_ = f.e.RescanStored(ctx)
	if _, err := f.e.Backfill(ctx); err != nil {
		t.Fatal(err)
	}
	if all, authed := f.sources(got[0].id); all != 2 || authed != 2 {
		t.Fatalf("sources: %d, authenticated %d", all, authed)
	}
	if got = f.all(); got[0].status != trk.StageOutForDelivery || !f.folded(conv) {
		t.Fatalf("parcel %+v, folded %v", got[0], f.folded(conv))
	}
	for _, it := range f.items(got[0].conv) {
		var p map[string]any
		_ = json.Unmarshal(it.Payload, &p)
		if p["authenticated"] != true {
			t.Fatalf("item still Not verified: %v", p)
		}
	}
}
