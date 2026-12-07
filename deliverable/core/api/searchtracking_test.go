package api

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"most/core/store"
	trk "most/core/tracking"
)

// addTracking makes a tracking chat with its card, as the Tracking source keeps them.
func addTracking(t *testing.T, c *Core, title string, d trk.Details, start time.Time, done bool) int64 {
	t.Helper()
	ctx := context.Background()
	_ = c.Store.UpsertAccount(ctx, &store.Account{ID: "tracking", Kind: "native", Network: "tracking"})
	conv, _, err := c.Store.EnsureConversation(ctx, fmt.Sprintf("tracking/%s/%s", d.Kind, title), "tracking", "thread")
	if err != nil {
		t.Fatal(err)
	}
	_ = c.Store.SetConversationTitle(ctx, conv, title)
	// Each chat holds the item its source added (tracking.md "What is in a chat").
	if _, err = c.Store.InsertItem(ctx, &store.Item{AccountID: "tracking", ConversationID: conv, Kind: "tracking",
		NativeID: "trk/" + title, TS: start.UnixMilli(), Summary: "Update"}, false); err != nil {
		t.Fatal(err)
	}
	card, _ := json.Marshal(d)
	doneTS := int64(0)
	if done {
		doneTS = start.UnixMilli()
	}
	if _, err = c.Store.DB.Exec(`INSERT INTO most_tracking (conversation_id, kind, status, start_ts, end_ts, done_ts, card, created_ts, updated_ts)
		VALUES (?, ?, ?, ?, ?, ?, ?, 1, 1)`, conv, d.Kind, d.Status, start.UnixMilli(), start.UnixMilli(), doneTS, string(card)); err != nil {
		t.Fatal(err)
	}
	return conv
}

func trackingSummaries(rs []*RankedResult) []string {
	var out []string
	for _, r := range rs {
		if r.Tracking != nil {
			out = append(out, r.Tracking.Summary)
		}
	}
	return out
}

// TestHubSearchTracking (views.md "Hub search", tracking.md "In search"): deliveries, flights and
// stays are found by store, carrier, airline, airport city and name; an exact tracking number or
// booking code ranks first; a chip lists its kind active first; the chips offered are the kinds the
// user has.
func TestHubSearchTracking(t *testing.T) {
	c, _ := newBareCore(t)
	now := time.Now()
	parcel := addTracking(t, c, "📦 Example Shop: Wool socks", trk.Details{Kind: trk.KindDelivery, Status: trk.StageOutForDelivery,
		Store: "Example Shop", Item: "Wool socks", Order: "123-4567", Parcels: []trk.Parcel{{Carrier: "ups", Number: "1Z999AA10123456784"}}},
		now.Add(-24*time.Hour), false)
	flight := addTracking(t, c, "✈️ AC 856 YYZ→LHR · Fri 12 Dec", trk.Details{Kind: trk.KindFlight, Status: trk.FlightLanded,
		Airline: "AC", AirlineName: "Air Canada", Number: "856", PNR: "QX7Z2K",
		From: trk.Place{Code: "YYZ"}, To: trk.Place{Code: "LHR"}}, now.Add(-72*time.Hour), true)
	addTracking(t, c, "🏨 Example Hotel · 12–15 Dec", trk.Details{Kind: trk.KindLodging, Name: "Example Hotel", Confirmation: "H7Q2",
		Address: "1 Example Street, Vienna"}, now.Add(48*time.Hour), false)
	// A person whose name looks like the store, to show a code beats names.
	netPerson(t, c, "telegram", "Example Person", "ep", "the example shop parcel")

	// An exact code is at the top, in any spacing or case.
	for _, q := range []string{"1Z999AA10123456784", "qx7z2k", "123 4567"} {
		rs := hubSearch(t, c, map[string]any{"query": q})
		if len(rs) == 0 || rs[0].Tracking == nil {
			t.Fatalf("%q:\n%s", q, describe(rs))
		}
	}
	rs := hubSearch(t, c, map[string]any{"query": "qx7z2k"})
	if rs[0].Tracking.ConversationID != flight || rs[0].Tracking.Matched != "QX7Z2K" {
		t.Fatalf("pnr: %+v", rs[0].Tracking)
	}
	if rs[0].Tracking.Summary != "✈️ AC 856 YYZ→LHR · Fri 12 Dec · Landed" {
		t.Fatalf("summary %q", rs[0].Tracking.Summary)
	}
	// Names, carriers, airlines and cities.
	for q, want := range map[string]int64{"example shop": parcel, "ups": parcel, "air canada": flight, "london": flight} {
		rs := hubSearch(t, c, map[string]any{"query": q})
		found := false
		for _, r := range rs {
			found = found || r.Tracking != nil && r.Tracking.ConversationID == want
		}
		if !found {
			t.Fatalf("%q:\n%s", q, describe(rs))
		}
	}
	// A chip with no query: its kind only, active first.
	rs = hubSearch(t, c, map[string]any{"query": "", "types": []string{"deliveries"}})
	if s := trackingSummaries(rs); len(s) != 1 || s[0] != "📦 Example Shop: Wool socks · Out for delivery" || !rs[0].Tracking.Active {
		t.Fatalf("deliveries: %v %+v", s, rs[0].Tracking)
	}
	addTracking(t, c, "📦 Example Shop: Old order", trk.Details{Kind: trk.KindDelivery, Status: trk.StageDelivered, Store: "Example Shop"},
		now.Add(-400*24*time.Hour), true)
	rs = hubSearch(t, c, map[string]any{"query": "", "types": []string{"deliveries"}})
	if s := trackingSummaries(rs); len(s) != 2 || rs[0].Tracking.ConversationID != parcel || rs[1].Tracking.Active {
		t.Fatalf("active before past: %v", s)
	}
	// A tracking chip keeps out people and messages.
	rs = hubSearch(t, c, map[string]any{"query": "example", "types": []string{"stays"}})
	if s := trackingSummaries(rs); len(rs) != 1 || len(s) != 1 || s[0] != "🏨 Example Hotel · 12–15 Dec" {
		t.Fatalf("stays:\n%s", describe(rs))
	}
	// Under the Tracking rail entry, search covers tracking items; under another network, none.
	if s := trackingSummaries(hubSearch(t, c, map[string]any{"query": "example", "rail": map[string]any{"networks": []string{"tracking"}}})); len(s) != 3 {
		t.Fatalf("tracking rail: %v", s)
	}
	if s := trackingSummaries(hubSearch(t, c, map[string]any{"query": "example", "rail": map[string]any{"networks": []string{"telegram"}}})); len(s) != 0 {
		t.Fatalf("telegram rail: %v", s)
	}
	// A trip: the return flight shares the booking code, so the two are one trip.
	addTracking(t, c, "✈️ AC 857 LHR→YYZ · Fri 19 Dec", trk.Details{Kind: trk.KindFlight, Airline: "AC", Number: "857", PNR: "QX7Z2K",
		From: trk.Place{Code: "LHR"}, To: trk.Place{Code: "YYZ"}}, now.Add(-24*time.Hour), false)
	if c.tracking == nil {
		t.Fatal("no Tracking engine")
	}
	if err := c.tracking.SyncTrips(context.Background()); err != nil {
		t.Fatal(err)
	}
	var tripConv int64
	_ = c.Store.DB.QueryRow(`SELECT trip_conversation_id FROM most_tracking_trip WHERE conversation_id = ?`, flight).Scan(&tripConv)
	if tripConv == 0 || tripConv == flight {
		t.Fatal("no trip chat")
	}
	// The trip result opens the trip chat, and a leg's code finds the trip too.
	rs = hubSearch(t, c, map[string]any{"query": "", "types": []string{"trips"}})
	if len(rs) != 1 || rs[0].Tracking.Kind != "trip" || rs[0].Tracking.ConversationID != tripConv {
		t.Fatalf("trips:\n%s", describe(rs))
	}
	rs = hubSearch(t, c, map[string]any{"query": "qx7z2k", "types": []string{"trips"}})
	if len(rs) != 1 || rs[0].Tracking.ConversationID != tripConv {
		t.Fatalf("trip by code:\n%s", describe(rs))
	}
	var types struct {
		Tracking []string `json:"tracking"`
	}
	_ = json.Unmarshal(call(t, c, "search.types", nil), &types)
	if fmt.Sprint(types.Tracking) != "[deliveries flights stays trips]" {
		t.Fatalf("chips: %v", types.Tracking)
	}
}
