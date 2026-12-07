package people

import (
	"testing"

	"most/core/store"
)

// Hidden and blocked people stay out of people search and merge suggestions (people.md "Hide").
func TestMarkedPeopleLeaveSearchAndSuggestions(t *testing.T) {
	for _, mark := range []string{store.MarkHidden, store.MarkBlocked} {
		t.Run(mark, func(t *testing.T) {
			f := newFixture(t)
			msgr := f.chatIdent("messenger:me", "messenger", "100", "Alice Example")
			f.chatIdent("telegram:me", "telegram", "200", "Alice Example")
			f.recompute()
			if n := len(f.e.Suggestions()); n != 1 {
				t.Fatalf("suggestions before the mark = %d", n)
			}
			found, err := f.e.Search(f.ctx, "Alice", 10)
			if err != nil || len(found) != 2 {
				t.Fatalf("search before the mark = %d, %v", len(found), err)
			}
			marked := f.personOf(msgr)
			if err = f.s.MarkPerson(f.ctx, marked, mark); err != nil {
				t.Fatal(err)
			}
			f.recompute()
			if n := len(f.e.Suggestions()); n != 0 {
				t.Fatalf("suggestions with a %s person = %d", mark, n)
			}
			found, err = f.e.Search(f.ctx, "Alice", 10)
			if err != nil || len(found) != 1 || found[0].ID == marked {
				t.Fatalf("search with a %s person = %+v, %v", mark, found, err)
			}
			browse, err := f.e.SearchFiltered(f.ctx, "", 10, false, func(*PersonSummary) (bool, error) { return true, nil })
			if err != nil {
				t.Fatal(err)
			}
			for _, p := range browse {
				if p.ID == marked {
					t.Fatal("browsing lists the marked person")
				}
			}
			if err = f.s.UnmarkPerson(f.ctx, marked, mark); err != nil {
				t.Fatal(err)
			}
			if found, _ = f.e.Search(f.ctx, "Alice", 10); len(found) != 2 {
				t.Fatalf("search after undo = %d", len(found))
			}
		})
	}
}
