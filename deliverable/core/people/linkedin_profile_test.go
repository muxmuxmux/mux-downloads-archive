package people

import (
	"fmt"
	"strings"
	"testing"

	"most/core/store"
)

const (
	liAccount   = "linkedin:alice-fixture"
	liOther     = "linkedin:other-fixture"
	liProfileIn = "https://www.linkedin.com/in/"
)

// importConnections imports LinkedIn connections for an account, each as {native suffix, name,
// profile slug}.
func (f *fixture) importConnections(owner string, rows ...[3]string) map[string]int64 {
	f.t.Helper()
	if err := f.s.UpsertAccount(f.ctx, &store.Account{ID: owner, Network: "linkedin", Kind: "chat"}); err != nil {
		f.t.Fatal(err)
	}
	entries := make([]store.DirectoryEntry, len(rows))
	for i, r := range rows {
		entries[i] = store.DirectoryEntry{Network: "linkedin", NativeID: "owner/" + owner + "/" + r[0], Name: r[1],
			Relation: "connection", Extra: map[string]string{"export_url": liProfileIn + r[2]}}
	}
	receipt := store.LinkedInArchiveReceipt{ContentHash: strings.Repeat("c", 64)}
	if _, _, err := f.s.ReplaceLinkedInArchive(f.ctx, owner, entries, nil, nil, receipt); err != nil {
		f.t.Fatal(err)
	}
	out := map[string]int64{}
	for _, r := range rows {
		var id int64
		if err := f.s.DB.QueryRow(`SELECT id FROM most_identity WHERE native_id = ?`, "owner/"+owner+"/"+r[0]).Scan(&id); err != nil {
			f.t.Fatal(err)
		}
		out[r[0]] = id
	}
	return out
}

// liveProfile is a live LinkedIn identity known from a search or lookup, with an optional handle.
func (f *fixture) liveProfile(account, origin, memberID, name, handle string) int64 {
	f.t.Helper()
	id := f.dirIdent(account, origin, "", "linkedin", memberID, name)
	if handle != "" {
		if err := f.s.SetIdentityHandle(f.ctx, id, handle); err != nil {
			f.t.Fatal(err)
		}
	}
	return id
}

func TestLinkedInPublicSlugLinksLiveProfileToImportedConnection(t *testing.T) {
	f := newFixture(t)
	imported := f.importConnections(liAccount,
		[3]string{"bob", "Bob Example", "bob-example-1a2b"},
		[3]string{"carol-1", "Carol Example", "carol-shared"},
		[3]string{"carol-2", "Carol Sample", "carol-shared"},
		[3]string{"dave", "Dave Example", "ACoAADave1"},
	)
	other := f.importConnections(liOther, [3]string{"bob", "Bob Example", "bob-example-1a2b"})
	bob := f.liveProfile(liAccount, store.OriginSearch, "ACoAABob1", "Bob Example", "Bob-Example-1A2B")
	carol := f.liveProfile(liAccount, store.OriginSearch, "ACoAACarol1", "Carol Example", "carol-shared")
	// A handle that is only the member ID is not a public slug.
	dave := f.liveProfile(liAccount, store.OriginSearch, "ACoAADave1", "Dave Example", "ACoAADave1")
	f.recompute()

	if f.personOf(bob) != f.personOf(imported["bob"]) {
		t.Fatal("the live profile did not join the imported connection with its public slug")
	}
	if f.personOf(bob) == f.personOf(other["bob"]) {
		t.Error("another account's import was linked")
	}
	if f.personOf(carol) == f.personOf(imported["carol-1"]) || f.personOf(carol) == f.personOf(imported["carol-2"]) {
		t.Error("a slug shared by two imported connections was linked")
	}
	if f.personOf(dave) == f.personOf(imported["dave"]) {
		t.Error("a member ID handle was linked as a public slug")
	}

	// A split pair is never re-linked by the slug.
	if _, _, err := f.e.Split(f.ctx, f.personOf(bob), []int64{bob}); err != nil {
		t.Fatal(err)
	}
	f.recompute()
	if f.personOf(bob) == f.personOf(imported["bob"]) {
		t.Error("the slug re-linked a split pair")
	}
}

// A first-degree LinkedIn connection that matches an existing contact is suggested, and the
// live search result for the same member joins that connection by its public slug. A LinkedIn
// member who is not a connection, with the same name, is never suggested or linked.
func TestLinkedInConnectionSuggestedAndNonConnectionNot(t *testing.T) {
	f := newFixture(t)
	card := f.ident("androidcontacts", "device/erin", "Erin", "phone:+16135550111")
	chat := f.chatIdent("whatsapp:1", "whatsapp", "16135550111", "Erin", "phone:+16135550111")
	imported := f.importConnections(liAccount, [3]string{"erin", "Erin Example", "erin-example"})
	connection := imported["erin"]
	// The live search result for the same member, and a namesake who is not a connection.
	live := f.liveProfile(liAccount, store.OriginSearch, "ACoAAErin1", "Erin Example", "erin-example")
	stranger := f.liveProfile(liAccount, store.OriginLookup, "ACoAAErin2", "Erin Example", "erin-example-other")
	f.recompute()

	if f.personOf(card) != f.personOf(chat) {
		t.Fatal("fixture contact did not form one person")
	}
	if !f.suggested(card, connection) {
		t.Error("the first-degree connection was not suggested against the contact")
	}
	if f.personOf(live) != f.personOf(connection) {
		t.Error("the live search result did not join the connection by its public slug")
	}
	if f.suggested(card, stranger) || f.personOf(stranger) == f.personOf(connection) || f.personOf(stranger) == f.personOf(card) {
		t.Error("a LinkedIn member who is not a connection was suggested or linked")
	}
	for _, s := range f.e.Suggestions() {
		pa, pb := s.PersonIDs[0], s.PersonIDs[1]
		if p := f.personOf(stranger); pa == p || pb == p {
			t.Errorf("the non-connection takes part in a suggestion: %q", s.Reason)
		}
	}

	// Once the user merges the suggestion, the live result follows the connection into the contact.
	if _, _, err := f.e.Merge(f.ctx, []int64{f.personOf(card), f.personOf(connection)}, nil); err != nil {
		t.Fatal(err)
	}
	f.recompute()
	if f.personOf(live) != f.personOf(card) {
		t.Error("the live search result did not follow its connection into the contact")
	}
	if f.personOf(stranger) == f.personOf(card) {
		t.Error("the non-connection was merged into the contact")
	}
}

// A LinkedIn chat participant whom LinkedIn reports as a first-degree connection counts as a
// connection, so they can be suggested against the user's contact even when the only chat is a
// group too big to count; another participant of the same group cannot.
func TestLinkedInFirstDegreeParticipantCountsAsConnection(t *testing.T) {
	f := newFixture(t)
	card := f.ident("androidcontacts", "device/erin", "Erin Example", "phone:+16135550111")
	chat := f.chatIdent("whatsapp:1", "whatsapp", "16135550111", "Erin Example", "phone:+16135550111")
	members := []int64{}
	connection := f.chatIdent(liAccount, "linkedin", "ACoAAErin1", "Erin Example")
	stranger := f.chatIdent(liAccount, "linkedin", "ACoAAErin2", "Erin Example")
	members = append(members, connection, stranger)
	for i := range 60 {
		members = append(members, f.chatIdent(liAccount, "linkedin", fmt.Sprintf("ACoAAMember%d", i), fmt.Sprintf("Member %d Sample", i)))
	}
	f.groupConv("linkedin-big-group", liAccount, "group", "Big group", members...)
	if err := f.s.SetIdentityExtraField(f.ctx, connection, store.ConnectionDegreeField, 1); err != nil {
		t.Fatal(err)
	}
	f.recompute()
	if f.personOf(card) != f.personOf(chat) {
		t.Fatal("fixture contact did not form one person")
	}
	if !f.suggested(card, connection) {
		t.Error("the first-degree connection was not suggested against the contact")
	}
	if f.suggested(card, stranger) {
		t.Error("a group member who is not a connection was suggested")
	}
}
