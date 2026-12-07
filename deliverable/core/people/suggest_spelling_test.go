package people

import (
	"context"
	"testing"
	"time"

	"most/core/store"
)

func TestNameSpellingSuggestionIsManualAndNeedsKnownPeopleAndAnchor(t *testing.T) {
	f := newFixture(t)
	a := f.chatIdent("telegram:one", "telegram", "alice", "Nadja Ford")
	b := f.chatIdent("whatsapp:one", "whatsapp", "16135550101", "Ndaja Ford")
	unanchored := f.chatIdent("slack:one", "slack", "slack-user", "Nadja")
	twoEdits := f.chatIdent("messenger:one", "messenger", "messenger-user", "Nadia Frod")
	unknown := f.dirIdent("linkedin:one", store.OriginSearch, "", "linkedin", "linkedin-user", "Nadia Ford")
	weak := f.dirIdent("slack:one", store.OriginDirectory, "member", "slack", "slack-member", "Nadia Ford")
	f.recompute()
	if f.personOf(a) == f.personOf(b) || !f.suggested(a, b) {
		t.Fatal("one transposition on a known multiword name must remain a manual proposal")
	}
	for _, identity := range []int64{unanchored, twoEdits, unknown, weak} {
		// The existing one-word literal proposal may cover the anchored Nadja itself.
		// Neither of the two possible contacts should acquire a spelling proposal to this identity.
		for _, p := range f.e.Suggestions() {
			if p.Reason == "Similar name spelling" && (p.PersonIDs[0] == f.personOf(identity) || p.PersonIDs[1] == f.personOf(identity)) {
				t.Fatalf("insufficient evidence produced a spelling proposal: %+v", p)
			}
		}
	}
	for _, s := range f.e.Suggestions() {
		if s.Reason == "Similar name spelling" && s.Score >= 0 {
			t.Fatal("spelling proposal outranked stronger evidence")
		}
	}
	setMode := func(mode string) {
		t.Helper()
		if err := f.s.SetSuggestionSettings(f.ctx, store.SuggestionSettings{
			PeopleMode: mode, IncludePossibleGroups: true,
		}); err != nil {
			t.Fatal(err)
		}
		if err := f.e.RefreshSuggestions(f.ctx); err != nil {
			t.Fatal(err)
		}
	}
	setMode(store.PeopleSuggestionsStrict)
	if f.suggested(a, b) {
		t.Fatal("Stricter accepted a spelling-only suggestion")
	}
	setMode(store.PeopleSuggestionsStandard)
	for _, s := range f.e.Suggestions() {
		if s.Reason == "Similar name spelling" {
			if _, err := f.e.Dismiss(f.ctx, s.ID); err != nil {
				t.Fatal(err)
			}
		}
	}
	f.recompute()
	if f.suggested(a, b) {
		t.Fatal("dismissed spelling suggestion reappeared")
	}
	merged, _, err := f.e.Merge(f.ctx, nil, []int64{a, b})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.e.Split(f.ctx, merged, []int64{b}); err != nil {
		t.Fatal(err)
	}
	f.recompute()
	if f.personOf(a) == f.personOf(b) || f.suggested(a, b) {
		t.Fatal("spelling matched a manual split")
	}
}

func TestNameSpellingDoesNotCrowdOutPhotoSuggestion(t *testing.T) {
	f := newFixture(t)
	raw := encodeAvatar(t, avatarScene(186, 0), 0)
	hash := avatarTestHash(raw)
	index := NewAvatarIndex(func(context.Context, string, int64) ([]byte, error) { return raw, nil })
	f.e.AvatarIndex = index

	a := f.chatIdent("telegram:one", "telegram", "first", "Nadja Vega")
	b := f.chatIdent("whatsapp:one", "whatsapp", "16135550101", "Boris Sample")
	for _, id := range []int64{a, b} {
		if err := f.s.SetIdentityAvatar(f.ctx, id, "mxc://most.local/"+hash); err != nil {
			t.Fatal(err)
		}
	}
	for _, variant := range []string{"Ndaja Vega", "Nadia Vega", "Nadya Vega", "Nadjaa Vega"} {
		f.chatIdent("signal:one", "signal", variant, variant)
	}
	f.recompute()
	if f.suggested(a, b) {
		t.Fatal("unindexed photos created a proposal")
	}
	if _, pending := index.Work(f.ctx, 16, time.Second); pending {
		t.Fatal("the two-owner image fixture remained pending")
	}
	if err := f.e.RefreshSuggestions(f.ctx); err != nil {
		t.Fatal(err)
	}
	if !f.suggested(a, b) {
		t.Fatal("lower-ranked spelling pairs crowded a valid picture suggestion out")
	}
}
