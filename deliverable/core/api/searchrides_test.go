package api

import (
	"testing"

	"most/core/people"
	trk "most/core/tracking"
)

// TestRidesChip: rides have a type chip of their own and are found by service, place and date
// (tracking.md "Rides").
func TestRidesChip(t *testing.T) {
	if trackingType(trk.KindRide) != TypeRides || !containsStr(TrackingTypes, TypeRides) {
		t.Fatal("rides chip")
	}
	d := trk.Details{Kind: trk.KindRide, Company: "Uber", From: trk.Place{Name: "100 Example Street"}, To: trk.Place{Code: "YYZ"},
		Start: trk.Times{Local: "2026-12-11T19:41"}}
	for _, q := range []string{"uber", "example street", "11 dec", "december", "friday"} {
		if m, _, _ := matchTracking(&d, "🚕 Uber · Fri 11 Dec 19:41", people.Fold(q), q); m == 0 {
			t.Errorf("%q should find the ride", q)
		}
	}
}
