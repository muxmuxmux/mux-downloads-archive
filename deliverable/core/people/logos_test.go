package people

import (
	"testing"
	"time"

	"most/core/logos"
	"most/core/store"
)

// TestSenderLogoPriority (sender-logos.md "Picture priority", "The domain heuristic"): a merged
// single-person domain is a website-icon candidate and gets its BIMI logo, a shared domain gets
// neither automatically (a pinned BIMI logo still shows), BIMI applies while on,
// a network photo and a pinned choice win, and a DMARC fail removes every logo.
func TestSenderLogoPriority(t *testing.T) {
	f := newFixture(t)
	ctx := f.ctx
	now := time.Now().UnixMilli()
	alerts := f.ident("gmail", "alerts@bank.example", "Bank", "email:alerts@bank.example")
	notif := f.ident("gmail", "notifications@bank.example", "Bank notifications", "email:notifications@bank.example")
	alice := f.ident("gmail", "alice@mail.example", "Alice", "email:alice@mail.example")
	bob := f.ident("gmail", "bob@mail.example", "Bob", "email:bob@mail.example")
	// Alice and Bob are in the user's contacts: personal people (sender-logos.md "The domain heuristic").
	f.ident("androidcontacts", "acct/alice-mail", "Alice", "email:alice@mail.example")
	f.ident("androidcontacts", "acct/bob-mail", "Bob", "email:bob@mail.example")
	for _, a := range []string{"alerts@bank.example", "notifications@bank.example"} {
		if err := f.s.RecordSenderAuth(ctx, a, "bank.example", "bank.example", "pass", now-1000); err != nil {
			t.Fatal(err)
		}
	}
	for _, a := range []string{"alice@mail.example", "bob@mail.example"} {
		if err := f.s.RecordSenderAuth(ctx, a, "mail.example", "mail.example", "pass", now-1000); err != nil {
			t.Fatal(err)
		}
	}
	f.recompute()
	if _, _, err := f.e.Merge(ctx, []int64{f.personOf(alerts), f.personOf(notif)}, nil); err != nil {
		t.Fatal(err)
	}
	bank := f.personOf(alerts)
	if f.personOf(notif) != bank {
		t.Fatal("bank identities not merged")
	}

	// Lookups: the targets are both authenticated domains for BIMI, and only bank.example (one
	// person, two addresses) for website icons.
	tg := f.e.LogoTargets()
	if len(tg.BIMI) != 2 || len(tg.Favicon) != 1 || tg.Favicon[0] != "bank.example" {
		t.Fatalf("targets = %+v", tg)
	}
	set := func(domain, kind, blob string, verified bool) {
		t.Helper()
		if err := f.s.SetSenderLogo(ctx, &store.SenderLogo{OrgDomain: domain, Kind: kind, Status: store.LogoOK, Blob: blob, Verified: verified, CheckedTS: now}); err != nil {
			t.Fatal(err)
		}
	}
	set("bank.example", store.LogoFavicon, "mxc://x/bank-icon", false)
	set("mail.example", store.LogoFavicon, "mxc://x/mail-icon", false)
	f.recompute()
	// Website icons are on by default for authenticated senders.
	if got := f.person(bank).Avatar; got != "mxc://x/bank-icon" {
		t.Fatalf("favicon default: avatar = %q", got)
	}
	// Turning them off is kept as an explicit choice.
	if err := f.s.SetLogoSettings(ctx, store.LogoSettings{BIMI: true, Favicon: false}); err != nil {
		t.Fatal(err)
	}
	f.recompute()
	if got := f.person(bank).Avatar; got != "" {
		t.Fatalf("favicon off: avatar = %q", got)
	}
	if err := f.s.SetLogoSettings(ctx, store.LogoSettings{BIMI: true, Favicon: true}); err != nil {
		t.Fatal(err)
	}
	f.recompute()
	if got := f.person(bank).Avatar; got != "mxc://x/bank-icon" {
		t.Fatalf("favicon on: bank = %q", got)
	}
	// A shared domain never gets a website icon.
	if got := f.person(f.personOf(alice)).Avatar; got != "" {
		t.Fatalf("shared domain: alice = %q", got)
	}
	// BIMI comes before the website icon; a shared domain's BIMI logo is never shown automatically,
	// only when pinned.
	set("bank.example", store.LogoBIMI, "mxc://x/bank-bimi", true)
	set("mail.example", store.LogoBIMI, "mxc://x/mail-bimi", false)
	f.recompute()
	if got := f.person(bank).Avatar; got != "mxc://x/bank-bimi" {
		t.Fatalf("bimi: bank = %q", got)
	}
	bobP := f.personOf(bob)
	if got := f.person(bobP).Avatar; got != "" {
		t.Fatalf("bimi on a shared domain: bob = %q", got)
	}
	if pl, _, err := f.e.PersonLogos(ctx, bobP); err != nil || pl.BIMI == nil || pl.AutoBIMI != nil {
		t.Fatalf("bob's picker options = %+v, %v", pl, err)
	}
	if err := f.s.SetPersonPhoto(ctx, bobP, &store.PhotoChoice{Logo: logos.PinBIMI}); err != nil {
		t.Fatal(err)
	}
	f.recompute()
	if got := f.person(bobP).Avatar; got != "mxc://x/mail-bimi" {
		t.Fatalf("pinned bimi on a shared domain: bob = %q", got)
	}
	if v, _ := f.s.LogoVerifiedByBlob(ctx, "mxc://x/bank-bimi"); !v {
		t.Fatal("the VMC logo is not marked verified")
	}
	// BIMI off: back to the website icon.
	if err := f.s.SetLogoSettings(ctx, store.LogoSettings{BIMI: false, Favicon: true}); err != nil {
		t.Fatal(err)
	}
	f.recompute()
	if got := f.person(bank).Avatar; got != "mxc://x/bank-icon" {
		t.Fatalf("bimi off: bank = %q", got)
	}
	if err := f.s.SetLogoSettings(ctx, store.LogoSettings{BIMI: true}); err != nil {
		t.Fatal(err)
	}

	// A pinned website icon shows even with website icons off; pinned initials keep initials.
	if err := f.s.SetPersonPhoto(ctx, bank, &store.PhotoChoice{Logo: logos.PinFavicon}); err != nil {
		t.Fatal(err)
	}
	f.recompute()
	if got := f.person(bank).Avatar; got != "mxc://x/bank-icon" {
		t.Fatalf("pinned favicon: bank = %q", got)
	}
	if err := f.s.SetPersonPhoto(ctx, bank, &store.PhotoChoice{Logo: logos.PinInitials}); err != nil {
		t.Fatal(err)
	}
	f.recompute()
	if got := f.person(bank).Avatar; got != "" {
		t.Fatalf("pinned initials: bank = %q", got)
	}
	if err := f.s.SetPersonPhoto(ctx, bank, nil); err != nil {
		t.Fatal(err)
	}

	// A contact or network photo wins over a logo.
	card := f.ident("androidcontacts", "acct/1", "Bank", "email:alerts@bank.example")
	if _, err := f.s.DB.Exec(`UPDATE most_identity SET avatar = 'mxc://x/card' WHERE id = ?`, card); err != nil {
		t.Fatal(err)
	}
	f.recompute()
	if got := f.person(f.personOf(alerts)).Avatar; got != "mxc://x/card" {
		t.Fatalf("card photo: bank = %q", got)
	}
	if _, err := f.s.DB.Exec(`UPDATE most_identity SET avatar = '' WHERE id = ?`, card); err != nil {
		t.Fatal(err)
	}

	// A later DMARC fail on the domain removes the logo for every sender of it.
	if err := f.s.RecordSenderAuth(ctx, "alerts@bank.example", "bank.example", "bank.example", "fail", now); err != nil {
		t.Fatal(err)
	}
	if err := f.s.RecordSenderAuth(ctx, "notifications@bank.example", "bank.example", "bank.example", "pass", now+1); err != nil {
		t.Fatal(err)
	}
	f.recompute()
	if got := f.person(f.personOf(alerts)).Avatar; got != "" {
		t.Fatalf("after a DMARC fail: bank = %q", got)
	}
}

// TestBrandSenderLogo (sender-logos.md "The domain heuristic", "Automated senders"): on a domain
// several people use, the no-reply sender and a bulk sender get the domain's website icon, looked
// up once; the people who write from it do not. Only the latest bulk marker of an address counts.
func TestBrandSenderLogo(t *testing.T) {
	f := newFixture(t)
	ctx := f.ctx
	now := time.Now().UnixMilli()
	noreply := f.ident("gmail", "noreply@brand.example", "Brand", "email:noreply@brand.example")
	news := f.ident("gmail", "brandmail@brand.example", "Brand news", "email:brandmail@brand.example")
	alice := f.ident("gmail", "alice@brand.example", "Alice", "email:alice@brand.example")
	bob := f.ident("gmail", "bob@brand.example", "Bob", "email:bob@brand.example")
	// Alice and Bob are in the user's contacts: personal people (sender-logos.md "The domain heuristic").
	f.ident("androidcontacts", "acct/alice-brand", "Alice", "email:alice@brand.example")
	f.ident("androidcontacts", "acct/bob-brand", "Bob", "email:bob@brand.example")
	for _, a := range []string{"noreply@brand.example", "brandmail@brand.example", "alice@brand.example", "bob@brand.example"} {
		if err := f.s.RecordSenderAuth(ctx, a, "brand.example", "brand.example", "pass", now-1000); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.s.RecordSenderBulk(ctx, "brandmail@brand.example", true, now-1000); err != nil {
		t.Fatal(err)
	}
	// An older message without bulk headers does not replace the latest marker.
	if err := f.s.RecordSenderBulk(ctx, "brandmail@brand.example", false, now-5000); err != nil {
		t.Fatal(err)
	}
	if err := f.s.RecordSenderBulk(ctx, "alice@brand.example", false, now-1000); err != nil {
		t.Fatal(err)
	}
	if err := f.s.SetLogoSettings(ctx, store.LogoSettings{BIMI: true, Favicon: true}); err != nil {
		t.Fatal(err)
	}
	f.recompute()
	if tg := f.e.LogoTargets(); len(tg.Favicon) != 1 || tg.Favicon[0] != "brand.example" {
		t.Fatalf("targets = %+v", tg)
	}
	if err := f.s.SetSenderLogo(ctx, &store.SenderLogo{OrgDomain: "brand.example", Kind: store.LogoFavicon,
		Status: store.LogoOK, Blob: "mxc://x/brand-icon", CheckedTS: now}); err != nil {
		t.Fatal(err)
	}
	f.recompute()
	for id, want := range map[int64]string{noreply: "mxc://x/brand-icon", news: "mxc://x/brand-icon", alice: "", bob: ""} {
		if got := f.person(f.personOf(id)).Avatar; got != want {
			t.Errorf("identity %d: avatar = %q, want %q", id, got, want)
		}
	}
	// A later personal message from the newsletter address makes it a person again.
	if err := f.s.RecordSenderBulk(ctx, "brandmail@brand.example", false, now); err != nil {
		t.Fatal(err)
	}
	f.recompute()
	if got := f.person(f.personOf(news)).Avatar; got != "" {
		t.Fatalf("news after a personal message: avatar = %q", got)
	}
}

// TestStrangersShareABrandDomain (sender-logos.md "The domain heuristic"): two senders on one
// domain whom the user never emailed and has no card or chat with both get the domain's icon; once
// the user emails one of them, that one is personal and neither gets it automatically.
func TestStrangersShareABrandDomain(t *testing.T) {
	f := newFixture(t)
	ctx := f.ctx
	now := time.Now().UnixMilli()
	service := f.ident("gmail", "ana@shop.example", "Ana", "email:ana@shop.example")
	orders := f.ident("gmail", "sam@shop.example", "Sam", "email:sam@shop.example")
	for _, a := range []string{"ana@shop.example", "sam@shop.example"} {
		if err := f.s.RecordSenderAuth(ctx, a, "shop.example", "shop.example", "pass", now-1000); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.s.SetLogoSettings(ctx, store.LogoSettings{BIMI: true, Favicon: true}); err != nil {
		t.Fatal(err)
	}
	if err := f.s.SetSenderLogo(ctx, &store.SenderLogo{OrgDomain: "shop.example", Kind: store.LogoFavicon,
		Status: store.LogoOK, Blob: "mxc://x/shop-icon", CheckedTS: now}); err != nil {
		t.Fatal(err)
	}
	f.recompute()
	for _, id := range []int64{service, orders} {
		if got := f.person(f.personOf(id)).Avatar; got != "mxc://x/shop-icon" {
			t.Fatalf("stranger %d: avatar = %q", id, got)
		}
	}
	// The user writes to Ana: she becomes personal.
	_ = f.s.UpsertAccount(ctx, &store.Account{ID: "gmail:1", Kind: "email", Network: "gmail"})
	conv, _, err := f.s.EnsureConversation(ctx, "<t@shop.example>", "gmail:1", "email_thread")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.s.InsertItem(ctx, &store.Item{AccountID: "gmail:1", ConversationID: conv, Kind: "email",
		NativeID: "<m@mail.example>", TS: now, Summary: "question", FromMe: true}, false); err != nil {
		t.Fatal(err)
	}
	var itemID int64
	if err = f.s.DB.QueryRow(`SELECT id FROM most_item WHERE native_id = '<m@mail.example>'`).Scan(&itemID); err != nil {
		t.Fatal(err)
	}
	if err = f.s.AddItemIdentity(ctx, itemID, service, "to"); err != nil {
		t.Fatal(err)
	}
	f.recompute()
	for _, id := range []int64{service, orders} {
		if got := f.person(f.personOf(id)).Avatar; got != "" {
			t.Fatalf("after emailing Ana, %d: avatar = %q", id, got)
		}
	}
}

// TestDomainHeuristicConflicts:a person with addresses on two organisational domains never gets a
// website icon; subdomains share their organisational domain.
func TestDomainHeuristicConflicts(t *testing.T) {
	st := &logos.State{
		Auth: &store.AuthState{Senders: map[string]store.SenderAuth{
			"a@mail.shop.example": {Address: "a@mail.shop.example", OrgDomain: "shop.example", Result: "pass", TS: 1},
			"c@other.example":     {Address: "c@other.example", OrgDomain: "other.example", Result: "pass", TS: 1},
		}, Domains: map[string]store.DomainAuth{}},
		Logos: map[string]map[string]*store.SenderLogo{store.LogoBIMI: {}, store.LogoFavicon: {
			"shop.example": {OrgDomain: "shop.example", Kind: store.LogoFavicon, Status: store.LogoOK, Blob: "mxc://x/shop"},
		}},
		Settings: store.LogoSettings{BIMI: true, Favicon: true},
	}
	persons := [][]string{
		{"a@mail.shop.example", "b@shop.example"}, // one person, one organisational domain
		{"c@other.example", "d@another.example"},  // two domains: a conflict
		{"e@unseen.example"},                      // never authenticated
	}
	st.DomainPersons = logos.CountDomainPersons(persons)
	if st.DomainPersons["shop.example"] != 1 {
		t.Fatalf("counts = %v", st.DomainPersons)
	}
	if pl := st.ForPerson(persons[0], true); pl.FaviconStatus != logos.FaviconEligible || logos.Pick("", "", "", pl, st.Settings) != "mxc://x/shop" {
		t.Fatalf("shop = %+v", pl)
	}
	if pl := st.ForPerson(persons[1], true); pl.FaviconStatus != logos.FaviconConflict {
		t.Fatalf("conflict = %+v", pl)
	}
	if pl := st.ForPerson(persons[2], true); pl.FaviconStatus != logos.FaviconUnauthenticated {
		t.Fatalf("unauthenticated = %+v", pl)
	}
}
