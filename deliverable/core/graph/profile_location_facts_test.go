package graph

import (
	"testing"

	"most/core/knowledge"
	"most/core/store"
)

// A location a connector reported as the profile.location fact places the person (graph.md "Where
// people live": "The location a LinkedIn identity carries, when a connector or import holds one").
func TestProfileLocationFactIsACandidate(t *testing.T) {
	f := newFixture(t)
	erin := f.person("Erin Example", "engaged", "linkedin/erin-example")
	if err := f.st.UpsertAccount(f.ctx, &store.Account{ID: "linkedin:me", Kind: "chat", Network: "linkedin"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.DB.Exec(`INSERT INTO most_identity_source (identity_id, account_id, origin, relation, first_seen, last_seen)
		SELECT id, 'linkedin:me', 'directory', 'connection', 1, 1 FROM most_identity WHERE network = 'linkedin'`); err != nil {
		t.Fatal(err)
	}
	if ok, err := f.st.RecordProviderProfile(f.ctx, "linkedin:me", "linkedin", "erin-example",
		[]knowledge.Fact{{Predicate: "profile.location", ValueType: "text", Value: "Lisbon, Portugal"}}); err != nil || !ok {
		t.Fatal("record", ok, err)
	}
	hidden, _ := f.g.hiddenAnchors(f.ctx)
	in, err := f.g.placeablePersons(f.ctx, hidden)
	if err != nil {
		t.Fatal(err)
	}
	c := f.g.locationCandidates(f.ctx, in)[erin]
	if len(c) != 1 || c[0].Kind != LocProfile || c[0].Place.City != "Lisbon" || TierOf(c[0].Certainty) != TierLikely {
		t.Fatalf("profile location fact: %+v", c)
	}
}
