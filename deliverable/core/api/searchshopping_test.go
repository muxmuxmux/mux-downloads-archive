package api

import (
	"testing"
	"time"

	trk "most/core/tracking"
)

// TestHubSearchOrdersAndReturns (shopping.md "Sidebar and search"): the Orders chip lists orders,
// the Returns chip the ones with an open return; price watches have no chip.
func TestHubSearchOrdersAndReturns(t *testing.T) {
	c, _ := newBareCore(t)
	now := time.Now()
	addTracking(t, c, "🛍️ Example Shop: Wool socks", trk.Details{Kind: trk.KindOrder, Status: trk.StageOrdered, Store: "Example Shop",
		Order: "1001", Item: "Wool socks"}, now.Add(-24*time.Hour), false)
	addTracking(t, c, "🛍️ Example Shop: Travel mug", trk.Details{Kind: trk.KindOrder, Status: trk.ReturnLabel, Store: "Example Shop",
		Order: "1002", Item: "Travel mug"}, now.Add(-48*time.Hour), false)
	addTracking(t, c, "🏷️ Example Headphones", trk.Details{Kind: trk.KindPriceWatch, Status: trk.PriceDropped, Name: "Example Headphones"},
		now.Add(-time.Hour), false)
	if containsStr(TrackingTypes, trk.TypePriceWatch) || !containsStr(TrackingTypes, trk.TypeOrders) || !containsStr(TrackingTypes, trk.TypeReturns) {
		t.Fatalf("chips: %v", TrackingTypes)
	}
	if s := trackingSummaries(hubSearch(t, c, map[string]any{"query": "", "types": []string{trk.TypeOrders}})); len(s) != 1 {
		t.Fatalf("orders: %v", s)
	}
	if s := trackingSummaries(hubSearch(t, c, map[string]any{"query": "", "types": []string{trk.TypeReturns}})); len(s) != 1 || s[0][:len("🛍️ Example Shop: Travel mug")] != "🛍️ Example Shop: Travel mug" {
		t.Fatalf("returns: %v", s)
	}
	if s := trackingSummaries(hubSearch(t, c, map[string]any{"query": "1002"})); len(s) == 0 {
		t.Fatal("an order number finds it")
	}
}
