package geo

import "testing"

func TestLocateInKeepsToTheCountry(t *testing.T) {
	// A Slovak small town the gazetteer does not hold never matches a namesake abroad.
	if p, cc, ok := LocateIn("Hlavná 12, 059 01 Zzyzxovce", "SK"); ok || cc != "SK" {
		t.Fatalf("small town placed at %+v (%s)", p, cc)
	}
	if p, cc, ok := LocateIn("Hlavná 12, 059 01 Zzyzxovce, Slovensko", ""); ok || cc != "SK" {
		t.Fatalf("country part ignored: %+v %q", p, cc)
	}
	if p, _, ok := LocateIn("Hlavná 12, 040 01 Košice", "SK"); !ok || p.Country != "SK" {
		t.Fatalf("Košice not found: %+v", p)
	}
	if p, ok := Locate("Café X, Rua Y 3, 1200-1 Lisboa, Portugal"); !ok || p.Country != "PT" {
		t.Fatalf("Lisbon not found: %+v", p)
	}
	if p, ok := Locate("040 01 Košice, Slovensko"); !ok || p.Country != "SK" {
		t.Fatalf("one-part city with postcode not found: %+v", p)
	}
}

func TestLocateSkipsStreetsAndShortWords(t *testing.T) {
	if p, ok := Locate("12 Paris Road, Zzyzxville"); ok {
		t.Fatalf("street name read as a city: %+v", p)
	}
	for _, s := range []string{"Zzyzx St", "Zzyzx Rue", "Zzyzx Ban"} {
		if p, ok := Locate(s); ok {
			t.Fatalf("%q matched %+v", s, p)
		}
	}
	if p, ok := Locate("Lisboa"); !ok || p.Country != "PT" {
		t.Fatalf("plain city lost: %+v", p)
	}
}
