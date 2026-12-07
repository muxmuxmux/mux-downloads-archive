package graph

import (
	"fmt"
	"testing"
)

// TestAddressKey (graph.md "Exact addresses"): the same address written a little differently has
// one key; a different address has another.
func TestAddressKey(t *testing.T) {
	a := AddressKey("12 Example Street\nSpringfield 12345,  Example Country")
	for _, same := range []string{
		"12 example street, springfield 12345, example country",
		"  12 Example   Street ;Springfield 12345\r\nExample Country ",
		"12 Example Street,, Springfield 12345, Example Country,",
	} {
		if AddressKey(same) != a {
			t.Errorf("%q has another key", same)
		}
	}
	if AddressKey("14 Example Street, Springfield 12345, Example Country") == a {
		t.Error("another house number has the same key")
	}
	if len(a) != 64 {
		t.Errorf("key %q is not a hex SHA-256", a)
	}
}

// TestGeocodeQuery: only an address with more than its city is looked up.
func TestGeocodeQuery(t *testing.T) {
	for _, c := range []struct {
		v    map[string]any
		want string
	}{
		{map[string]any{"formatted": "Rua Exemplo 1\nLisbon", "city": "Lisbon", "country": "Portugal"}, "Rua Exemplo 1, Lisbon"},
		{map[string]any{"formatted": "Lisbon, Portugal", "city": "Lisbon", "country": "Portugal"}, ""},
		{map[string]any{"formatted": "lisbon", "city": "Lisbon"}, ""},
		{map[string]any{"city": "Lisbon"}, ""},
		{map[string]any{"formatted": "1000-001 Lisbon", "city": "Lisbon"}, "1000-001 Lisbon"},
	} {
		if got := geocodeQuery(&claim{value: c.v}); got != c.want {
			t.Errorf("%v: %q, want %q", c.v, got, c.want)
		}
	}
}

// TestGeocodeFlow: off by default with nothing handed out; once on, each distinct address is
// handed out once, a result places the person exactly (the city groupings stay at the city), a
// changed address is looked up again and an unused result dropped, and off deletes every point.
func TestGeocodeFlow(t *testing.T) {
	f := newFixture(t)
	alice := f.person("Alice", "card", "androidcontacts/device/a")
	f.person("Bob", "card", "androidcontacts/device/b")
	f.person("Carol", "card", "androidcontacts/device/c")
	f.on()
	street := "Rua Exemplo 1, 1000-001 Lisbon, Portugal"
	bob := ContactCard{NativeID: "device/b", Addresses: []CardAddress{{Formatted: "rua exemplo 1\n1000-001 lisbon\nportugal", City: "Lisbon", Country: "Portugal"}}}
	carol := ContactCard{NativeID: "device/c", Addresses: []CardAddress{{City: "Lisbon", Country: "Portugal"}}}
	// Bob lives at Alice's address, written differently: one lookup for both. Carol's card has
	// only a city: never looked up.
	f.ingest(ContactCard{NativeID: "device/a", Addresses: []CardAddress{{Formatted: street, City: "Lisbon", Country: "Portugal"}}}, bob, carol)

	st := f.g.GeocodeState(f.ctx)
	if st.Enabled || st.Asked || st.Addresses != 1 || st.Pending != 1 {
		t.Fatalf("status before the answer %+v", st)
	}
	if p, _ := f.g.GeocodePending(f.ctx, 10); len(p) != 0 {
		t.Fatalf("addresses handed out while off: %d", len(p))
	}
	if err := f.g.GeocodePut(f.ctx, []GeocodeResult{{Key: AddressKey(street), Found: true, Lat: 38.7, Lon: -9.1}}); err != nil {
		t.Fatal(err)
	}
	if n := f.count(`SELECT COUNT(*) FROM g_geocode`); n != 0 {
		t.Fatalf("results kept while off: %d", n)
	}
	m, _ := f.g.Map(f.ctx)
	if m.Geocode.Addresses != 1 || m.Geocode.Asked || m.People[fmt.Sprint(alice)].Exact {
		t.Fatalf("map before the answer %+v", m.Geocode)
	}

	if err := f.g.AnswerGeocode(f.ctx, true); err != nil {
		t.Fatal(err)
	}
	p, err := f.g.GeocodePending(f.ctx, 10)
	if err != nil || len(p) != 1 || p[0].Key != AddressKey(street) || p[0].Address != street {
		t.Fatalf("pending %v %+v", err, p)
	}
	// A result for an address nobody has is ignored.
	if err = f.g.GeocodePut(f.ctx, []GeocodeResult{{Key: AddressKey("1 Nowhere Road"), Found: true, Lat: 1, Lon: 1},
		{Key: p[0].Key, Found: true, Lat: 38.7101234, Lon: -9.1401234}}); err != nil {
		t.Fatal(err)
	}
	if n := f.count(`SELECT COUNT(*) FROM g_geocode`); n != 1 {
		t.Fatalf("results kept: %d", n)
	}
	if p, _ = f.g.GeocodePending(f.ctx, 10); len(p) != 0 {
		t.Fatalf("looked up again: %+v", p)
	}
	st = f.g.GeocodeState(f.ctx)
	if !st.Enabled || !st.Asked || st.Found != 1 || st.Pending != 0 {
		t.Fatalf("status after %+v", st)
	}
	m, _ = f.g.Map(f.ctx)
	a := m.People[fmt.Sprint(alice)]
	// Full precision for a contact's own address; the city stays for the zoomed-out groupings.
	if !a.Exact || a.ExactLat != 38.7101234 || a.ExactLon != -9.1401234 || a.City != "Lisbon" || a.Lat == a.ExactLat {
		t.Fatalf("alice on the map %+v", a)
	}
	for _, c := range m.Bands[BandCity] {
		if c.Lat == 38.7101234 {
			t.Fatalf("city band moved to the exact point: %+v", c)
		}
	}

	// Alice moves: her new address is looked up; Bob keeps the old one, so its result stays.
	moved := ContactCard{NativeID: "device/a", Addresses: []CardAddress{{Formatted: "Rua Exemplo 9, Lisbon", City: "Lisbon", Country: "Portugal"}}}
	f.ingest(moved, bob, carol)
	p, _ = f.g.GeocodePending(f.ctx, 10)
	if len(p) != 1 || p[0].Key != AddressKey("Rua Exemplo 9, Lisbon") {
		t.Fatalf("pending after a move %+v", p)
	}
	if err = f.g.GeocodePut(f.ctx, []GeocodeResult{{Key: p[0].Key, Found: false}}); err != nil {
		t.Fatal(err)
	}
	m, _ = f.g.Map(f.ctx)
	if a = m.People[fmt.Sprint(alice)]; a.Exact || a.City != "Lisbon" {
		t.Fatalf("not found should stay at the city: %+v", a)
	}
	if p, _ = f.g.GeocodePending(f.ctx, 10); len(p) != 0 {
		t.Fatalf("a not-found address is looked up again: %+v", p)
	}
	// Bob's card goes: the old address's result is deleted at the next look.
	f.ingest(moved, carol)
	_, _ = f.g.GeocodePending(f.ctx, 10)
	if n := f.count(`SELECT COUNT(*) FROM g_geocode`); n != 1 {
		t.Fatalf("stale results kept: %d", n)
	}

	// Off deletes every result.
	if err = f.g.SetSourceOn(f.ctx, SourceGeocode, false); err != nil {
		t.Fatal(err)
	}
	if n := f.count(`SELECT COUNT(*) FROM g_geocode`); n != 0 {
		t.Fatalf("results kept after off: %d", n)
	}
	if st = f.g.GeocodeState(f.ctx); st.Enabled || !st.Asked {
		t.Fatalf("status after off %+v", st)
	}
}
