package graph

import (
	"fmt"
	"testing"
)

func TestMapFocusKeepsDistinctAddressesAndHonorsExactOptOut(t *testing.T) {
	f := newFixture(t)
	alice := f.person("Alice Example", "card", "androidcontacts/device/a")
	f.person("Bob Example", "card", "androidcontacts/device/b")
	f.on()
	first, second := "1 Example Lane, Lisbon, Portugal", "2 Example Lane, Lisbon, Portugal"
	f.ingest(ContactCard{NativeID: "device/a", Addresses: []CardAddress{
		{Formatted: first, City: "Lisbon", Country: "Portugal"},
		{Formatted: second, City: "Lisbon", Country: "Portugal"},
	}}, ContactCard{NativeID: "device/b", Addresses: []CardAddress{{City: "Ottawa", Country: "Canada"}}})
	person, places, err := f.g.FocusMapPerson(f.ctx, alice)
	if err != nil || person == nil || len(places) != 2 || !places[0].Primary || !places[0].Approximate ||
		!places[1].Approximate || places[0].ID == places[1].ID || places[0].Source != SourceContacts {
		t.Fatalf("two distinct, approximate addresses for the selected person: %+v %v", places, err)
	}
	secondID := "address:" + AddressKey(second)
	if err = f.g.AnswerGeocode(f.ctx, true); err != nil {
		t.Fatal(err)
	}
	// This test point is synthetic and does not correspond to the fixture's address.
	const testLat, testLon = 1.2345, -3.4567
	if err = f.g.GeocodePut(f.ctx, []GeocodeResult{{Key: AddressKey(second), Found: true, Lat: testLat, Lon: testLon}}); err != nil {
		t.Fatal(err)
	}
	loc, err := f.g.PersonLocation(f.ctx, alice)
	if err != nil || loc == nil || loc.Precision != PrecisionExact {
		t.Fatalf("eligible cached geocode was not preferred: %+v %v", loc, err)
	}
	if _, err = f.g.SetPersonLocation(f.ctx, LocationPick{PersonID: alice, Key: loc.Key}); err != nil {
		t.Fatal(err)
	}
	_, places, err = f.g.FocusMapPerson(f.ctx, alice)
	if err != nil || len(places) != 2 || places[0].ID != secondID || places[0].Approximate ||
		places[0].Lat != testLat || places[0].CoarseLat == nil || places[0].Evidence == "" {
		t.Fatalf("exact primary and original opaque marker ID: %+v %v", places, err)
	}
	world, err := f.g.Map(f.ctx)
	if err != nil || !world.People[fmt.Sprint(alice)].Exact {
		t.Fatalf("expected one default Map point before opt-out: %+v %v", world, err)
	}
	if err = f.g.SetSourceOn(f.ctx, SourceGeocode, false); err != nil {
		t.Fatal(err)
	}
	_, places, err = f.g.FocusMapPerson(f.ctx, alice)
	if err != nil || len(places) != 2 || places[0].ID != secondID || !places[0].Approximate ||
		places[0].Precision != PrecisionCity || places[0].Lat == testLat {
		t.Fatalf("saved choice leaked a stale street point: %+v %v", places, err)
	}
	world, err = f.g.Map(f.ctx)
	if err != nil || world.People[fmt.Sprint(alice)].Exact || world.People[fmt.Sprint(alice)].ExactLat != 0 {
		t.Fatalf("default Map kept an exact point after opt-out: %+v %v", world, err)
	}
	if err = f.g.HidePerson(f.ctx, alice); err != nil {
		t.Fatal(err)
	}
	person, places, err = f.g.FocusMapPerson(f.ctx, alice)
	if err != nil || person != nil || len(places) != 0 {
		t.Fatalf("a hidden person has a Map projection: %+v %v", places, err)
	}
}

func TestFocusedMapMarksOnlyProvenAncestorsAsRedundant(t *testing.T) {
	city := LocationPlace{Label: "Example City", City: "Example City", Region: "Ontario", Country: "CA",
		Lat: 41, Lon: -73, cityID: 123}
	address := city
	address.Label, address.Address = "1 Example Lane", "1 Example Lane"
	address.ExactLat, address.ExactLon = 41.25, -73.25
	localityCard := city
	localityCard.Address, localityCard.localityOnly = "Example City, Ontario, Canada", true
	otherAddress := address
	otherAddress.Label, otherAddress.Address = "2 Example Lane", "2 Example Lane"
	sameNameElsewhere := city
	sameNameElsewhere.Region, sameNameElsewhere.Lat, sameNameElsewhere.cityID = "Quebec", 42, 456
	region := LocationPlace{Label: "Example Region", Region: "ON", Country: "CA", Lat: 43, Lon: -73}
	country := LocationPlace{Label: "Example Country", Country: "CA", Lat: 44, Lon: -73}
	unproven := LocationPlace{Label: "Unresolved country", Country: "??", Lat: 44, Lon: -73}
	candidate := func(place LocationPlace, precision, kind string) ScoredCandidate {
		return ScoredCandidate{LocationCandidate: LocationCandidate{Place: place, Precision: precision, Kind: kind}}
	}
	loc := &PersonLocation{Place: address, Precision: PrecisionExact, Kind: LocCard,
		Candidates: []ScoredCandidate{
			candidate(otherAddress, PrecisionCity, LocCard),
			candidate(localityCard, PrecisionCity, LocCard),
			candidate(city, PrecisionCity, LocClaim),
			candidate(sameNameElsewhere, PrecisionCity, LocClaim),
			candidate(region, PrecisionRegion, LocClaim),
			candidate(country, PrecisionCountry, LocClaim),
			candidate(unproven, PrecisionCountry, LocClaim),
		}}
	places := focusedMapPlaces(loc, nil)
	want := []bool{false, false, true, true, false, true, true, false}
	if len(places) != len(want) {
		t.Fatalf("expected every place to be kept in the summary, got %+v", places)
	}
	for i, redundant := range want {
		if places[i].RedundantMarker != redundant {
			t.Errorf("place %d redundancy = %v, want %v", i, places[i].RedundantMarker, redundant)
		}
	}
	loc.Place, loc.Precision, loc.Kind, loc.Chosen = city, PrecisionCity, LocUser, true
	loc.Candidates = append(loc.Candidates, candidate(address, PrecisionExact, LocCard))
	chosen := focusedMapPlaces(loc, nil)
	if !chosen[0].Primary || !chosen[0].RedundantMarker {
		t.Fatalf("chosen parent keeps its provenance but should not draw a second pin: %+v", chosen[0])
	}
	if got := chosen[1].SupportingEvidence; len(got) == 0 || got[0].Label != city.Label {
		t.Fatalf("specific place lost the chosen parent's evidence: %+v", chosen[1])
	}
}

func TestMapPlaceAncestorNeedsCityIdentityOrTheSameGazetteerPoint(t *testing.T) {
	city := PersonMapPlace{City: "Example City", Region: "Ontario", Country: "CA", Precision: PrecisionCity, Lat: 41, Lon: -73}
	address := city
	address.Address = "1 Example Lane"
	if !mapPlaceAncestor(city, address) {
		t.Fatal("the same canonical city point is also the address's city fallback")
	}
	address.Lat += 0.00001
	if mapPlaceAncestor(city, address) {
		t.Fatal("nearby coordinates do not prove city identity")
	}
	address.Lat = city.Lat
	address.Region = ""
	if mapPlaceAncestor(city, address) {
		t.Fatal("a missing region does not match an established region")
	}
}

func TestFocusedMapCitySuppressesProvinceAndCountryButKeepsSameNamedCity(t *testing.T) {
	city := LocationPlace{Label: "Example City", City: "Example City", Region: "Ontario", Country: "CA", Lat: 41, Lon: -73, cityID: 123}
	other := city
	other.Region, other.Lat, other.cityID = "Quebec", 44, 456
	province := LocationPlace{Label: "Example Province", Region: "ON", Country: "CA", Lat: 42, Lon: -73}
	country := LocationPlace{Label: "Example Country", Country: "CA", Lat: 43, Lon: -73}
	candidate := func(p LocationPlace, precision, evidence string) ScoredCandidate {
		return ScoredCandidate{LocationCandidate: LocationCandidate{Place: p, Precision: precision, Evidence: evidence}}
	}
	places := focusedMapPlaces(&PersonLocation{Place: city, Precision: PrecisionCity, Candidates: []ScoredCandidate{
		candidate(province, PrecisionRegion, "Province evidence"),
		candidate(country, PrecisionCountry, "Country evidence"),
	}}, []LocationCandidate{candidate(other, PrecisionCity, "Other city evidence").LocationCandidate})
	if len(places) != 4 || !places[1].RedundantMarker || !places[2].RedundantMarker ||
		places[0].RedundantMarker || places[3].RedundantMarker || places[0].ID == places[3].ID {
		t.Fatalf("unexpected hierarchy for distinct cities: %+v", places)
	}
	if len(places[0].SupportingEvidence) != 2 || len(places[3].SupportingEvidence) != 1 {
		t.Fatalf("expected province and country evidence for first city, country only for second: %+v", places)
	}
}
