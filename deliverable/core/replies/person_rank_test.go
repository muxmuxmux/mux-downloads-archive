package replies

import "testing"

func TestPersonalWeightAddsCandidateOnceAndHonorsLanguageAndSuppression(t *testing.T) {
	m := rankBank().Model()
	norm := func(text string) string { return Canonical(Key(text)) }
	opt := Options{N: 1, Show: 5, PersonalUses: map[string]int{
		norm("Yes"): 20, norm("No"): 10, norm("Áno"): 20,
	}}
	in := Incoming{Text: "Are you coming tonight?", Lang: "en", TS: t0}
	got := m.Rank(in, Context{}, t0, opt)
	if len(got) == 0 || got[0].Text != "Yes" || !has(got, "No") || has(got, "Áno") {
		t.Fatalf("personal ranked shortlist: %v", texts(got))
	}
	seen := map[string]bool{}
	for _, sugg := range got {
		if seen[sugg.Norm] {
			t.Fatalf("duplicate candidate: %v", texts(got))
		}
		seen[sugg.Norm] = true
	}
	for _, group := range m.Groups {
		if group.Norm == norm("No") {
			group.Suppressed = true
		}
	}
	if got := m.Rank(in, Context{}, t0, opt); has(got, "No") {
		t.Fatalf("deleted candidate reappeared: %v", texts(got))
	}
}
