package graph

import (
	"testing"
)

// Free text becomes a city, a region or a country (graph.md "Where people live").
func TestPlaceOfText(t *testing.T) {
	for _, c := range []struct{ text, precision, label, country string }{
		{"Ottawa, ON", PrecisionCity, "Ottawa", "CA"},
		{"Portland, OR", PrecisionCity, "Portland", "US"},
		{"Bratislava, Slovakia", PrecisionCity, "Bratislava", "SK"},
		{"Ontario", PrecisionRegion, "Ontario", "CA"},
		{"British Columbia, Canada", PrecisionRegion, "British Columbia", "CA"},
		{"Canada", PrecisionCountry, "Canada", "CA"},
		{"Slovakia", PrecisionCountry, "Slovakia", "SK"},
	} {
		p, prec, ok := PlaceOfText(c.text)
		if !ok || prec != c.precision || p.Label != c.label || p.Country != c.country {
			t.Errorf("%q: %+v %q %v, want %s %q in %s", c.text, p, prec, ok, c.precision, c.label, c.country)
		}
		if p.Lat == 0 && p.Lon == 0 {
			t.Errorf("%q: no point", c.text)
		}
	}
	if p, prec, ok := PlaceOfText("Earth, the internet"); ok {
		t.Log(p, prec)
		t.Error("nonsense placed")
	}
}

// An extractor's located_in claim is a candidate while its source is on, and only for a person
// Graph places.
func TestLocatedInClaimIsACandidate(t *testing.T) {
	f := newFixture(t)
	alice := f.person("Alice Example", "engaged", "gmail/alice@example.com")
	f.person("Dir Example", "directory", "slack/U1")
	db, err := f.g.conn(false)
	if err != nil {
		t.Fatal(err)
	}
	record := func(anchor string) {
		subject, err := ensureEntity(f.ctx, db, EntityIdentity, anchor, "")
		if err != nil {
			t.Fatal(err)
		}
		obs, _, err := addObservation(f.ctx, db, &Observation{Source: SourceTextEmail, SourceRef: "email/m1-" + anchor,
			ObservedTS: f.now.UnixMilli(), Extractor: "signature", ExtractorVersion: 1, Raw: map[string]any{"city": "Lisbon"}})
		if err != nil {
			t.Fatal(err)
		}
		pl, prec, _ := PlaceOfText("Lisbon, Portugal")
		if _, err = reconcileClaims(f.ctx, db, subject, SourceTextEmail, "email/m1-"+anchor, obs,
			[]newClaim{LocatedInClaim(pl, prec, 0.45, "In the signature of their email")}, f.now.UnixMilli()); err != nil {
			t.Fatal(err)
		}
	}
	record("gmail/alice@example.com")
	record("slack/U1")
	hidden, _ := f.g.hiddenAnchors(f.ctx)
	in, err := f.g.placeablePersons(f.ctx, hidden)
	if err != nil {
		t.Fatal(err)
	}
	all := f.g.locationCandidates(f.ctx, in)
	if len(all) != 1 || len(all[alice]) != 1 {
		t.Fatalf("candidates %+v", all)
	}
	c := all[alice][0]
	if c.Place.City != "Lisbon" || c.Precision != PrecisionCity || c.Certainty != 0.45 || c.Evidence != "In the signature of their email" ||
		c.Source != SourceTextEmail || TierOf(c.Certainty) != TierGuess {
		t.Fatalf("candidate %+v", c)
	}
	if err = f.g.SetSourceOn(f.ctx, SourceTextEmail, false); err != nil {
		t.Fatal(err)
	}
	if all = f.g.locationCandidates(f.ctx, in); len(all[alice]) != 0 {
		t.Fatalf("source off still gives %+v", all)
	}
}
