package people

import (
	"testing"

	"most/core/knowledge"
	"most/core/store"
)

// A link the user typed on their own contact card is verified: when it names exactly one
// identity's key, and only one card carries it, they join, for every network in the identifier table.
func TestContactCardLinkJoinsEachNetwork(t *testing.T) {
	cases := []struct {
		network, nativeID, handle, link string
	}{
		{"linkedin", "ACoAAErin1", "erin-example", "https://www.linkedin.com/in/erin-example/"},
		{"instagram", "178001", "erin.example", "instagram.com/erin.example"},
		{"x", "44001", "erinexample", "https://x.com/ErinExample"},
		{"github", "erin-example", "", "https://github.com/erin-example"},
		{"telegram", "5001", "erin_example", "https://t.me/erin_example"},
		{"messenger", "100001", "erin.example", "https://www.facebook.com/erin.example"},
		{"matrix", "@erin:example.org", "", "https://matrix.to/#/@erin:example.org"},
		{"xmpp", "erin@example.org", "", "xmpp:erin@example.org"},
	}
	for _, tc := range cases {
		t.Run(tc.network, func(t *testing.T) {
			f := newFixture(t)
			card := f.ident("androidcontacts", "device/erin", "Erin Card")
			if err := f.s.SetIdentityExtraField(f.ctx, card, store.DeviceContactDetailsField,
				[]store.ContactDetailValue{{Kind: "website", Value: tc.link}}); err != nil {
				t.Fatal(err)
			}
			// A different display name: only the link connects them.
			live := f.chatIdent(tc.network+":me", tc.network, tc.nativeID, "Someone Else")
			if tc.handle != "" {
				if err := f.s.SetIdentityHandle(f.ctx, live, tc.handle); err != nil {
					t.Fatal(err)
				}
			}
			f.recompute()
			if f.personOf(card) != f.personOf(live) {
				t.Fatal("a one-to-one link on the user's card did not join the identities")
			}
		})
	}
}

// The same link on two of the user's cards is not one to one: each is suggested, none joins. A
// pair the user split apart stays apart.
func TestContactCardLinkOnTwoCardsSuggests(t *testing.T) {
	f := newFixture(t)
	link := []store.ContactDetailValue{{Kind: "website", Value: "https://www.linkedin.com/in/erin-example"}}
	a := f.ident("androidcontacts", "device/erin-1", "Erin One")
	b := f.ident("androidcontacts", "device/erin-2", "Erin Two")
	_ = f.s.SetIdentityExtraField(f.ctx, a, store.DeviceContactDetailsField, link)
	_ = f.s.SetIdentityExtraField(f.ctx, b, store.DeviceContactDetailsField, link)
	live := f.chatIdent("linkedin:me", "linkedin", "ACoAAErin1", "Someone Else")
	_ = f.s.SetIdentityHandle(f.ctx, live, "erin-example")
	f.recompute()
	if f.personOf(a) == f.personOf(live) || f.personOf(b) == f.personOf(live) {
		t.Fatal("a link on two cards joined")
	}
	var reason string
	pa, pb := f.personOf(a), f.personOf(live)
	for _, s := range f.e.Suggestions() {
		if s.PersonIDs == [2]int64{pa, pb} || s.PersonIDs == [2]int64{pb, pa} {
			reason = s.Reason
		}
	}
	if reason != "LinkedIn profile on their contact card" {
		t.Errorf("reason = %q", reason)
	}

	g := newFixture(t)
	card := g.ident("androidcontacts", "device/erin", "Erin Card")
	_ = g.s.SetIdentityExtraField(g.ctx, card, store.DeviceContactDetailsField, link)
	joined := g.chatIdent("linkedin:me", "linkedin", "ACoAAErin1", "Someone Else")
	_ = g.s.SetIdentityHandle(g.ctx, joined, "erin-example")
	g.recompute()
	if _, _, err := g.e.Split(g.ctx, g.personOf(card), []int64{joined}); err != nil {
		t.Fatal(err)
	}
	g.recompute()
	if g.personOf(card) == g.personOf(joined) {
		t.Error("a card link re-joined a pair the user split")
	}
}

// A card link that names nobody, or another network's page, suggests nothing.
func TestContactCardUnrelatedLinkSuggestsNothing(t *testing.T) {
	f := newFixture(t)
	card := f.ident("androidcontacts", "device/erin", "Erin Card")
	_ = f.s.SetIdentityExtraField(f.ctx, card, store.DeviceContactDetailsField,
		[]store.ContactDetailValue{{Kind: "website", Value: "https://example.com/erin"}, {Kind: "website", Value: "https://www.linkedin.com/company/example"}})
	live := f.chatIdent("linkedin:me", "linkedin", "ACoAAErin1", "Someone Else")
	_ = f.s.SetIdentityHandle(f.ctx, live, "erin-example")
	f.recompute()
	if f.suggested(card, live) {
		t.Error("an unrelated link suggested a merge")
	}
}

// A profile link seen in at least two of a sender's email signatures suggests the merge with the
// identity it names; one the user marked not right does not.
func TestEmailSignatureLinkSuggests(t *testing.T) {
	f := newFixture(t)
	mail := f.ident("gmail", "erin@example.com", "Erin Mail", "email:erin@example.com")
	live := f.chatIdent("linkedin:me", "linkedin", "ACoAAErin1", "Someone Else")
	_ = f.s.SetIdentityHandle(f.ctx, live, "erin-example")
	other := f.chatIdent("x:me", "x", "44001", "Another Person")
	_ = f.s.SetIdentityHandle(f.ctx, other, "erinexample")
	_ = f.s.AddIdentitySource(f.ctx, mail, "gmail:me", store.OriginEmail, "", 0)
	for _, q := range []string{
		`INSERT INTO most_signature_field (address, type, value, base, count, first_ts, last_ts) VALUES ('erin@example.com', 'linkedin', 'https://www.linkedin.com/in/erin-example', 0.9, 3, 1, 2)`,
		`INSERT INTO most_signature_field (address, type, value, base, count, first_ts, last_ts) VALUES ('erin@example.com', 'x', 'https://x.com/erinexample', 0.9, 3, 1, 2)`,
		`INSERT INTO most_signature_decision (address, type, value, state, ts) VALUES ('erin@example.com', 'x', 'https://x.com/erinexample', 'rejected', 3)`,
	} {
		if _, err := f.s.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	f.recompute()
	var reason string
	pa, pb := f.personOf(mail), f.personOf(live)
	for _, s := range f.e.Suggestions() {
		if s.PersonIDs == [2]int64{pa, pb} || s.PersonIDs == [2]int64{pb, pa} {
			reason = s.Reason
		}
	}
	if reason != "LinkedIn profile in their email signature" {
		t.Errorf("reason = %q", reason)
	}
	if f.suggested(mail, other) {
		t.Error("a signature link the user marked not right suggested a merge")
	}
}

// A profile link in a provider bio (a Telegram bio naming a LinkedIn profile) suggests the merge
// with the identity it names; it is text and never joins them.
func TestProfileBioLinkSuggests(t *testing.T) {
	f := newFixture(t)
	if err := f.s.UpsertAccount(f.ctx, &store.Account{ID: "telegram:me", Network: "telegram", Kind: "chat"}); err != nil {
		t.Fatal(err)
	}
	tg := f.chatIdent("telegram:me", "telegram", "5001", "Erin T")
	if _, err := f.s.RecordProviderProfile(f.ctx, "telegram:me", "telegram", "5001", []knowledge.Fact{{
		Predicate: "profile.bio", ValueType: "text", Value: "Designer. More at linkedin.com/in/erin-example.",
	}}); err != nil {
		t.Fatal(err)
	}
	live := f.chatIdent("linkedin:me", "linkedin", "ACoAAErin1", "Someone Else")
	_ = f.s.SetIdentityHandle(f.ctx, live, "erin-example")
	f.recompute()
	if f.personOf(tg) == f.personOf(live) {
		t.Fatal("a bio link joined identities on its own")
	}
	var reason string
	pa, pb := f.personOf(tg), f.personOf(live)
	for _, s := range f.e.Suggestions() {
		if s.PersonIDs == [2]int64{pa, pb} || s.PersonIDs == [2]int64{pb, pa} {
			reason = s.Reason
		}
	}
	if reason != "LinkedIn link in their profile" {
		t.Errorf("reason = %q", reason)
	}
}
