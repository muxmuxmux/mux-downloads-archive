package tracking

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"

	"most/core/sources/gmail"
	"most/core/store"
	trk "most/core/tracking"
)

// Everything here is made up: example.com shops, fictional people, test numbers and fake codes.

const upsNum = "1Z999AA10123456784"

var toronto, _ = time.LoadLocation("America/Toronto")

func openStore(t *testing.T) *store.Store {
	t.Helper()
	db, err := sql.Open("sqlite3", "file:"+filepath.Join(t.TempDir(), "most.db")+"?_foreign_keys=on&_txlock=immediate&_busy_timeout=5000")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	s := store.New(db)
	if err = s.Upgrade(context.Background()); err != nil {
		t.Fatal(err)
	}
	return s
}

type recSink struct {
	mu     sync.Mutex
	items  []*store.Item
	notify []bool
}

func (r *recSink) ItemAdded(_ context.Context, it *store.Item, notify bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.items = append(r.items, it)
	r.notify = append(r.notify, notify)
}
func (r *recSink) ConversationChanged(context.Context, int64) {}

func (r *recSink) notified() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, v := range r.notify {
		if v {
			n++
		}
	}
	return n
}

type memSecrets map[string]string

func (m memSecrets) Get(k string) (string, error) { return m[k], nil }
func (m memSecrets) Put(k, v string) error        { m[k] = v; return nil }
func (m memSecrets) Delete(k string) error        { delete(m, k); return nil }

// fixture is a store with a Gmail account and a Google Messages account, and a clock.
type fixture struct {
	t       *testing.T
	st      *store.Store
	sink    *recSink
	e       *Engine
	blobs   map[string][]byte
	secrets memSecrets
	now     time.Time
	n       int
	// stored overrides the next email's stored text.
	stored string
	// logos are the store logos by domain, for the chat-picture fallback.
	logos map[string]string
	// inline are the next HTML email's embedded images, by Content-ID.
	inline map[string][]byte
	// altPlain is the next HTML email's text/plain alternative, as the shop sent it.
	altPlain string
}

func newFixture(t *testing.T) *fixture {
	f := &fixture{t: t, st: openStore(t), sink: &recSink{}, blobs: map[string][]byte{}, secrets: memSecrets{},
		now: time.Date(2026, 12, 1, 9, 0, 0, 0, toronto)}
	ctx := context.Background()
	for _, a := range []*store.Account{
		{ID: "gmail:alice@example.com", Kind: "email", Network: "gmail", LoginID: "alice@example.com"},
		{ID: "gmessages:1", Kind: "chat", Network: "gmessages", LoginID: "1"},
	} {
		if err := f.st.UpsertAccount(ctx, a); err != nil {
			t.Fatal(err)
		}
	}
	f.e = New(Options{Store: f.st, Sink: f.sink, Secrets: f.secrets, Now: func() time.Time { return f.now },
		Loc: func() *time.Location { return toronto },
		Blobs: func(ref string) ([]byte, error) {
			if b, ok := f.blobs[ref]; ok {
				return b, nil
			}
			return nil, fmt.Errorf("no blob")
		},
		PutBlob: func(data []byte) (string, error) {
			uri := fmt.Sprintf("mxc://test/%x", sha256.Sum256(data)) // content-addressed, as the blob store is
			f.blobs[uri] = data
			return uri, nil
		},
		ReadBlob: func(uri string) ([]byte, error) {
			if b, ok := f.blobs[uri]; ok {
				return b, nil
			}
			return nil, fmt.Errorf("no blob")
		},
		Logo: func(_ context.Context, domain string) string { return f.logos[domain] }})
	f.logos = map[string]string{}
	return f
}

// email stores an email with its raw MIME. auth is the topmost Authentication-Results value.
func (f *fixture) email(at time.Time, from, name, subject, text, html, auth string) {
	f.t.Helper()
	ctx := context.Background()
	f.n++
	id := fmt.Sprintf("<m%d@example.com>", f.n)
	var raw strings.Builder
	if auth != "" {
		raw.WriteString("Authentication-Results: " + auth + "\r\n")
	}
	// A forged header lower down never counts.
	raw.WriteString("Authentication-Results: mx.google.com; dmarc=pass header.from=" + strings.SplitN(from, "@", 2)[1] + "\r\n")
	raw.WriteString("From: " + name + " <" + from + ">\r\nTo: alice@example.com\r\nSubject: " + subject + "\r\nMessage-ID: " + id +
		"\r\nDate: " + at.Format(time.RFC1123Z) + "\r\nMIME-Version: 1.0\r\n")
	if html != "" && f.altPlain != "" {
		raw.WriteString("Content-Type: multipart/alternative; boundary=\"a1\"\r\n\r\n--a1\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n" +
			f.altPlain + "\r\n--a1\r\nContent-Type: text/html; charset=utf-8\r\n\r\n" + html + "\r\n--a1--\r\n")
		f.altPlain = ""
	} else if html != "" && len(f.inline) > 0 {
		raw.WriteString("Content-Type: multipart/related; boundary=\"b1\"\r\n\r\n--b1\r\nContent-Type: text/html; charset=utf-8\r\n\r\n" + html + "\r\n")
		for cid, data := range f.inline {
			raw.WriteString("--b1\r\nContent-Type: image/png\r\nContent-Transfer-Encoding: base64\r\nContent-ID: <" + cid + ">\r\n\r\n" +
				base64.StdEncoding.EncodeToString(data) + "\r\n")
		}
		raw.WriteString("--b1--\r\n")
		f.inline = nil
	} else if html != "" {
		raw.WriteString("Content-Type: text/html; charset=utf-8\r\n\r\n" + html)
	} else {
		raw.WriteString("Content-Type: text/plain; charset=utf-8\r\n\r\n" + text)
	}
	parsed, err := gmail.Parse([]byte(raw.String()))
	if err != nil {
		f.t.Fatal(err)
	}
	if text == "" {
		text, _ = gmail.Strip(parsed.PlainText, parsed.HTML)
	}
	p := gmail.Payload{MessageID: id, Subject: subject, From: gmail.Address{Name: name, Addr: from}, Text: text, HasHTML: html != ""}
	if f.stored != "" {
		// The stored text, as stripping a signature or quoted history left it.
		p.Text, f.stored = f.stored, ""
	}
	payload, _ := json.Marshal(p)
	ref := fmt.Sprintf("blob%d", f.n)
	f.blobs[ref] = []byte(raw.String())
	convID, _, err := f.st.EnsureConversation(ctx, fmt.Sprintf("gmail:thread%d", f.n), "gmail:alice@example.com", "email_thread")
	if err != nil {
		f.t.Fatal(err)
	}
	if _, err = f.st.InsertItem(ctx, &store.Item{AccountID: "gmail:alice@example.com", ConversationID: convID, Kind: "email", NativeID: id,
		TS: at.UnixMilli(), Summary: subject, Payload: payload, BlobRef: ref}, false); err != nil {
		f.t.Fatal(err)
	}
}

// text stores a 1:1 text from a sender (a short code, a name, or a phone number with phone set).
func (f *fixture) text(at time.Time, sender, phone, body string) {
	f.t.Helper()
	ctx := context.Background()
	f.n++
	ident, _, err := f.st.EnsureIdentity(ctx, "gmessages", fmt.Sprintf("%d", 100+f.n), "")
	if err != nil {
		f.t.Fatal(err)
	}
	_ = f.st.SetIdentityName(ctx, ident, sender)
	if phone != "" {
		_ = f.st.AddIdentityKey(ctx, ident, "phone", phone)
	}
	convID, _, err := f.st.EnsureConversation(ctx, fmt.Sprintf("!sms%d", f.n), "gmessages:1", "dm")
	if err != nil {
		f.t.Fatal(err)
	}
	payload, _ := json.Marshal(map[string]string{"msgtype": "m.text", "body": body})
	if _, err = f.st.InsertItem(ctx, &store.Item{AccountID: "gmessages:1", ConversationID: convID, Kind: "message", NativeID: fmt.Sprintf("$sms%d", f.n),
		TS: at.UnixMilli(), Summary: body, Payload: payload, SenderIdentityID: &ident}, false); err != nil {
		f.t.Fatal(err)
	}
}

const pass = "mx.google.com; dkim=pass header.i=@amazon.ca; spf=pass smtp.mailfrom=amazon.ca; dmarc=pass (p=QUARANTINE) header.from=amazon.ca"

func amazonShipped(f *fixture, at time.Time, auth string) {
	f.email(at, "shipment-tracking@amazon.ca", "Amazon.ca", `Shipped: "Wool Socks" and 1 more item`,
		"Your package is on the way.\nOrder # 702-1234567-7654321\nCarrier: UPS\nTracking number: "+upsNum+"\nArriving Thursday", "", auth)
}

type tracked struct {
	id       int64
	conv     int64
	kind     string
	status   string
	title    string
	archived bool
}

// all lists the tracked items but orders, which shopping tests read with orders.
func (f *fixture) all() []tracked { return f.query(`t.kind <> 'order'`) }

func (f *fixture) orders() []tracked { return f.query(`t.kind = 'order'`) }

func (f *fixture) query(where string) []tracked {
	rows, err := f.st.DB.Query(`SELECT t.id, t.conversation_id, t.kind, t.status, c.title, c.archived FROM most_tracking t JOIN most_conversation c ON c.id = t.conversation_id WHERE ` + where + ` ORDER BY t.id`)
	if err != nil {
		f.t.Fatal(err)
	}
	defer rows.Close()
	var out []tracked
	for rows.Next() {
		var r tracked
		if err := rows.Scan(&r.id, &r.conv, &r.kind, &r.status, &r.title, &r.archived); err != nil {
			f.t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

func (f *fixture) items(conv int64) []*store.Item {
	its, err := f.st.ListItems(context.Background(), conv, 0, 100)
	if err != nil {
		f.t.Fatal(err)
	}
	return its
}

// live runs the backfill on an empty store, so later items are read as they arrive.
func (f *fixture) live() {
	f.t.Helper()
	if _, err := f.e.Backfill(context.Background()); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) scan() {
	f.t.Helper()
	if _, err := f.e.ScanNew(context.Background()); err != nil {
		f.t.Fatal(err)
	}
}

func TestAuthenticatedEmailCreatesAndPhishingDoesNot(t *testing.T) {
	f := newFixture(t)
	f.live()
	// DMARC fails: nothing, although a lower forged header says pass.
	amazonShipped(f, f.now, "mx.google.com; dmarc=fail (p=REJECT) header.from=amazon.ca")
	// Another server's header on top is not Gmail's.
	f.email(f.now, "orders@shop.example.com", "Example Shop", "Your order has shipped", "Tracking number: "+upsNum+" via UPS", "",
		"mx.example.net; dmarc=pass header.from=shop.example.com")
	// A pass for a different domain than the From address.
	f.email(f.now, "orders@shop.example.com", "Example Shop", "Your order has shipped", "Tracking number: "+upsNum+" via UPS", "",
		"mx.google.com; dmarc=pass header.from=other.example.net")
	f.scan()
	if got := f.all(); len(got) != 0 {
		t.Fatalf("unauthenticated mail created chats: %+v", got)
	}
	amazonShipped(f, f.now.Add(time.Minute), pass)
	f.scan()
	got := f.all()
	if len(got) != 1 || got[0].status != trk.StageShipped || got[0].title != "📦 Amazon: Wool Socks" {
		t.Fatalf("chats: %+v", got)
	}
	// An unauthenticated email about the same parcel is linked, marked, and changes nothing.
	f.email(f.now.Add(2*time.Hour), "alerts@fake.example.org", "UPS", "Delivered", "Your package "+upsNum+" was delivered. UPS tracking.", "",
		"mx.google.com; dmarc=none header.from=fake.example.org")
	f.scan()
	got = f.all()
	if got[0].status != trk.StageShipped {
		t.Fatalf("an unverified email moved the card: %+v", got[0])
	}
	its := f.items(got[0].conv)
	if len(its) != 2 {
		t.Fatalf("items: %d", len(its))
	}
	var p map[string]any
	_ = json.Unmarshal(its[1].Payload, &p)
	if p["authenticated"] != false || p["source"] != "email" {
		t.Fatalf("unverified item payload: %v", p)
	}
	if f.sink.notified() != 0 {
		t.Fatalf("shipped and unverified updates must not notify")
	}
}

func TestEmailAndTextMergeIntoOneChat(t *testing.T) {
	f := newFixture(t)
	f.live()
	amazonShipped(f, f.now, pass)
	f.scan()
	// The carrier's text, from a short code, has only the tracking number.
	f.text(f.now.Add(26*time.Hour), "69877", "", "UPS: Your package "+upsNum+" is out for delivery today.")
	f.scan()
	got := f.all()
	if len(got) != 1 || got[0].status != trk.StageOutForDelivery {
		t.Fatalf("chats: %+v", got)
	}
	if f.sink.notified() != 1 {
		t.Fatalf("out for delivery notifies once, got %d", f.sink.notified())
	}
	// A text from a regular phone number is linked but never moves the card.
	f.text(f.now.Add(27*time.Hour), "Bob", "+16135550102", "UPS says "+upsNum+" was delivered, tracking shows it")
	f.scan()
	if got = f.all(); got[0].status != trk.StageOutForDelivery || len(f.items(got[0].conv)) != 3 {
		t.Fatalf("after an unverified text: %+v", got)
	}
	card, err := f.e.Card(context.Background(), got[0].conv)
	if err != nil || card.Stage != 3 || card.Links[0].URL != trk.TrackURL("ups", upsNum) {
		t.Fatalf("card: %+v %v", card, err)
	}
}

// TestOldMailArrivingLateIsSilent: mail the lookback stores after the backfill is read at once, but
// an old "out for delivery" does not notify, and the lookback state resets with Scan again.
func TestOldMailArrivingLateIsSilent(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.live()
	f.email(f.now.Add(-3*24*time.Hour), "mcinfo@ups.com", "UPS", "Out for delivery", "Tracking Number: "+upsNum+"\nYour package is out for delivery", "",
		"mx.google.com; dmarc=pass header.from=ups.com")
	f.scan()
	if got := f.all(); len(got) != 1 || got[0].status != trk.StageOutForDelivery {
		t.Fatalf("chats: %+v", got)
	}
	if f.sink.notified() != 0 {
		t.Fatal("old news must not notify")
	}
	accts := []string{"gmail:alice@example.com"}
	if p := f.e.LookbackPending(ctx, accts); len(p) != 1 {
		t.Fatalf("pending: %v", p)
	}
	f.e.LookbackDone(ctx, accts[0], 12, 5)
	if p := f.e.LookbackPending(ctx, accts); len(p) != 0 {
		t.Fatalf("done: %v", p)
	}
	if r := f.e.LastBackfill(ctx); r.LookbackMatched != 12 || r.LookbackStored != 5 {
		t.Fatalf("result: %+v", r)
	}
	_ = f.e.Rescan(ctx)
	if p := f.e.LookbackPending(ctx, accts); len(p) != 1 {
		t.Fatalf("Scan again runs the lookback again: %v", p)
	}
}

const upsOther = "1Z999AA10123456791"

var upsAuth = "mx.google.com; dmarc=pass header.from=ups.com"
var shopAuth = "mx.google.com; dmarc=pass header.from=coffee.example.com"

func TestShopAndCarrierWithTheSameNumberAreOneDelivery(t *testing.T) {
	f := newFixture(t)
	f.live()
	// The shop's notice names the number only below what stripping took for a signature.
	f.stored = "Your order is on its way!\nOrder #10452"
	f.email(f.now, "orders@coffee.example.com", "Example Coffee", "Your order is on its way",
		"Your order is on its way!\nOrder #10452\n\n--\nUPS tracking: 1Z 999 AA1 01 2345 6784\nExample Coffee", "", shopAuth)
	f.scan()
	f.email(f.now.Add(20*time.Hour), "mcinfo@ups.com", "UPS", "UPS Update: Delivered", "Tracking Number: "+upsNum+"\nYour package was delivered.", "", upsAuth)
	f.scan()
	got := f.all()
	if len(got) != 1 || got[0].status != trk.StageDelivered || len(f.items(got[0].conv)) != 2 {
		t.Fatalf("one delivery: %+v", got)
	}
}

func TestCarrierReferenceIsTheShopsOrderNumber(t *testing.T) {
	f := newFixture(t)
	f.live()
	f.email(f.now, "orders@coffee.example.com", "Example Coffee", "Your order has shipped", "Your order has shipped.\nOrder number: 10452-B", "", shopAuth)
	f.scan()
	f.email(f.now.Add(10*time.Hour), "mcinfo@ups.com", "UPS", "UPS Update: Package Scheduled for Delivery",
		"Tracking Number: "+upsNum+"\nReference Number(s): 10452B\nYour package is out for delivery.", "", upsAuth)
	f.scan()
	got := f.all()
	if len(got) != 1 || got[0].status != trk.StageOutForDelivery {
		t.Fatalf("merged by reference: %+v", got)
	}
}

func TestDifferentTrackingNumbersStayApart(t *testing.T) {
	f := newFixture(t)
	f.live()
	f.email(f.now, "orders@coffee.example.com", "Example Coffee", "Your order has shipped",
		"Your order has shipped.\nOrder number: 10452\nUPS tracking number: "+upsOther, "", shopAuth)
	f.scan()
	// Same reference, but another known number: another parcel.
	f.email(f.now.Add(10*time.Hour), "mcinfo@ups.com", "UPS", "UPS Update: Delivered",
		"Tracking Number: "+upsNum+"\nReference Number: 10452\nShipper: Example Coffee\nYour package was delivered.", "", upsAuth)
	f.scan()
	if got := f.all(); len(got) != 2 {
		t.Fatalf("conflicting numbers merged: %+v", got)
	}
}

func TestWeakSignalsGroupAndSplitUndoes(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.live()
	f.email(f.now, "orders@coffee.example.com", "Example Coffee", "Your order has shipped",
		"Your order has shipped.\nOrder number: 10452\nArriving Thursday", "", shopAuth)
	f.scan()
	// The carrier's own notice: no order number, but the shipper, two days later, the same day.
	f.email(f.now.Add(48*time.Hour), "mcinfo@ups.com", "UPS", "UPS Update: Package Scheduled for Delivery",
		"Tracking Number: "+upsNum+"\nShipper: EXAMPLE COFFEE CO\nEstimated delivery: Thursday\nYour package is out for delivery.", "", upsAuth)
	f.scan()
	// The carrier's parcel is the shop order's, grouped automatically.
	got, orders := f.all(), f.orders()
	if len(got) != 1 || got[0].status != trk.StageOutForDelivery || len(orders) != 1 {
		t.Fatalf("grouped by weak signals: %+v %+v", got, orders)
	}
	card, _ := f.e.Card(ctx, got[0].conv)
	oc, _ := f.e.Card(ctx, orders[0].conv)
	if !card.GroupedAutomatically || card.OrderConversationID != orders[0].conv || len(oc.Legs) != 1 || !oc.GroupedAutomatically {
		t.Fatalf("marked grouped automatically: %+v / %+v", card, oc.Legs)
	}
	if err := f.e.SplitAuto(ctx, got[0].conv); err != nil {
		t.Fatal(err)
	}
	if oc, _ = f.e.Card(ctx, orders[0].conv); len(oc.Legs) != 0 {
		t.Fatalf("after split the order has no parcel: %+v", oc.Legs)
	}
	if card, _ = f.e.Card(ctx, got[0].conv); card.GroupedAutomatically || card.OrderConversationID != 0 {
		t.Fatal("no longer grouped")
	}
	// A later carrier notice does not group it again.
	f.email(f.now.Add(50*time.Hour), "mcinfo@ups.com", "UPS", "UPS Update: Delivered",
		"Tracking Number: "+upsNum+"\nShipper: EXAMPLE COFFEE CO\nYour package was delivered.", "", upsAuth)
	f.scan()
	if oc, _ = f.e.Card(ctx, orders[0].conv); len(oc.Legs) != 0 {
		t.Fatalf("stays split: %+v", oc.Legs)
	}
}

func TestWeakSignalsAloneDoNotGroup(t *testing.T) {
	f := newFixture(t)
	f.live()
	f.email(f.now, "orders@coffee.example.com", "Example Coffee", "Your order has shipped", "Your order has shipped.\nOrder number: 10452", "", shopAuth)
	f.scan()
	// Another shipper, or too late: two deliveries.
	f.email(f.now.Add(48*time.Hour), "mcinfo@ups.com", "UPS", "UPS Update", "Tracking Number: "+upsNum+"\nShipper: Other Store\nIn transit", "", upsAuth)
	f.email(f.now.Add(9*24*time.Hour), "mcinfo@ups.com", "UPS", "UPS Update", "Tracking Number: "+upsOther+"\nShipper: Example Coffee\nIn transit", "", upsAuth)
	f.scan()
	oc, _ := f.e.Card(context.Background(), f.orders()[0].conv)
	if got := f.all(); len(got) != 2 || len(oc.Legs) != 0 {
		t.Fatalf("weak signals alone: %+v %+v", got, oc.Legs)
	}
}

func TestSourcesFoldIntoTheDeliveryInTheHub(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.live()
	amazonShipped(f, f.now, pass)
	f.email(f.now, "bob@example.com", "Bob", "Lunch?", "Noon at the usual place", "", "mx.google.com; dmarc=pass header.from=example.com")
	f.scan()
	threads, err := f.st.ListThreads(ctx, store.HubFilter{})
	if err != nil {
		t.Fatal(err)
	}
	titles := map[string]bool{}
	for _, th := range threads {
		titles[th.Title] = true
	}
	if !titles["📦 Amazon: Wool Socks"] || !titles["🛍️ Amazon: Wool Socks"] || len(threads) != 3 {
		t.Fatalf("the hub shows the delivery in place of its email: %v", titles)
	}
	// The email stays searchable and in its own thread.
	if hits, _ := f.st.Search(ctx, "Wool", 10); len(hits) == 0 {
		t.Fatal("still searchable")
	}
	on := true
	if err = f.e.Set(ctx, Change{ShowTrackedSeparately: &on}); err != nil {
		t.Fatal(err)
	}
	if threads, _ = f.st.ListThreads(ctx, store.HubFilter{}); len(threads) != 4 {
		t.Fatalf("shown separately on request: %d", len(threads))
	}
}

func TestARidesConfirmationTextAndReceiptAreOneRide(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.live()
	lyft := "mx.google.com; dmarc=pass header.from=lyftmail.com"
	f.email(f.now, "no-reply@lyftmail.com", "Lyft", "Your ride is scheduled",
		"Your ride is scheduled for Fri 11 Dec 2026 at 7:30 PM.\nPickup: 100 Example Street\nDropoff: Toronto Pearson (YYZ)", "", lyft)
	f.scan()
	if due := f.e.NextReminderDue(ctx); due != 0 {
		t.Fatal("the ride reminder is off by default")
	}
	on := true
	_ = f.e.Set(ctx, Change{RideReminder: &on})
	if due := f.e.NextReminderDue(ctx); due != time.Date(2026, 12, 11, 19, 15, 0, 0, toronto).UnixMilli() {
		t.Fatalf("ride reminder at %v", time.UnixMilli(due))
	}
	f.text(time.Date(2026, 12, 11, 19, 33, 0, 0, toronto), "Lyft", "", "Lyft: Your driver Alex is arriving in a white Toyota Camry.")
	f.email(time.Date(2026, 12, 11, 20, 10, 0, 0, toronto), "no-reply@lyftmail.com", "Lyft", "Your ride with Alex on December 11",
		"Thanks for riding with Lyft!\nTotal $41.80\n\n7:34 PM\n100 Example Street\n8:01 PM\nToronto Pearson (YYZ)", "", lyft)
	f.scan()
	got := f.all()
	if len(got) != 1 || got[0].kind != trk.KindRide {
		t.Fatalf("one ride: %+v", got)
	}
	card, _ := f.e.Card(ctx, got[0].conv)
	if card.Brief.Extra != "$41.80" || len(f.items(got[0].conv)) != 3 {
		t.Fatalf("card: %+v", card.Brief)
	}
	// Once its time has passed, the ride is completed and archived.
	f.now = time.Date(2026, 12, 13, 9, 0, 0, 0, toronto)
	f.e.ArchivePass(ctx)
	if got = f.all(); !got[0].archived {
		t.Fatalf("past ride archived: %+v", got)
	}
}

func TestAnAirportRideJoinsTheTrip(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.live()
	f.email(f.now, "info@aircanada.ca", "Air Canada", "Booking confirmation",
		"Booking reference: QX7K2B\nAC 856 Sat 12 Dec 2026\nToronto (YYZ) 18:30 - London Heathrow (LHR) 06:40\n", "",
		"mx.google.com; dmarc=pass header.from=aircanada.ca")
	f.email(time.Date(2026, 12, 12, 16, 10, 0, 0, toronto), "noreply@uber.com", "Uber", "Your Saturday afternoon trip with Uber",
		"Thanks for riding, Alice\nTotal CA$38.10\n\n3:20 PM\n100 Example Street, Toronto\n3:55 PM\nToronto Pearson (YYZ)", "",
		"mx.google.com; dmarc=pass header.from=uber.com")
	f.scan()
	if g := f.e.TripGroups(ctx); len(g) != 1 || len(g[0].IDs) != 2 {
		t.Fatalf("the airport ride joins the trip: %+v", g)
	}
	res, _ := f.e.Backfill(ctx)
	if res.ByService["Uber"] != 1 {
		t.Fatalf("rides by service: %+v", res.ByService)
	}
}

func TestTwoChatsMergeWhenAnEmailLinksThem(t *testing.T) {
	f := newFixture(t)
	f.live()
	// The order confirmation (order number only), then the carrier's text (tracking number only):
	// two chats, until the shipping email names both.
	f.email(f.now, "auto-confirm@amazon.ca", "Amazon.ca", `Ordered: "Wool Socks"`, "Thanks for your order\nOrder # 702-1234567-7654321", "", pass)
	f.scan()
	f.text(f.now.Add(time.Hour), "69877", "", "UPS: Your package "+upsNum+" is in transit.")
	f.scan()
	// The order and the parcel are apart until the shipping email names both.
	if got, orders := f.all(), f.orders(); len(got) != 1 || len(orders) != 1 {
		t.Fatalf("an order and a parcel first: %+v %+v", got, orders)
	}
	oc, _ := f.e.Card(context.Background(), f.orders()[0].conv)
	if len(oc.Legs) != 0 {
		t.Fatal("not yet its parcel")
	}
	amazonShipped(f, f.now.Add(2*time.Hour), pass)
	f.scan()
	got := f.all()
	if len(got) != 1 {
		t.Fatalf("want one parcel after the merge: %+v", got)
	}
	if n := len(f.items(got[0].conv)); n != 2 {
		t.Fatalf("items after merge: %d", n)
	}
	if oc, _ = f.e.Card(context.Background(), f.orders()[0].conv); len(oc.Legs) != 1 || oc.Legs[0].ConversationID != got[0].conv {
		t.Fatalf("the order lists its parcel: %+v", oc.Legs)
	}
	if got[0].status != trk.StageInTransit {
		t.Fatalf("status: %s", got[0].status)
	}
}

func TestBackfillIsIdempotentAndSkipsWhatIsOver(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	// Active: shipped 3 days ago.
	amazonShipped(f, f.now.AddDate(0, 0, -3), pass)
	// Delivered 10 days ago, shipped before: not created.
	old := "1Z999AA10123456791"
	f.email(f.now.AddDate(0, 0, -12), "mcinfo@ups.com", "UPS", "UPS Update: Shipped", "Tracking Number: "+old+"\nYour package has shipped", "",
		"mx.google.com; dmarc=pass header.from=ups.com")
	f.email(f.now.AddDate(0, 0, -10), "mcinfo@ups.com", "UPS", "Your package was delivered", "Tracking Number: "+old+"\nYour package was delivered", "",
		"mx.google.com; dmarc=pass header.from=ups.com")
	// A past flight and an upcoming one.
	flight := func(num, day string) string {
		return "Booking reference: QX7K2B\nPassenger: Alice Example\nAC " + num + " " + day + "\nToronto (YYZ) 18:30 - London Heathrow (LHR) 06:40\n"
	}
	f.email(f.now.AddDate(0, 0, -40), "info@aircanada.ca", "Air Canada", "Booking confirmation", flight("850", "Mon 2 Nov 2026"), "",
		"mx.google.com; dmarc=pass header.from=aircanada.ca")
	f.email(f.now.AddDate(0, 0, -20), "info@aircanada.ca", "Air Canada", "Booking confirmation", flight("856", "Sat 12 Dec 2026"), "",
		"mx.google.com; dmarc=pass header.from=aircanada.ca")
	// Older than the window: never read.
	f.email(f.now.AddDate(0, 0, -800), "info@aircanada.ca", "Air Canada", "Booking confirmation", flight("858", "Sat 19 Dec 2026"), "",
		"mx.google.com; dmarc=pass header.from=aircanada.ca")
	if !f.e.BackfillDue(ctx) {
		t.Fatal("backfill should be due on first start")
	}
	res, err := f.e.Backfill(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := f.all()
	// The past flight is kept, archived and settled; the old delivery is not created.
	if len(got) != 3 || res.Deliveries != 1 || res.Flights != 2 || res.SkippedByWhy["delivery:delivered"] != 1 {
		t.Fatalf("backfill: %+v %+v", got, res)
	}
	if got[0].kind != trk.KindFlight || !got[0].archived || got[0].status != trk.FlightLanded || got[1].archived {
		t.Fatalf("past flight archived and landed: %+v", got)
	}
	if a, _ := f.e.CountActive(ctx); a.Total != 3 || a.Flights != 1 || a.Deliveries != 1 {
		t.Fatalf("past trips are not active: %+v", a)
	}
	if res.ByCarrier["ups"] != 1 || res.ByAirline["AC"] != 2 || res.Emails != 5 {
		t.Fatalf("tally: %+v", res)
	}
	if f.sink.notified() != 0 || len(f.sink.items) != 0 {
		t.Fatal("the backfill is silent")
	}
	before := map[int64]int{}
	for _, g := range got {
		before[g.conv] = len(f.items(g.conv))
	}
	if f.e.BackfillDue(ctx) {
		t.Fatal("done once")
	}
	_ = f.e.Rescan(ctx)
	if _, err = f.e.Backfill(ctx); err != nil {
		t.Fatal(err)
	}
	again := f.all()
	if len(again) != 3 {
		t.Fatalf("rerun created chats: %+v", again)
	}
	for _, g := range again {
		if len(f.items(g.conv)) != before[g.conv] {
			t.Fatalf("rerun added items to %d", g.conv)
		}
	}
}

func TestCheckInNoticeLinksByFlightNumber(t *testing.T) {
	f := newFixture(t)
	f.live()
	f.email(f.now, "info@aircanada.ca", "Air Canada", "Booking confirmation",
		"Booking reference: QX7K2B\nAC 856 Sat 12 Dec 2026\nToronto (YYZ) 18:30 - London Heathrow (LHR) 06:40\n", "",
		"mx.google.com; dmarc=pass header.from=aircanada.ca")
	f.scan()
	// The check-in email names the flight but not its date: it joins the flight departing next day.
	f.email(time.Date(2026, 12, 11, 18, 30, 0, 0, toronto), "info@aircanada.ca", "Air Canada", "Check in for your trip to London",
		"It's time to check in.\nYour flight AC856.\nCheck in now", "", "mx.google.com; dmarc=pass header.from=aircanada.ca")
	// Another day's AC 856 is not this flight.
	f.email(time.Date(2026, 12, 25, 18, 30, 0, 0, toronto), "info@aircanada.ca", "Air Canada", "Check in for your trip to London",
		"It's time to check in.\nYour flight AC856.\nCheck in now", "", "mx.google.com; dmarc=pass header.from=aircanada.ca")
	f.scan()
	got := f.all()
	if len(got) != 1 || len(f.items(got[0].conv)) != 2 {
		t.Fatalf("chats: %+v, items %d", got, len(f.items(got[0].conv)))
	}
}

func TestUpcomingFlightBookedLongAgoIsCreated(t *testing.T) {
	f := newFixture(t)
	// Booked 100 days ago, no times: the day alone keeps it upcoming.
	f.email(f.now.AddDate(0, 0, -100), "info@aircanada.ca", "Air Canada", "Booking confirmation",
		"Booking reference: QX7K2B\nYour flight AC 856 on Sat 12 Dec 2026, Toronto (YYZ) to London (LHR).", "",
		"mx.google.com; dmarc=pass header.from=aircanada.ca")
	res, err := f.e.Backfill(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got := f.all(); len(got) != 1 || got[0].kind != trk.KindFlight || res.Flights != 1 {
		t.Fatalf("upcoming flight: %+v %+v", got, res)
	}
}

func TestPastTripsAreKeptArchivedAndGrouped(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	auth := "mx.google.com; dmarc=pass header.from=aircanada.ca"
	// A trip to Vienna in August through Frankfurt and back, booked in July: over, never notified.
	f.email(time.Date(2026, 7, 2, 9, 0, 0, 0, toronto), "info@aircanada.ca", "Air Canada", "Booking confirmation",
		"Booking reference: QX7K2B\nSeat 23A\n\nAC 846 Sat 1 Aug 2026\nToronto (YYZ) 18:00 - Frankfurt (FRA) 07:30\n\n"+
			"LH 1234 Sun 2 Aug 2026\nFrankfurt (FRA) 09:10 - Vienna (VIE) 10:25\n\n"+
			"OS 71 Sat 15 Aug 2026\nVienna (VIE) 10:30 - Toronto (YYZ) 13:15\n", "", auth)
	res, err := f.e.Backfill(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := f.all()
	if len(got) != 3 {
		t.Fatalf("legs: %+v", got)
	}
	for _, g := range got {
		if !g.archived || g.status != trk.FlightLanded {
			t.Fatalf("past legs are archived and landed: %+v", got)
		}
	}
	if a, _ := f.e.CountActive(ctx); a.Total != 0 {
		t.Fatalf("not active: %+v", a)
	}
	if f.sink.notified() != 0 || f.e.NextReminderDue(ctx) != 0 || f.e.NextPollDue(ctx) != 0 {
		t.Fatal("past trips never notify, remind or poll")
	}
	groups := f.e.TripGroups(ctx)
	if len(groups) != 1 || !groups[0].Past || groups[0].Title != "Trip to Vienna, Aug 2026" || len(groups[0].IDs) != 3 {
		t.Fatalf("trip: %+v", groups)
	}
	if res.PastTrips != 1 || res.PastByYear["flight:2026"] != 3 || res.PastByAirline["AC"] != 1 || res.PastByAirline["OS"] != 1 {
		t.Fatalf("tally: %+v", res)
	}
	// The hub lists the trip in place of its three flights, under Past.
	past, err := f.st.ListThreads(ctx, store.HubFilter{PastOnly: true, Networks: []string{Network}})
	if err != nil || len(past) != 1 || past[0].Title != "🧳 Trip to Vienna, Aug 2026" || past[0].Preview == "" {
		t.Fatalf("the Past section lists the trip: %+v %v", past, err)
	}
	if active, _ := f.st.ListThreads(ctx, store.HubFilter{Networks: []string{Network}}); len(active) != 0 {
		t.Fatalf("not in the active list: %d", len(active))
	}
	card, err := f.e.Card(ctx, got[0].conv)
	if err != nil || card.TripTitle != "Trip to Vienna, Aug 2026" || len(card.Trip) != 2 || card.StatusLabel != "Landed" || card.TripConversationID == 0 {
		t.Fatalf("card: %+v %v", card, err)
	}
	trip, err := f.e.Card(ctx, card.TripConversationID)
	if err != nil || trip.Kind != "trip" || len(trip.Legs) != 3 || trip.StatusLabel != "Completed" || trip.Legs[0].What != "AC 846 YYZ→FRA" ||
		trip.Legs[0].Code != "QX7K2B" || trip.Legs[1].ConversationID == 0 {
		t.Fatalf("trip card: %+v %v", trip, err)
	}
	if trip.Brief.Lead != "Trip to Vienna" || trip.Brief.When != "1–15 Aug" || trip.Brief.Extra != "" {
		t.Fatalf("trip brief: %+v", trip.Brief)
	}
	// The trip gathers the booking email once, as itself, marked where it comes from.
	items, handled, err := f.e.Items(ctx, card.TripConversationID, 0, 50)
	if err != nil || !handled || len(items) != 1 || items[0].Kind != "email" || items[0].Via == nil || items[0].Via.Label != "from Air Canada email" {
		t.Fatalf("trip items: %+v %v", items, err)
	}
	// Taken out by hand, a leg is its own chat again; added back, it rejoins.
	if err = f.e.SplitFromTrip(ctx, got[2].conv); err != nil {
		t.Fatal(err)
	}
	if g := f.e.TripGroups(ctx); len(g) != 1 || len(g[0].IDs) != 2 {
		t.Fatalf("after split: %+v", g)
	}
	if cands, _ := f.e.TripCandidates(ctx, f.e.tripOf(ctx, got[0].conv)); len(cands) != 1 || cands[0].ConversationID != got[2].conv {
		t.Fatalf("candidates: %+v", cands)
	}
	if err = f.e.JoinTrip(ctx, got[2].conv, f.e.tripOf(ctx, got[0].conv)); err != nil {
		t.Fatal(err)
	}
	if g := f.e.TripGroups(ctx); len(g) != 1 || len(g[0].IDs) != 3 {
		t.Fatalf("after join: %+v", g)
	}
}

func TestRentalJoinsTheTripAndReminds(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.live()
	f.email(f.now, "info@aircanada.ca", "Air Canada", "Booking confirmation",
		"Booking reference: QX7K2B\nAC 856 Sat 12 Dec 2026\nToronto (YYZ) 18:30 - London Heathrow (LHR) 06:40\n", "",
		"mx.google.com; dmarc=pass header.from=aircanada.ca")
	// Picked up at the arrival airport after landing: the airport ties it to the trip.
	f.email(f.now, "reservations@hertz.com", "Hertz", "Your Hertz reservation",
		"Confirmation number: K12345678\n\nPick-up\nLondon Heathrow Airport (LHR)\nSun 13 Dec 2026 at 09:00\n\nReturn\nLondon Heathrow Airport (LHR)\nSat 19 Dec 2026 at 08:00\n\nCar class: Compact", "",
		"mx.google.com; dmarc=pass header.from=hertz.com")
	f.scan()
	if g := f.e.TripGroups(ctx); len(g) != 1 || len(g[0].IDs) != 2 {
		t.Fatalf("the rental joins the trip: %+v", g)
	}
	// Off by default; on, two hours before pick-up and return.
	var flightCheckin int64 = f.e.NextReminderDue(ctx)
	on := true
	_ = f.e.Set(ctx, Change{PickupReminder: &on, ReturnReminder: &on, CheckinReminder: new(bool)})
	london, _ := time.LoadLocation("Europe/London")
	if due := f.e.NextReminderDue(ctx); due != time.Date(2026, 12, 13, 7, 0, 0, 0, london).UnixMilli() {
		t.Fatalf("pick-up reminder at %v (check-in was %v)", time.UnixMilli(due), time.UnixMilli(flightCheckin))
	}
	f.now = time.Date(2026, 12, 13, 7, 5, 0, 0, london)
	if n := f.e.FireReminders(ctx); n != 1 {
		t.Fatalf("fired %d", n)
	}
	if due := f.e.NextReminderDue(ctx); due != time.Date(2026, 12, 19, 6, 0, 0, 0, london).UnixMilli() {
		t.Fatalf("return reminder at %v", time.UnixMilli(due))
	}
	// A past rental never reminds.
	f.now = time.Date(2026, 12, 20, 9, 0, 0, 0, london)
	if f.e.NextReminderDue(ctx) != 0 || f.e.FireReminders(ctx) != 0 {
		t.Fatal("past rentals never remind")
	}
}

func TestTrackingChatGathersItsSources(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.live()
	amazonShipped(f, f.now, pass)
	f.scan()
	f.text(f.now.Add(26*time.Hour), "69877", "", "UPS: Your package "+upsNum+" is out for delivery today.")
	f.email(f.now.Add(27*time.Hour), "alerts@fake.example.org", "UPS", "Delivered", "Your package "+upsNum+" was delivered. UPS tracking.", "",
		"mx.google.com; dmarc=none header.from=fake.example.org")
	f.scan()
	conv := f.all()[0].conv
	items, handled, err := f.e.Items(ctx, conv, 0, 50)
	if err != nil || !handled || len(items) != 3 {
		t.Fatalf("items: %+v %v", items, err)
	}
	if items[0].Kind != "email" || items[1].Kind != "message" || items[2].Kind != "email" {
		t.Fatalf("the sources themselves, in time order: %s %s %s", items[0].Kind, items[1].Kind, items[2].Kind)
	}
	if items[0].Via.Label != "from Amazon.ca email" || items[1].Via.Label != "from 69877 text" || !items[0].Via.Authenticated {
		t.Fatalf("labels: %+v %+v", items[0].Via, items[1].Via)
	}
	if items[2].Via.Authenticated {
		t.Fatal("the unverified email keeps its mark")
	}
	if items[0].Via.ConversationID == conv || items[0].ConversationID == conv {
		t.Fatal("the source stays in its own thread")
	}
	if _, handled, _ := f.e.Items(ctx, items[0].ConversationID, 0, 50); handled {
		t.Fatal("an email thread is not a tracking chat")
	}
}

func TestABackfillVersionBumpRereadsOnceWithoutDuplicates(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	amazonShipped(f, f.now.AddDate(0, 0, -2), pass)
	if _, err := f.e.Backfill(ctx); err != nil {
		t.Fatal(err)
	}
	conv := f.all()[0].conv
	before := len(f.items(conv))
	// An older version on the device: the update reads the window once more.
	_ = f.st.SetSourceState(ctx, AccountID, "backfill", "1")
	if !f.e.BackfillDue(ctx) {
		t.Fatal("an older backfill version reruns")
	}
	if _, err := f.e.Backfill(ctx); err != nil {
		t.Fatal(err)
	}
	if f.e.BackfillDue(ctx) {
		t.Fatal("exactly once")
	}
	if got := f.all(); len(got) != 1 || len(f.items(conv)) != before {
		t.Fatalf("no duplicates: %+v", got)
	}
	if f.sink.notified() != 0 {
		t.Fatal("rereading is silent")
	}
}

func TestRemindersAndArchiving(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.live()
	f.email(f.now, "info@aircanada.ca", "Air Canada", "Booking confirmation",
		"Booking reference: QX7K2B\nAC 856 Sat 12 Dec 2026\nToronto (YYZ) 18:30 - London Heathrow (LHR) 06:40\n", "",
		"mx.google.com; dmarc=pass header.from=aircanada.ca")
	f.scan()
	dep := time.Date(2026, 12, 12, 18, 30, 0, 0, toronto)
	if due := f.e.NextReminderDue(ctx); due != dep.Add(-24*time.Hour).UnixMilli() {
		t.Fatalf("check-in reminder at %v", time.UnixMilli(due))
	}
	f.now = dep.Add(-23 * time.Hour)
	if n := f.e.FireReminders(ctx); n != 1 {
		t.Fatalf("fired %d", n)
	}
	if n := f.e.FireReminders(ctx); n != 0 {
		t.Fatal("a reminder fires once")
	}
	if f.sink.notified() != 1 {
		t.Fatal("check-in notifies")
	}
	// A day after the scheduled arrival, the flight is archived; it stays searchable.
	f.now = time.Date(2026, 12, 14, 9, 0, 0, 0, toronto)
	if n := f.e.ArchivePass(ctx); n != 1 {
		t.Fatalf("archived %d", n)
	}
	if got := f.all(); !got[0].archived {
		t.Fatal("not archived")
	}
	if a, _ := f.e.CountActive(ctx); a.Total != 0 {
		t.Fatalf("active: %+v", a)
	}
}

// TestRemindersAcrossRestart: a check-in reminder that came due while the core was off fires once
// when a new engine starts on the same store before departure, and never again after another start.
func TestRemindersAcrossRestart(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.live()
	f.email(f.now, "info@aircanada.ca", "Air Canada", "Booking confirmation",
		"Booking reference: QX7K2B\nAC 856 Sat 12 Dec 2026\nToronto (YYZ) 18:30 - London Heathrow (LHR) 06:40\n", "",
		"mx.google.com; dmarc=pass header.from=aircanada.ca")
	f.scan()
	dep := time.Date(2026, 12, 12, 18, 30, 0, 0, toronto)
	f.now = dep.Add(-30 * time.Hour)
	if n := f.e.FireReminders(ctx); n != 0 {
		t.Fatalf("fired %d before check-in opened", n)
	}
	// Off from 30 hours to 20 hours before departure.
	f.now = dep.Add(-20 * time.Hour)
	e2 := New(f.e.o)
	if n := e2.FireReminders(ctx); n != 1 || f.sink.notified() != 1 {
		t.Fatalf("after the restart fired %d, notified %d", n, f.sink.notified())
	}
	e3 := New(f.e.o)
	if n := e3.FireReminders(ctx); n != 0 {
		t.Fatalf("a second restart fired %d again", n)
	}
	if due := e3.NextReminderDue(ctx); due != 0 {
		t.Fatalf("a fired reminder is still due at %v", time.UnixMilli(due))
	}

	// The core stopped after storing the reminder but before marking it: the next start notifies
	// the stored reminder once more (not a second item), marks it, and stops.
	if err := f.st.SetSourceState(ctx, AccountID, fmt.Sprintf("reminded/%d/checkin", f.all()[0].id), ""); err != nil {
		t.Fatal(err)
	}
	e4 := New(f.e.o)
	if n := e4.FireReminders(ctx); n != 1 || f.sink.notified() != 2 {
		t.Fatalf("after a stop before the mark fired %d, notified %d", n, f.sink.notified())
	}
	if n := New(f.e.o).FireReminders(ctx); n != 0 {
		t.Fatalf("fired %d after the mark", n)
	}
	f.sink.mu.Lock()
	var ids []int64
	for _, it := range f.sink.items {
		if strings.Contains(it.NativeID, "/reminder/") {
			ids = append(ids, it.ID)
		}
	}
	f.sink.mu.Unlock()
	if len(ids) != 2 || ids[0] != ids[1] || ids[0] == 0 {
		t.Fatalf("reminder notices = %v, want the one item notified twice", ids)
	}
}

func TestAfterShipPolling(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	var mu sync.Mutex
	var calls []string
	tag := "InTransit"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls = append(calls, r.Method+" "+r.URL.Path)
		mu.Unlock()
		if r.Header.Get("as-api-key") != "test-key" {
			w.WriteHeader(401)
			return
		}
		switch {
		case r.Method == "POST" && r.URL.Path == "/trackings":
			b, _ := io.ReadAll(r.Body)
			if !strings.Contains(string(b), `"slug":"ups"`) {
				t.Errorf("register body %s", b)
			}
			w.WriteHeader(201)
			fmt.Fprint(w, `{"meta":{"code":201},"data":{"id":"trk-1","tracking_number":"x"}}`)
		case r.Method == "GET" && r.URL.Path == "/trackings/trk-1":
			cps := `[{"checkpoint_time":"2026-12-01T10:00:00-05:00","message":"Departed facility","location":"Mississauga, ON","tag":"InTransit","hash":"h1"}`
			if tag == "Delivered" {
				cps += `,{"checkpoint_time":"2026-12-02T14:00:00-05:00","message":"Delivered, front door","location":"Ottawa, ON","tag":"Delivered","hash":"h2"}`
			}
			fmt.Fprintf(w, `{"meta":{"code":200},"data":{"id":"trk-1","tag":%q,"checkpoints":%s]}}`, tag, cps)
		case r.Method == "DELETE" && r.URL.Path == "/trackings/trk-1":
			fmt.Fprint(w, `{"meta":{"code":200},"data":{"id":"trk-1"}}`)
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	f.e.o.Bases = map[string]string{"aftership": srv.URL}
	f.live()
	amazonShipped(f, f.now, pass)
	f.scan()
	if f.e.NextPollDue(ctx) != 0 {
		t.Fatal("no polls without a service")
	}
	svc := "aftership"
	if err := f.e.Set(ctx, Change{DeliveryService: &svc}); err != nil {
		t.Fatal(err)
	}
	if f.e.NextPollDue(ctx) != 0 {
		t.Fatal("no polls without a key")
	}
	if err := f.e.SetKey(ctx, "aftership", "test-key"); err != nil {
		t.Fatal(err)
	}
	if due := f.e.NextPollDue(ctx); due == 0 || due > f.now.UnixMilli() {
		t.Fatalf("an unregistered parcel polls at once: %d", due)
	}
	f.e.PollDue(ctx)
	conv := f.all()[0].conv
	if n := len(f.items(conv)); n != 2 {
		t.Fatalf("items after the first poll: %d", n)
	}
	if st := f.e.ServiceStatuses(ctx); st[0].Used != 1 {
		t.Fatalf("one registration counted: %+v", st[0])
	}
	// In transit: next poll in about 3 hours.
	if due := f.e.NextPollDue(ctx); due != f.now.Add(3*time.Hour).UnixMilli() {
		t.Fatalf("next poll %v", time.UnixMilli(due))
	}
	f.now = f.now.Add(3 * time.Hour)
	tag = "Delivered"
	f.e.PollDue(ctx)
	got := f.all()
	if got[0].status != trk.StageDelivered {
		t.Fatalf("status %s", got[0].status)
	}
	if f.sink.notified() != 1 {
		t.Fatalf("delivered notifies once: %d", f.sink.notified())
	}
	mu.Lock()
	joined := strings.Join(calls, ",")
	mu.Unlock()
	if !strings.Contains(joined, "DELETE /trackings/trk-1") {
		t.Fatalf("delivered parcels are unregistered: %s", joined)
	}
	if f.e.NextPollDue(ctx) != 0 {
		t.Fatal("polling stops when delivered")
	}
	// A rejected key stops the service.
	_ = f.e.SetKey(ctx, "aftership", "wrong")
	amazonShippedOther(f)
	f.scan()
	f.e.PollDue(ctx)
	if st := f.e.ServiceStatuses(ctx); st[0].Error == "" || !f.e.held(ctx, "aftership") {
		t.Fatalf("a rejected key holds the service: %+v", st[0])
	}
}

func amazonShippedOther(f *fixture) {
	f.email(f.now, "shipment-tracking@amazon.ca", "Amazon.ca", `Shipped: "Mug"`,
		"Your package is on the way.\nOrder # 702-7654321-1234567\nTracking ID: TBA123456789012", "", pass)
}

func TestFlightPollingWithinBudget(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	delay := 0
	gate := "D41"
	requests := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.Header.Get("x-apikey") != "k" || r.URL.Path != "/flights/AC856" || r.URL.Query().Get("ident_type") != "designator" {
			w.WriteHeader(400)
			return
		}
		fmt.Fprintf(w, `{"flights":[{"ident_iata":"AC856","status":"Scheduled","cancelled":false,"gate_origin":%q,"terminal_origin":"1",
			"scheduled_out":"2026-12-12T23:30:00Z","estimated_out":"2026-12-13T00:%02d:00Z","departure_delay":%d,
			"origin":{"code_iata":"YYZ"},"destination":{"code_iata":"LHR"}}]}`, gate, 30+delay%30, delay*60)
	}))
	defer srv.Close()
	f.e.o.Bases = map[string]string{"aeroapi": srv.URL}
	f.live()
	f.email(f.now, "info@aircanada.ca", "Air Canada", "Booking confirmation",
		"Booking reference: QX7K2B\nAC 856 Sat 12 Dec 2026\nToronto (YYZ) 18:30 - London Heathrow (LHR) 06:40\n", "",
		"mx.google.com; dmarc=pass header.from=aircanada.ca")
	f.scan()
	svc := "aeroapi"
	_ = f.e.Set(ctx, Change{FlightService: &svc})
	_ = f.e.SetKey(ctx, "aeroapi", "k")
	dep := time.Date(2026, 12, 12, 18, 30, 0, 0, toronto)
	if due := f.e.NextPollDue(ctx); due != dep.Add(-24*time.Hour).UnixMilli() {
		t.Fatalf("first flight poll at T-24h, got %v", time.UnixMilli(due))
	}
	f.now = dep.Add(-24 * time.Hour)
	f.e.PollDue(ctx)
	if requests != 1 || f.sink.notified() != 0 {
		t.Fatalf("requests %d, notified %d", requests, f.sink.notified())
	}
	if due := f.e.NextPollDue(ctx); due != f.now.Add(time.Hour).UnixMilli() {
		t.Fatalf("hourly from T-24h: %v", time.UnixMilli(due))
	}
	f.now = dep.Add(-2 * time.Hour)
	delay, gate = 35, "E70"
	f.e.PollDue(ctx)
	got := f.all()[0]
	if got.status != trk.FlightDelayed || f.sink.notified() != 1 {
		t.Fatalf("delay notifies: %+v %d", got, f.sink.notified())
	}
	card, _ := f.e.Card(ctx, got.conv)
	if !strings.HasPrefix(card.StatusLabel, "Delayed 35") || !strings.Contains(card.Segments[0].FromDetail, "E70") {
		t.Fatalf("card: %+v", card)
	}
	if due := f.e.NextPollDue(ctx); due != f.now.Add(15*time.Minute).UnixMilli() {
		t.Fatalf("every 15 min in the last 3 hours: %v", time.UnixMilli(due))
	}
	// With the month's budget nearly gone, polls are spread out.
	_ = f.e.Set(ctx, Change{Budgets: map[string]int{"aeroapi": requests + 2}})
	f.e.reschedule(ctx)
	if due := f.e.NextPollDue(ctx); due <= f.now.Add(15*time.Minute).UnixMilli() {
		t.Fatalf("a small budget spreads polls: %v", time.UnixMilli(due))
	}
}

func TestPollPlan(t *testing.T) {
	now := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	d := &trk.Details{Kind: trk.KindDelivery, Status: trk.StageOutForDelivery, Parcels: []trk.Parcel{{Carrier: "ups", Number: upsNum}}}
	if got := pollAt(d, now, 0, true); got != now.Add(30*time.Minute).UnixMilli() {
		t.Fatal("out for delivery every 30 min")
	}
	d.Status = trk.StageDelivered
	if pollAt(d, now, 0, true) != 0 {
		t.Fatal("delivered stops")
	}
	fl := &trk.Details{Kind: trk.KindFlight, Airline: "AC", Number: "856", Status: trk.FlightLanded, Depart: trk.Times{TS: now.UnixMilli()}}
	if pollAt(fl, now, 50, false) != 0 {
		t.Fatal("landed stops")
	}
}
