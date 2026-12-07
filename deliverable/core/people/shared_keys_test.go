package people

import (
	"testing"

	"most/core/store"
)

func sharedConv(f *fixture, native string, members ...int64) {
	f.t.Helper()
	id, _, err := f.s.EnsureConversation(f.ctx, native, "whatsapp:421905000000", "dm")
	if err != nil {
		f.t.Fatal(err)
	}
	for _, m := range members {
		if err = f.s.AddConversationIdentity(f.ctx, id, m); err != nil {
			f.t.Fatal(err)
		}
	}
}

// A household landline on two cards keeps the two people apart (people.md "Shared numbers and
// addresses").
func TestSharedLandlineKeepsFamilyApart(t *testing.T) {
	f := newFixture(t)
	mom := f.ident("androidcontacts", "device/mom", "Alice Novak", "phone:+421905000101", "phone:+421212345678")
	dad := f.ident("androidcontacts", "device/dad", "Bob Novak", "phone:+421905000102", "phone:+421212345678")
	waMom := f.ident("whatsapp", "421905000101", "Alice", "phone:+421905000101")
	waDad := f.ident("whatsapp", "421905000102", "Bob", "phone:+421905000102")
	sharedConv(f, "!a", waMom)
	sharedConv(f, "!b", waDad)
	f.recompute()
	if f.personOf(mom) == f.personOf(dad) {
		t.Fatalf("shared landline merged two people: %v", f.groups())
	}
	if f.personOf(mom) != f.personOf(waMom) || f.personOf(dad) != f.personOf(waDad) {
		t.Fatalf("own numbers no longer join: %v", f.groups())
	}
}

// A caller on the shared landline joins the card whose name they carry; an unnamed one stays apart
// and is suggested with each card.
func TestSharedLandlineCallers(t *testing.T) {
	f := newFixture(t)
	mom := f.ident("androidcontacts", "device/mom", "Alice Novak", "phone:+421212345678")
	dad := f.ident("androidcontacts", "device/dad", "Bob Novak", "phone:+421212345678")
	named := f.ident("androidcalllog", "+421212345678", "Alice Novak", "phone:+421212345678")
	sharedConv(f, "!call", named)
	f.recompute()
	if f.personOf(named) != f.personOf(mom) || f.personOf(dad) == f.personOf(mom) {
		t.Fatalf("named caller: %v", f.groups())
	}

	g := newFixture(t)
	mom = g.ident("androidcontacts", "device/mom", "Alice Novak", "phone:+421212345678")
	dad = g.ident("androidcontacts", "device/dad", "Bob Novak", "phone:+421212345678")
	home := g.ident("whatsapp", "421212345678", "Home", "phone:+421212345678")
	sharedConv(g, "!home", home)
	g.recompute()
	if g.personOf(home) == g.personOf(mom) || g.personOf(home) == g.personOf(dad) {
		t.Fatalf("unnamed holder joined a card: %v", g.groups())
	}
	got := map[int64]string{}
	for _, s := range g.e.Suggestions() {
		for _, p := range s.PersonIDs {
			if p != g.personOf(home) {
				got[p] = s.Reason
			}
		}
	}
	if got[g.personOf(mom)] != "Shared number in your contacts" || got[g.personOf(dad)] != "Shared number in your contacts" {
		t.Fatalf("suggestions %+v", g.e.Suggestions())
	}
}

// Two cards of one person under one name still join through the number they share.
func TestSharedKeySameNameCardsJoin(t *testing.T) {
	f := newFixture(t)
	sim := f.ident("androidcontacts", "device/sim", "Alice Novak", "phone:+421212345678")
	google := f.ident("androidcontacts", "device/google", "Alice Novák", "phone:+421212345678")
	f.ident("androidcontacts", "device/dad", "Bob Novak", "phone:+421212345678")
	f.recompute()
	if f.personOf(sim) != f.personOf(google) {
		t.Fatalf("duplicate cards split: %v", f.groups())
	}
}

// The user's own card joins the self person through the user's own number only; the spouse who
// shares the home landline stays her own person (people.md "Your own card").
func TestOwnCardDoesNotAbsorbHousehold(t *testing.T) {
	f := newFixture(t)
	if err := f.s.UpsertAccount(f.ctx, &store.Account{ID: "whatsapp:421905000100", Kind: "chat", Network: "whatsapp", LoginID: "421905000100"}); err != nil {
		t.Fatal(err)
	}
	f.ident("whatsapp", "421905000100", "Me", "phone:+421905000100")
	me := f.ident("androidcontacts", "device/me", "Jan Novak", "phone:+421905000100", "phone:+421212345678")
	wife := f.ident("androidcontacts", "device/wife", "Alice Novak", "phone:+421905000101", "phone:+421212345678")
	waWife := f.ident("whatsapp", "421905000101", "Alice", "phone:+421905000101")
	home := f.ident("androidcalllog", "+421212345678", "Home", "phone:+421212345678")
	sharedConv(f, "!w", waWife)
	sharedConv(f, "!h", home)
	f.recompute()
	if !f.person(f.personOf(me)).IsSelf {
		t.Fatal("own card left the self person")
	}
	if f.person(f.personOf(wife)).IsSelf || f.person(f.personOf(waWife)).IsSelf || f.person(f.personOf(home)).IsSelf {
		t.Fatalf("household pulled into self: %v", f.groups())
	}
}

// A landline only on the user's own card pulls nobody into the self person either, and the caller
// on it is offered under Is this you?.
func TestOwnCardOtherNumberIsACandidate(t *testing.T) {
	f := newFixture(t)
	if err := f.s.UpsertAccount(f.ctx, &store.Account{ID: "whatsapp:421905000100", Kind: "chat", Network: "whatsapp", LoginID: "421905000100"}); err != nil {
		t.Fatal(err)
	}
	f.ident("whatsapp", "421905000100", "Me", "phone:+421905000100")
	f.ident("androidcontacts", "device/me", "Jan Novak", "phone:+421905000100", "phone:+421212345678")
	home := f.ident("androidcalllog", "+421212345678", "Home", "phone:+421212345678")
	sharedConv(f, "!h", home)
	f.recompute()
	if f.person(f.personOf(home)).IsSelf {
		t.Fatal("caller on the own card's landline pulled into self")
	}
	cands, err := f.e.SelfCandidates(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cands {
		if c.IdentityID == home {
			return
		}
	}
	t.Fatalf("landline caller not offered under Is this you?: %+v", cands)
}
