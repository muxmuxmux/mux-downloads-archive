package graph

import "testing"

// TestPlaces: people grouped by the city on their card, case-folded, filtered by a query.
func TestPlaces(t *testing.T) {
	f := newFixture(t)
	f.person("Sofia", "card", "androidcontacts/device/a")
	f.person("Dave", "card", "androidcontacts/device/b")
	f.person("Adam", "card", "androidcontacts/device/c")
	f.on()
	f.ingest(ContactCard{NativeID: "device/a", Addresses: []CardAddress{{City: "Lisbon", Country: "Portugal"}}},
		ContactCard{NativeID: "device/b", Addresses: []CardAddress{{City: "lisbon ", Country: "portugal", Formatted: "Rua 1"}}},
		ContactCard{NativeID: "device/c", Addresses: []CardAddress{{City: "Toronto", Country: "Canada"}}})
	res, err := f.g.Places(f.ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Places) != 2 || len(res.Places[0].People) != 2 {
		t.Fatalf("places %+v", res.Places)
	}
	if res.Places[0].People[0].Person.Name != "Dave" || res.Places[0].People[0].Address != "Rua 1" {
		t.Fatalf("people %+v", res.Places[0].People)
	}
	res, _ = f.g.Places(f.ctx, "canada")
	if len(res.Places) != 1 || res.Places[0].City != "Toronto" {
		t.Fatalf("query %+v", res.Places)
	}
	// A hidden person leaves their place.
	if err = f.g.HidePerson(f.ctx, res.Places[0].People[0].Person.ID); err != nil {
		t.Fatal(err)
	}
	if res, _ = f.g.Places(f.ctx, "canada"); len(res.Places) != 0 {
		t.Fatalf("hidden person still placed %+v", res.Places)
	}
}
