package graph

import "testing"

// Signature places become located_in candidates of the sender, their certainty rising with the
// emails they repeat in; a place no longer handed over and Forget both remove them.
func TestSignaturePlaces(t *testing.T) {
	f := newFixture(t)
	alice := f.person("Alice Example", "engaged", "gmail/alice@example.com")
	candidates := func() []LocationCandidate {
		hidden, _ := f.g.hiddenAnchors(f.ctx)
		in, err := f.g.placeablePersons(f.ctx, hidden)
		if err != nil {
			t.Fatal(err)
		}
		var out []LocationCandidate
		for _, c := range f.g.locationCandidates(f.ctx, in)[alice] {
			if c.Source == SourceSignatures {
				out = append(out, c)
			}
		}
		return out
	}
	changed, err := f.g.RecordSignaturePlaces(f.ctx, []SignaturePlace{{Address: "alice@example.com", Text: "Lisbon, Portugal", Emails: 1, LastTS: f.now.UnixMilli()}})
	if err != nil || !changed {
		t.Fatalf("record: %v %v", changed, err)
	}
	cs := candidates()
	if len(cs) != 1 || cs[0].Place.City != "Lisbon" || cs[0].Certainty != 0.45 || TierOf(cs[0].Certainty) != TierGuess {
		t.Fatalf("one email: %+v", cs)
	}
	if _, err = f.g.RecordSignaturePlaces(f.ctx, []SignaturePlace{{Address: "alice@example.com", Text: "Lisbon, Portugal", Emails: 5, LastTS: f.now.UnixMilli()}}); err != nil {
		t.Fatal(err)
	}
	cs = candidates()
	if len(cs) != 1 || cs[0].Certainty <= 0.45 || TierOf(cs[0].Certainty) != TierLikely {
		t.Fatalf("five emails: %+v", cs)
	}
	if SignatureCertainty(true, 50) >= 0.85 {
		t.Error("a signature alone made a place certain")
	}
	if _, err = f.g.RecordSignaturePlaces(f.ctx, nil); err != nil {
		t.Fatal(err)
	}
	if cs = candidates(); len(cs) != 0 {
		t.Fatalf("place kept after it was gone: %+v", cs)
	}
	if _, err = f.g.RecordSignaturePlaces(f.ctx, []SignaturePlace{{Address: "alice@example.com", Text: "Lisbon, Portugal", Emails: 2}}); err != nil {
		t.Fatal(err)
	}
	if err = f.g.Forget(f.ctx, SourceSignatures); err != nil {
		t.Fatal(err)
	}
	if cs = candidates(); len(cs) != 0 {
		t.Fatalf("forgotten place kept: %+v", cs)
	}
}
