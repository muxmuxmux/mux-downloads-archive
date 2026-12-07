package people

import (
	"testing"

	"most/core/store"
)

// nameLinkConv puts identities into a conversation of the given kind.
func nameLinkConv(f *fixture, native, kind string, members ...int64) {
	f.t.Helper()
	id, _, err := f.s.EnsureConversation(f.ctx, native, "whatsapp:421905000000", kind)
	if err != nil {
		f.t.Fatal(err)
	}
	for _, m := range members {
		if err = f.s.AddConversationIdentity(f.ctx, id, m); err != nil {
			f.t.Fatal(err)
		}
	}
}

// Two cards of one person (a SIM copy and a Google copy sharing a phone) still link a keyless
// Messenger identity of the name (people.md rule 3).
func TestNameLinkDuplicateCardsOfOnePerson(t *testing.T) {
	f := newFixture(t)
	c1 := f.ident("androidcontacts", "device/1", "Jan Novak", "phone:+421905000103")
	f.ident("androidcontacts", "device/2", "Ján Novák", "phone:+421905000103")
	ms := f.ident("messenger", "100001", "Ján Novák")
	nameLinkConv(f, "!m", "dm", ms)
	f.recompute()
	if f.personOf(c1) != f.personOf(ms) {
		t.Fatalf("Messenger identity not linked to the duplicated card: %v", f.groups())
	}
}

// Two cards of the name that are different people still link nobody.
func TestNameLinkTwoPeopleSameNameLinksNobody(t *testing.T) {
	f := newFixture(t)
	c1 := f.ident("androidcontacts", "device/1", "Jan Novak", "phone:+421905000103")
	c2 := f.ident("androidcontacts", "device/2", "Ján Novák", "phone:+421905000104")
	ms := f.ident("messenger", "100001", "Ján Novák")
	nameLinkConv(f, "!m", "dm", ms)
	f.recompute()
	if f.personOf(ms) == f.personOf(c1) || f.personOf(ms) == f.personOf(c2) || f.personOf(c1) == f.personOf(c2) {
		t.Fatalf("ambiguous name linked: %v", f.groups())
	}
}

// A WhatsApp privacy ID with no phone pairing joins the person whose phone identity and card carry
// the name, instead of standing alone.
func TestNameLinkUnpairedLIDJoinsCardPerson(t *testing.T) {
	f := newFixture(t)
	card := f.ident("androidcontacts", "device/1", "Bob Kral", "phone:+421905000105")
	pn := f.ident("whatsapp", "421905000105", "Bob Kral", "phone:+421905000105")
	lid := f.ident("whatsapp", "lid-987654321", "Bob Kral")
	nameLinkConv(f, "!pn", "dm", pn)
	nameLinkConv(f, "!grp", "group", lid)
	f.recompute()
	if f.personOf(lid) != f.personOf(card) || f.personOf(pn) != f.personOf(card) {
		t.Fatalf("unpaired LID not joined: %v", f.groups())
	}
}

// A namesake on WhatsApp with a number of their own never joins a card whose person already holds
// a WhatsApp identity of the name.
func TestNameLinkNamesakeWithOwnNumberStaysApart(t *testing.T) {
	f := newFixture(t)
	card := f.ident("androidcontacts", "device/1", "Bob Kral", "phone:+421905000105")
	f.ident("whatsapp", "421905000105", "Bob Kral", "phone:+421905000105")
	other := f.ident("whatsapp", "421905000199", "Bob Kral", "phone:+421905000199")
	nameLinkConv(f, "!o", "dm", other)
	f.recompute()
	if f.personOf(other) == f.personOf(card) {
		t.Fatalf("namesake with own number linked: %v", f.groups())
	}
}

// With no card, an unpaired LID of the same name is at least suggested with the phone identity.
func TestUnpairedLIDSuggestedWithPhoneIdentity(t *testing.T) {
	f := newFixture(t)
	pn := f.ident("whatsapp", "421905000105", "Bob Kral", "phone:+421905000105")
	lid := f.ident("whatsapp", "lid-987654321", "Bob Kral")
	nameLinkConv(f, "!pn", "dm", pn)
	nameLinkConv(f, "!grp", "group", lid)
	f.recompute()
	if f.personOf(lid) == f.personOf(pn) {
		t.Fatalf("auto-joined without a card: %v", f.groups())
	}
	a, b := f.personOf(pn), f.personOf(lid)
	for _, s := range f.e.Suggestions() {
		if (s.PersonIDs[0] == a && s.PersonIDs[1] == b) || (s.PersonIDs[0] == b && s.PersonIDs[1] == a) {
			return
		}
	}
	t.Fatalf("no suggestion between the phone and LID identities: %+v", f.e.Suggestions())
}

// The user's own card never pulls a namesake into the self person by name.
func TestNameLinkNeverJoinsSelf(t *testing.T) {
	f := newFixture(t)
	if err := f.s.UpsertAccount(f.ctx, &store.Account{ID: "whatsapp:421905000100", Kind: "chat", Network: "whatsapp", LoginID: "421905000100"}); err != nil {
		t.Fatal(err)
	}
	f.ident("whatsapp", "421905000100", "Jan Novak", "phone:+421905000100")
	f.ident("androidcontacts", "device/me", "Ján Novák", "phone:+421905000100")
	son := f.ident("messenger", "100009", "Ján Novák")
	nameLinkConv(f, "!son", "dm", son)
	f.recompute()
	if f.person(f.personOf(son)).IsSelf {
		t.Fatal("namesake merged into the self person by name")
	}
}
