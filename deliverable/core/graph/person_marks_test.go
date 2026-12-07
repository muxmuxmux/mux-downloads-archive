package graph

import (
	"testing"

	"most/core/store"
)

// People hidden or blocked in mux are left out of Graph like people hidden from Graph, but are not
// listed under Graph's own hidden people (people.md "Hide", graph.md "The user's word").
func TestMuxMarksHideFromGraph(t *testing.T) {
	for _, mark := range []string{store.MarkHidden, store.MarkBlocked} {
		t.Run(mark, func(t *testing.T) {
			f := newFixture(t)
			alice := f.person("Alice", "card", "androidcontacts/device/a")
			f.on()
			f.ingest(birthdayCard("a", "1988-11-25"))
			if n := len(f.cards(KindBirthday)); n != 1 {
				t.Fatalf("%d cards before the mark", n)
			}
			if err := f.st.MarkPerson(f.ctx, alice, mark); err != nil {
				t.Fatal(err)
			}
			if n := len(f.cards(KindBirthday)); n != 0 {
				t.Fatal("marked person still has a card")
			}
			if hidden, err := f.g.HiddenPeople(f.ctx); err != nil || len(hidden) != 0 {
				t.Fatalf("Graph's hidden list = %+v, %v", hidden, err)
			}
			if err := f.st.UnmarkPerson(f.ctx, alice, mark); err != nil {
				t.Fatal(err)
			}
			if n := len(f.cards(KindBirthday)); n != 1 {
				t.Fatal("undoing the mark did not bring the card back")
			}
		})
	}
}

func TestForgetIdentitiesDeletesClaims(t *testing.T) {
	f := newFixture(t)
	f.person("Alice", "card", "androidcontacts/device/a")
	f.on()
	f.ingest(birthdayCard("a", "1988-11-25"))
	if f.count(`SELECT COUNT(*) FROM g_entity WHERE type = 'identity' AND key = 'androidcontacts/device/a'`) != 1 {
		t.Fatal("no entity to forget")
	}
	if err := f.g.ForgetIdentities(f.ctx, []string{"androidcontacts/device/a"}); err != nil {
		t.Fatal(err)
	}
	if n := f.count(`SELECT COUNT(*) FROM g_entity WHERE type = 'identity' AND key = 'androidcontacts/device/a'`); n != 0 {
		t.Fatalf("entity left: %d", n)
	}
	if n := len(f.cards(KindBirthday)); n != 0 {
		t.Fatal("forgotten identity still has a card")
	}
}
