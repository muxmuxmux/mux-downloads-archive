package logos

import (
	"testing"

	"most/core/store"
)

// TestLookalike (sender-logos.md "Lookalike domains"): homographs, look-alike digits and small
// edits of a domain the user knows are blocked; known, unrelated and very short domains are not.
func TestLookalike(t *testing.T) {
	known := map[string]int{"example.com": 2, "mybank.example": 1, "northwind.example": 1, "abc.example": 1, "contosobank-group.example": 1}
	for domain, want := range map[string]string{
		"xn--exmple-4nf.com":       "example.com",       // Cyrillic "а" in "exаmple"
		"examp1e.com":              "example.com",       // digit one for "l"
		"exarnple.com":             "example.com",       // "rn" for "m"
		"exmaple.com":              "example.com",       // swapped letters
		"example.co":               "example.com",       // dropped suffix letter
		"rnybank.example":          "mybank.example",    // "rn" for "m"
		"northwlnd.example":        "northwind.example", // one substitution
		"north-wind.example":       "northwind.example", // one insertion
		"example.com":              "",                  // known
		"unrelated.example":        "",
		"abd.example":              "",                          // too short to compare
		"southwind.example":        "",                          // two edits on a nine-letter label
		"contosobankgroup.example": "contosobank-group.example", // one edit on a long label
		"contosobankgrp.example":   "",                          // four edits on a long label
		"northwind-co.example":     "",                          // three insertions
	} {
		if got := Lookalike(domain, known); got != want {
			t.Errorf("Lookalike(%q) = %q, want %q", domain, got, want)
		}
	}
	if got := Lookalike("examp1e.com", map[string]int{"example.com": 0}); got != "" {
		t.Errorf("a domain no personal person uses is not a reference: %q", got)
	}
}

// TestWebsiteIconAuthGating (sender-logos.md "Website icons"): a website icon needs the sender's
// own DMARC pass or aligned DKIM, or, for a recipient, an authenticated domain; an unauthenticated
// sender and a lookalike never get one.
func TestWebsiteIconAuthGating(t *testing.T) {
	icon := &store.SenderLogo{Kind: store.LogoFavicon, Status: store.LogoOK, Blob: "mxc://x/icon"}
	state := func(senders map[string]store.SenderAuth, domains map[string]store.DomainAuth) *State {
		logos := map[string]map[string]*store.SenderLogo{store.LogoFavicon: {}}
		for _, d := range []string{"shop.example", "exarnple.com", "quiet.example"} {
			logos[store.LogoFavicon][d] = icon
		}
		return &State{
			Auth:           &store.AuthState{Senders: senders, Domains: domains},
			Logos:          logos,
			Settings:       store.LogoSettings{BIMI: true, Favicon: true},
			NowMS:          1000,
			Recipients:     map[string]bool{"carol@shop.example": true, "dan@quiet.example": true},
			DomainPersons:  map[string]int{"shop.example": 1, "exarnple.com": 1, "quiet.example": 1, "example.com": 1},
			DomainPersonal: map[string]int{"example.com": 1},
		}
	}
	sender := func(addr, domain, result string) store.SenderAuth {
		return store.SenderAuth{Address: addr, OrgDomain: domain, Result: result, TS: 10}
	}
	for name, tc := range map[string]struct {
		senders map[string]store.SenderAuth
		domains map[string]store.DomainAuth
		addr    string
		want    string
	}{
		"dmarc pass": {map[string]store.SenderAuth{"news@shop.example": sender("news@shop.example", "shop.example", "pass")},
			map[string]store.DomainAuth{"shop.example": {Result: "pass", TS: 10}}, "news@shop.example", FaviconEligible},
		"aligned dkim": {map[string]store.SenderAuth{"news@shop.example": sender("news@shop.example", "shop.example", store.AuthDKIMPass)},
			map[string]store.DomainAuth{"shop.example": {Result: store.AuthDKIMPass, TS: 10}}, "news@shop.example", FaviconEligible},
		"no dmarc and no aligned dkim": {map[string]store.SenderAuth{"news@shop.example": sender("news@shop.example", "shop.example", "none")},
			map[string]store.DomainAuth{"shop.example": {Result: "none", TS: 10}}, "news@shop.example", FaviconUnauthenticated},
		"misaligned": {map[string]store.SenderAuth{"news@shop.example": sender("news@shop.example", "shop.example", "unaligned")},
			map[string]store.DomainAuth{"shop.example": {Result: "unaligned", TS: 10}}, "news@shop.example", FaviconUnauthenticated},
		"recipient on an authenticated domain": {map[string]store.SenderAuth{"news@shop.example": sender("news@shop.example", "shop.example", "pass")},
			map[string]store.DomainAuth{"shop.example": {Result: "pass", TS: 10}}, "carol@shop.example", FaviconEligible},
		"recipient on an unauthenticated domain": {nil,
			map[string]store.DomainAuth{"quiet.example": {Result: "none", TS: 10}}, "dan@quiet.example", FaviconUnauthenticated},
		"recipient who sent unauthenticated mail": {map[string]store.SenderAuth{"carol@shop.example": sender("carol@shop.example", "shop.example", "none")},
			map[string]store.DomainAuth{"shop.example": {Result: "pass", TS: 10}}, "carol@shop.example", FaviconUnauthenticated},
		"lookalike of a known domain": {map[string]store.SenderAuth{"billing@exarnple.com": sender("billing@exarnple.com", "exarnple.com", "pass")},
			map[string]store.DomainAuth{"exarnple.com": {Result: "pass", TS: 10}}, "billing@exarnple.com", FaviconLookalike},
	} {
		st := state(tc.senders, tc.domains)
		pl := st.ForPerson([]string{tc.addr}, false)
		if pl.FaviconStatus != tc.want {
			t.Errorf("%s: status = %q, want %q", name, pl.FaviconStatus, tc.want)
		}
		got := Pick("", "", "", pl, st.Settings)
		if (tc.want == FaviconEligible) != (got == icon.Blob) {
			t.Errorf("%s: picture = %q", name, got)
		}
		domain := st.RecipientWebsiteDomain([]string{tc.addr}, false)
		if (tc.want == FaviconEligible) != (domain != "") {
			t.Errorf("%s: recipient domain = %q", name, domain)
		}
	}
}
