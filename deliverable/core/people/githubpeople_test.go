package people

import (
	"testing"

	"most/core/store"
)

// TestGitHubCommitEmailLinks (github.md "Matching"): an email key the GitHub people pass gave a
// login links it to the Gmail sender and the contact card with that address (rule 1); a no-reply
// key links nobody.
func TestGitHubCommitEmailLinks(t *testing.T) {
	f := newFixture(t)
	bob := f.dirIdent("github:alice", store.OriginDirectory, "collaborator", "github", "bob", "Bob Example",
		[2]string{"github", "bob"}, [2]string{"email", "bob@example.com"})
	sender := f.ident("gmail", "bob@example.com", "Bob", "email:bob@example.com")
	card := f.ident("androidcontacts", "device/b", "Robert Example", "email:bob@example.com", "phone:+16135550142")
	carol := f.dirIdent("github:alice", store.OriginDirectory, "collaborator", "github", "carol", "Carol Example",
		[2]string{"email", "1234+carol@users.noreply.github.com"})
	other := f.ident("gmail", "1234+carol@users.noreply.github.com", "Carol")
	f.recompute()
	if f.personOf(bob) != f.personOf(sender) || f.personOf(bob) != f.personOf(card) {
		t.Fatal("the commit email did not link bob to his email and card")
	}
	if f.personOf(carol) == f.personOf(other) {
		t.Fatal("a no-reply address linked two identities")
	}
}

// TestGitHubNamesOnlySuggest (people.md rule 3, github.md "Matching"): a GitHub identity the
// people pass imported never links to a contact card by its full name alone; it is suggested.
func TestGitHubNamesOnlySuggest(t *testing.T) {
	f := newFixture(t)
	card := f.ident("androidcontacts", "device/d", "Dave Example", "phone:+16135550143")
	dave := f.dirIdent("github:alice", store.OriginDirectory, store.GitHubDiscussionRelation, "github", "dave", "Dave Example", [2]string{"github", "dave"})
	f.recompute()
	if f.personOf(card) == f.personOf(dave) {
		t.Fatal("a GitHub name linked to a card by itself")
	}
	if !f.suggested(card, dave) {
		t.Fatal("a co-contributor with the card's name is not suggested")
	}
	// A member of an organization alone is not someone the user knows: never suggested.
	f2 := newFixture(t)
	card2 := f2.ident("androidcontacts", "device/e", "Erin Example", "phone:+16135550144")
	erin := f2.dirIdent("github:alice", store.OriginDirectory, "org_member", "github", "erin", "Erin Example")
	f2.recompute()
	if f2.suggested(card2, erin) {
		t.Fatal("an organization member was suggested")
	}
}

// TestGitHubSocialSuggests (github.md "Matching"): a GitHub profile's X account that is an X
// identity's handle is suggested with its reason, never linked.
func TestGitHubSocialSuggests(t *testing.T) {
	f := newFixture(t)
	bob := f.dirIdent("github:alice", store.OriginDirectory, store.GitHubDiscussionRelation, "github", "bob", "bob", [2]string{"github", "bob"})
	if err := f.s.SetIdentityExtraField(f.ctx, bob, "github", map[string]any{"twitter": "Bob_Example",
		"social": []map[string]string{{"provider": "LINKEDIN", "url": "https://www.linkedin.com/in/bob-example"}}}); err != nil {
		t.Fatal(err)
	}
	x := f.chatIdent("x:me", "x", "991", "Robert")
	_ = f.s.SetIdentityHandle(f.ctx, x, "bob_example")
	f.groupConv("x:dm", "x:me", "dm", "", x)
	f.recompute()
	if f.personOf(bob) == f.personOf(x) {
		t.Fatal("a social account linked automatically")
	}
	found := false
	for _, s := range f.e.Suggestions() {
		pa, pb := f.personOf(bob), f.personOf(x)
		if (s.PersonIDs[0] == pa && s.PersonIDs[1] == pb || s.PersonIDs[0] == pb && s.PersonIDs[1] == pa) && s.Reason == "Same X account on GitHub" {
			found = true
		}
	}
	if !found {
		t.Fatalf("no social suggestion: %+v", f.e.Suggestions())
	}
	if err := f.s.SetSuggestionSettings(f.ctx, store.SuggestionSettings{PeopleMode: store.PeopleSuggestionsStrict, IncludePossibleGroups: true}); err != nil {
		t.Fatal(err)
	}
	if err := f.e.RefreshSuggestions(f.ctx); err != nil {
		t.Fatal(err)
	}
	if got := f.e.Suggestions(); len(got) != 1 || got[0].Reason != "Same X account on GitHub" {
		t.Fatalf("Stricter lost exact social evidence: %+v", got)
	}
	if CanonicalKey("https://www.linkedin.com/in/Bob-Example/") != "linkedin:bob-example" || CanonicalKey("reddit.com/u/bob") != "reddit:bob" || CanonicalKey("https://example.com/bob") != "" {
		t.Fatal("social URLs")
	}
}

// TestGitHubThreadAuthorStaysEngaged: a thread author the people pass also imports keeps the tier
// their items give them.
func TestGitHubThreadAuthorWithoutSharedEvidenceIsDiscovered(t *testing.T) {
	f := newFixture(t)
	bob := f.dirIdent("github:alice", store.OriginDirectory, "collaborator", "github", "bob", "Bob Example")
	conv, _, _ := f.s.EnsureConversation(f.ctx, "github:alice/example-org/api/issue/1", "github:alice", "thread")
	it := &store.Item{AccountID: "github:alice", ConversationID: conv, Kind: "github", NativeID: "gh1", TS: 1, SenderIdentityID: &bob}
	if _, err := f.s.InsertItem(f.ctx, it, false); err != nil {
		t.Fatal(err)
	}
	f.recompute()
	if got := f.tier(bob); got != TierDirectory {
		t.Fatalf("tier = %s", got)
	}
}
