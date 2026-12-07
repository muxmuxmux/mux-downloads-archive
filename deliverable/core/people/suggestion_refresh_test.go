package people

import (
	"testing"

	"most/core/store"
)

func TestRefreshSuggestionsUsesCommittedPeopleAndPreservesDecisions(t *testing.T) {
	f := newFixture(t)
	wa := f.chatIdent("whatsapp:1", "whatsapp", "16135550101", "Alice Stone")
	tg := f.chatIdent("telegram:1", "telegram", "200", "Álice Stone")
	weak := f.chatIdent("signal:1", "signal", "300", "Alice")
	f.recompute()
	if !f.suggested(wa, weak) || !f.suggested(wa, tg) {
		t.Fatal("Standard did not keep existing short and full name matches")
	}
	set := func(mode string) {
		t.Helper()
		if err := f.s.SetSuggestionSettings(f.ctx, store.SuggestionSettings{PeopleMode: mode, IncludePossibleGroups: true}); err != nil {
			t.Fatal(err)
		}
		if err := f.e.RefreshSuggestions(f.ctx); err != nil {
			t.Fatal(err)
		}
	}
	set(store.PeopleSuggestionsStrict)
	if f.suggested(wa, weak) || !f.suggested(wa, tg) {
		t.Fatal("Stricter did not keep just the normalized full-name evidence")
	}
	var matching *Suggestion
	for _, suggestion := range f.e.Suggestions() {
		if suggestion.PersonIDs[0] == f.personOf(wa) || suggestion.PersonIDs[1] == f.personOf(wa) {
			matching = suggestion
			break
		}
	}
	if matching == nil {
		t.Fatal("no exact name suggestion to dismiss")
	}
	if _, err := f.e.Dismiss(f.ctx, matching.ID); err != nil {
		t.Fatal(err)
	}
	beforeOps, err := loadOps(f.ctx, f.s.DB)
	if err != nil {
		t.Fatal(err)
	}
	set(store.PeopleSuggestionsStandard)
	if f.suggested(wa, tg) || !f.suggested(wa, weak) {
		t.Fatal("refresh lost the dismissal or failed to restore broader Standard candidates")
	}
	beforeWA, beforeTG := f.personOf(wa), f.personOf(tg)
	if beforeWA == beforeTG || beforeWA == 0 || beforeTG == 0 {
		t.Fatal("fixture needs two committed people")
	}
	if _, err := f.s.DB.ExecContext(f.ctx, `INSERT INTO most_identity_key (identity_id, type, value)
		VALUES (?, 'email', 'alice@example.com'), (?, 'email', 'alice@example.com')`, wa, tg); err != nil {
		t.Fatal(err)
	}
	if err = f.e.RefreshSuggestions(f.ctx); err != nil {
		t.Fatal(err)
	}
	if f.personOf(wa) != beforeWA || f.personOf(tg) != beforeTG {
		t.Fatal("refresh linked identities with a newly saved shared key")
	}
	afterOps, err := loadOps(f.ctx, f.s.DB)
	if err != nil || len(afterOps) != len(beforeOps) {
		t.Fatalf("refresh changed the merge decision log: %v", err)
	}
}
