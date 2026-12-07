package people

import (
	"fmt"
	"slices"
	"testing"
)

// suggestionIDs is the open suggestions' stable IDs, sorted.
func (f *fixture) suggestionIDs() []string {
	var ids []string
	for _, s := range f.e.Suggestions() {
		ids = append(ids, s.ID)
	}
	slices.Sort(ids)
	return ids
}

// Undo after a card's merge removes exactly the ops it wrote: the people, their links and names and
// the suggestions are as they were before (people.md "Suggestions").
func TestUndoCardMergeRestoresEverything(t *testing.T) {
	f := newFixture(t)
	alice := f.chatIdent("whatsapp:1", "whatsapp", "16135550101", "Alice Example", "phone:+16135550101")
	aliceTG := f.chatIdent("telegram:1", "telegram", "301", "Alice Example")
	aliceSignal := f.chatIdent("signal:1", "signal", "alice-signal", "Alice")
	f.recompute()
	groupsBefore, suggestionsBefore := f.groups(), f.suggestionIDs()
	nameBefore := f.person(f.personOf(alice)).DisplayName
	if len(suggestionsBefore) == 0 {
		t.Fatal("fixture: no suggestion to merge")
	}

	_, _, undo, err := f.e.MergeClusterOps(f.ctx, []int64{f.personOf(alice), f.personOf(aliceTG)}, []int64{f.personOf(aliceSignal)})
	if err != nil {
		t.Fatal(err)
	}
	if f.personOf(alice) != f.personOf(aliceTG) || len(undo) < 2 {
		t.Fatalf("merge did not happen or reported %d ops", len(undo))
	}
	if _, err = f.e.UndoOps(f.ctx, undo); err != nil {
		t.Fatal(err)
	}
	if got := f.groups(); !slices.Equal(got, groupsBefore) {
		t.Errorf("groups after undo = %v, want %v", got, groupsBefore)
	}
	if got := f.suggestionIDs(); !slices.Equal(got, suggestionsBefore) {
		t.Errorf("suggestions after undo = %v, want %v", got, suggestionsBefore)
	}
	if got := f.person(f.personOf(alice)).DisplayName; got != nameBefore {
		t.Errorf("name after undo = %q, want %q", got, nameBefore)
	}
	// The same ops cannot be undone twice.
	if _, err = f.e.UndoOps(f.ctx, undo); err == nil {
		t.Error("an undone change was undone again")
	}
}

func TestUndoRestoresEqualScoreClusterToItsPreviousRank(t *testing.T) {
	f := newFixture(t)
	alice := f.chatIdent("signal:1", "signal", "alice-signal", "Alice Example")
	for i, name := range []string{"Cameron Peak", "Lillian Stone", "Fernando Wood", "Amelia River"} {
		f.chatIdent("whatsapp:1", "whatsapp", fmt.Sprintf("1613555011%d", i), name)
		f.chatIdent("telegram:1", "telegram", fmt.Sprint(310+i), name)
	}
	// The later person already groups two identities, so the merge retains its row ID.
	other := f.chatIdent("telegram:1", "telegram", "319", "Alice Example", "phone:+16135550101")
	f.chatIdent("whatsapp:1", "whatsapp", "16135550101", "Alice Example", "phone:+16135550101")
	f.recompute()

	clusters, err := f.e.ClusterViews(f.ctx)
	if err != nil || len(clusters) != 5 || clusters[0].Title != "Alice Example" {
		t.Fatalf("fixture: expected Alice as the first of five clusters, got %#v (%v)", clusters, err)
	}
	want := clusters[0].ID
	_, _, undo, err := f.e.MergeClusterOps(f.ctx, []int64{f.personOf(alice), f.personOf(other)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.e.UndoOps(f.ctx, undo); err != nil {
		t.Fatal(err)
	}
	if f.personOf(alice) == f.personOf(other) {
		t.Fatal("undo left the people merged")
	}
	clusters, err = f.e.ClusterViews(f.ctx)
	if err != nil || len(clusters) != 5 {
		t.Fatalf("undo did not restore five clusters: %d (%v)", len(clusters), err)
	}
	if got := slices.IndexFunc(clusters, func(c *ClusterView) bool { return c.ID == want }); got != 0 {
		t.Errorf("restored cluster ranked %d, want 0", got)
	}
}

// Undo after a card's dismiss brings the suggestion back; other ops cannot be removed this way.
func TestUndoCardDismissAndRefuseOtherOps(t *testing.T) {
	f := newFixture(t)
	a := f.chatIdent("whatsapp:1", "whatsapp", "16135550102", "Bob Example", "phone:+16135550102")
	b := f.chatIdent("telegram:1", "telegram", "302", "Bob Example")
	f.recompute()
	before := f.suggestionIDs()
	if len(before) == 0 {
		t.Fatal("fixture: no suggestion to dismiss")
	}
	_, undo, err := f.e.DismissClusterOps(f.ctx, []int64{f.personOf(a), f.personOf(b)})
	if err != nil {
		t.Fatal(err)
	}
	if len(f.suggestionIDs()) != 0 {
		t.Fatal("dismiss left the suggestion")
	}
	if _, err = f.e.UndoOps(f.ctx, undo); err != nil {
		t.Fatal(err)
	}
	if got := f.suggestionIDs(); !slices.Equal(got, before) {
		t.Errorf("suggestions after undo = %v, want %v", got, before)
	}
	// A split is not a card action: it cannot be removed through undo.
	merged, _, err := f.e.Merge(f.ctx, []int64{f.personOf(a), f.personOf(b)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = f.e.Split(f.ctx, merged, []int64{b}); err != nil {
		t.Fatal(err)
	}
	ops, _ := f.e.Ops(f.ctx)
	last := ops[len(ops)-1]
	if last.Kind != OpSplit {
		t.Fatalf("last op = %s", last.Kind)
	}
	if _, err = f.e.UndoOps(f.ctx, []string{last.ID}); err == nil {
		t.Error("a split was removed through undo")
	}
}
