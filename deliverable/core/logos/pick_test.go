package logos

import (
	"testing"

	"most/core/store"
)

// TestAutomatedLocal (sender-logos.md "Automated senders"): the no-reply family anywhere in the local
// part, and the automated and role pieces only as whole pieces.
func TestAutomatedLocal(t *testing.T) {
	for addr, want := range map[string]bool{
		"noreply@brand.example":               true,
		"no-reply@accounts.brand.example":     true,
		"No_Reply@brand.example":              true,
		"do-not-reply@brand.example":          true,
		"payments-noreply@brand.example":      true,
		"noreply-accounts@brand.example":      true,
		"calendar-notification@brand.example": true,
		"security.alerts@brand.example":       true,
		"notify+shop@brand.example":           true,
		"mailer-daemon@brand.example":         true,
		"postmaster@brand.example":            true,
		"alice@brand.example":                 false,
		"alice.smith@brand.example":           false,
		"notifier@brand.example":              false,
		"daemon-mailer@brand.example":         false,
		"alertness@brand.example":             false,
		"bob@mail.example":                    false,
		"noreply":                             false,
		"workspace-external@brand.example":    false,
		"support@brand.example":               true,
		"account-updates@brand.example":       true,
		"utility.e-bill@brand.example":        true,
		"support+managers@brand.example":      true,
		"events@brand.example":                true,
		"kelly@brand.example":                 false,
		"serviceman@brand.example":            false,
	} {
		if got := AutomatedLocal(addr); got != want {
			t.Errorf("AutomatedLocal(%q) = %v, want %v", addr, got, want)
		}
	}
}

// TestBrandSenderOnSharedDomain (sender-logos.md "The domain heuristic"): on a domain several
// people use, an automated sender (no-reply style, or bulk mail) gets the logo and the website icon;
// a person at the company does not, nor does a person mixing an automated and a personal address.
func TestBrandSenderOnSharedDomain(t *testing.T) {
	pass := func(a string) store.SenderAuth {
		return store.SenderAuth{Address: a, OrgDomain: "brand.example", Result: "pass", TS: 1}
	}
	addrs := []string{"noreply@brand.example", "no-reply@accounts.brand.example", "brandmail@brand.example",
		"alice@brand.example", "bob@brand.example", "support-noreply@brand.example"}
	senders := map[string]store.SenderAuth{}
	for _, a := range addrs {
		senders[a] = pass(a)
	}
	st := &State{
		Auth: &store.AuthState{Senders: senders, Domains: map[string]store.DomainAuth{},
			Bulk: map[string]bool{"brandmail@brand.example": true}},
		Logos: map[string]map[string]*store.SenderLogo{
			store.LogoBIMI:    {"brand.example": {OrgDomain: "brand.example", Kind: store.LogoBIMI, Status: store.LogoOK, Blob: "mxc://x/bimi"}},
			store.LogoFavicon: {"brand.example": {OrgDomain: "brand.example", Kind: store.LogoFavicon, Status: store.LogoOK, Blob: "mxc://x/icon"}},
		},
		Settings: store.LogoSettings{BIMI: true, Favicon: true},
	}
	persons := map[string][]string{
		"noreply":  {"noreply@brand.example"},
		"accounts": {"no-reply@accounts.brand.example"},
		"news":     {"brandmail@brand.example"},
		"alice":    {"alice@brand.example"},
		"bob":      {"bob@brand.example"},
		"mixed":    {"support-noreply@brand.example", "bob@brand.example"},
	}
	var all [][]string
	for _, a := range persons {
		all = append(all, a)
	}
	st.DomainPersons = CountDomainPersons(all)
	if st.DomainPersons["brand.example"] != 6 {
		t.Fatalf("counts = %v", st.DomainPersons)
	}
	for name, want := range map[string]bool{"noreply": true, "accounts": true, "news": true, "alice": false, "bob": false, "mixed": false} {
		pl := st.ForPerson(persons[name], true)
		if got := pl.FaviconStatus == FaviconEligible; got != want {
			t.Errorf("%s: favicon status %q", name, pl.FaviconStatus)
		}
		if got := pl.AutoBIMI != nil; got != want {
			t.Errorf("%s: auto BIMI = %v", name, got)
		}
		// The picker still offers the BIMI logo to everyone on the domain.
		if pl.BIMI == nil {
			t.Errorf("%s: no BIMI option", name)
		}
	}
	if got := Pick("", "", "", st.ForPerson(persons["noreply"], true), st.Settings); got != "mxc://x/bimi" {
		t.Fatalf("noreply picture = %q", got)
	}
	st.Settings.BIMI = false
	if got := Pick("", "", "", st.ForPerson(persons["noreply"], true), st.Settings); got != "mxc://x/icon" {
		t.Fatalf("noreply picture without BIMI = %q", got)
	}
	if got := Pick("", "", "", st.ForPerson(persons["alice"], true), st.Settings); got != "" {
		t.Fatalf("alice picture = %q", got)
	}
}

// TestStrangerOnBrandDomain (sender-logos.md "The domain heuristic"): a sender who is not personal
// (no card, no chat, never emailed) gets the domain's logo when no personal person uses the domain,
// however many such senders there are; once the user knows someone there, only brand senders do.
func TestStrangerOnBrandDomain(t *testing.T) {
	auth := func(a string) store.SenderAuth {
		return store.SenderAuth{Address: a, OrgDomain: "shop.example", Result: "pass", TS: 1}
	}
	st := &State{
		Auth: &store.AuthState{Senders: map[string]store.SenderAuth{
			"ana@shop.example": auth("ana@shop.example"), "sam@shop.example": auth("sam@shop.example"),
		}, Domains: map[string]store.DomainAuth{}, Bulk: map[string]bool{}},
		Logos: map[string]map[string]*store.SenderLogo{store.LogoBIMI: {}, store.LogoFavicon: {
			"shop.example": {OrgDomain: "shop.example", Kind: store.LogoFavicon, Status: store.LogoOK, Blob: "mxc://x/shop"},
		}},
		Settings:      store.LogoSettings{BIMI: true, Favicon: true},
		DomainPersons: map[string]int{"shop.example": 2},
	}
	service := []string{"ana@shop.example"}
	if got := Pick("", "", "", st.ForPerson(service, false), st.Settings); got != "mxc://x/shop" {
		t.Fatalf("stranger, no personal person on the domain: %q", got)
	}
	if pl := st.ForPerson(service, true); pl.FaviconStatus != FaviconShared {
		t.Fatalf("personal person on a shared domain: %q", pl.FaviconStatus)
	}
	st.DomainPersonal = map[string]int{"shop.example": 1}
	if pl := st.ForPerson(service, false); pl.FaviconStatus != FaviconShared {
		t.Fatalf("stranger once a personal person uses the domain: %q", pl.FaviconStatus)
	}
}

// TestVerifiedLogoFirstWithAlternatives (sender-logos.md "Picture priority"): when a company has
// both a valid BIMI logo and an eligible website icon, Automatic shows the verified logo, and the
// website icon and initials stay available as pinned alternatives.
func TestVerifiedLogoFirstWithAlternatives(t *testing.T) {
	bimi := &store.SenderLogo{OrgDomain: "shop.example", Kind: store.LogoBIMI, Status: store.LogoOK, Blob: "mxc://x/bimi", Verified: true}
	icon := &store.SenderLogo{OrgDomain: "shop.example", Kind: store.LogoFavicon, Status: store.LogoOK, Blob: "mxc://x/icon"}
	st := &State{
		Auth: &store.AuthState{
			Senders: map[string]store.SenderAuth{"news@shop.example": {Address: "news@shop.example", OrgDomain: "shop.example", Result: "pass", TS: 5}},
			Domains: map[string]store.DomainAuth{"shop.example": {Result: "pass", TS: 5}},
		},
		Logos:         map[string]map[string]*store.SenderLogo{store.LogoBIMI: {"shop.example": bimi}, store.LogoFavicon: {"shop.example": icon}},
		Settings:      store.LogoSettings{BIMI: true, Favicon: true},
		NowMS:         10,
		DomainPersons: map[string]int{"shop.example": 1},
	}
	pl := st.ForPerson([]string{"news@shop.example"}, false)
	if pl.BIMI == nil || pl.FaviconStatus != FaviconEligible {
		t.Fatalf("both logos must be offered: %+v", pl)
	}
	for pinned, want := range map[string]string{
		"":          bimi.Blob, // Automatic: the verified logo
		PinBIMI:     bimi.Blob,
		PinFavicon:  icon.Blob,
		PinInitials: "",
	} {
		if got := Pick(pinned, "", "", pl, st.Settings); got != want {
			t.Errorf("pinned %q = %q, want %q", pinned, got, want)
		}
	}
	// A contact photo still comes before both logos.
	if got := Pick("", "", "mxc://x/photo", pl, st.Settings); got != "mxc://x/photo" {
		t.Errorf("contact photo = %q", got)
	}
}
