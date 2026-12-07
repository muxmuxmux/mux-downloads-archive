package store

import (
	"context"
	"testing"

	trk "most/core/tracking"
)

// The rail's Deliveries and Travel groups filter the hub by tracking type (views.md "Channel rail").
func TestHubFiltersByTrackingType(t *testing.T) {
	ctx := context.Background()
	f := newCuratedFixture(t)
	s := f.s
	// The group chat stands in for a parcel's chat, the 1:1 for a flight's.
	if _, err := s.DB.Exec(`INSERT INTO most_tracking (conversation_id, kind, created_ts, updated_ts) VALUES (?, 'delivery', 1, 1), (?, 'flight', 1, 1)`,
		f.group, f.dm); err != nil {
		t.Fatal(err)
	}
	types, err := s.TrackingTypesByConversation(ctx)
	if err != nil || types[f.group] != "deliveries" || types[f.dm] != "flights" {
		t.Fatalf("types = %v, %v", types, err)
	}
	deliveries, err := s.ListThreads(ctx, HubFilter{TrackingTypes: []string{"deliveries"}})
	if err != nil || len(deliveries) != 1 || deliveries[0].ID != ConversationThreadID(f.group) || deliveries[0].TrackingType != "deliveries" {
		t.Fatalf("deliveries = %+v, %v", deliveries, err)
	}
	travel, err := s.ListThreads(ctx, HubFilter{TrackingTypes: []string{"flights", "stays", "cars", "bookings", "trips"}})
	if err != nil || len(travel) != 1 || travel[0].ID != PersonThreadID(f.person) {
		t.Fatalf("travel = %+v, %v", travel, err)
	}
	// A ride is a travel type of its own (tracking.md "Rides").
	if trk.TypeOf(trk.KindRide) != "rides" {
		t.Fatalf("ride type = %q", trk.TypeOf(trk.KindRide))
	}
	// Without the filter every row is listed, each with its type.
	all, _ := s.ListThreads(ctx, HubFilter{})
	if len(all) != 2 {
		t.Fatalf("hub = %+v", all)
	}
}
