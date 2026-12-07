package logos

import (
	"sort"
	"strings"

	"most/core/store"
)

// The domain heuristic and the picture order (sender-logos.md "The domain heuristic",
// "Picture priority").

// State is what the picture order needs besides the person: the kept verdicts, the cached lookups,
// the switches and the number of persons per organisational domain.
type State struct {
	Auth *store.AuthState
	// Recipients is exact, local To and Cc evidence for website icons only.
	Recipients map[string]bool
	Logos      map[string]map[string]*store.SenderLogo
	Settings   store.LogoSettings
	NowMS      int64
	// DomainPersons counts the distinct persons with an email address on each organisational domain.
	DomainPersons map[string]int
	// DomainPersonal counts, per organisational domain, the distinct personal persons (sender-logos.md
	// "The domain heuristic") with an email address on it.
	DomainPersonal map[string]int
}

// Favicon eligibility reasons.
const (
	FaviconEligible        = "eligible"
	FaviconNoDomain        = "no_domain"
	FaviconConflict        = "conflict"
	FaviconShared          = "shared"
	FaviconUnauthenticated = "unauthenticated"
	FaviconLookalike       = "lookalike"
)

// iconAuthenticated reports whether a kept verdict authenticates a website icon: DMARC pass, or
// aligned DKIM without a DMARC result (sender-logos.md "Authenticated senders").
func iconAuthenticated(result string) bool {
	return result == "pass" || result == store.AuthDKIMPass
}

// domainAuthenticated reports whether a domain's latest verdict authenticates a website icon and
// the domain is not blocked by a recent DMARC fail.
func (s *State) domainAuthenticated(domain string) bool {
	if s.Auth == nil {
		return false
	}
	d, ok := s.Auth.Domains[domain]
	return ok && iconAuthenticated(d.Result) && !d.Blocked(s.NowMS)
}

// unauthenticatedSender reports whether one of the addresses on the domain sent mail whose latest
// verdict does not authenticate it: such a sender never gets a website icon.
func (s *State) unauthenticatedSender(addrs []string, domain string) bool {
	if s.Auth == nil {
		return false
	}
	for _, a := range addrs {
		if sa, ok := s.Auth.Senders[strings.ToLower(a)]; ok && sa.OrgDomain == domain && !iconAuthenticated(sa.Result) {
			return true
		}
	}
	return false
}

// RecipientIconAllowed reports whether a participant who has not authenticated mail of their own
// may show the domain's website icon: the domain itself is authenticated, none of their addresses
// there sent unauthenticated mail, and it is no lookalike of a domain the user knows.
func (s *State) RecipientIconAllowed(addrs []string, domain string) bool {
	return s.domainAuthenticated(domain) && !s.unauthenticatedSender(addrs, domain) && Lookalike(domain, s.DomainPersonal) == ""
}

// PersonLogos is what a person can show as a sender logo.
type PersonLogos struct {
	// BIMI is the logo of the person's most recently authenticated domain with a valid one: what
	// the picker offers to pin, shared domain or not.
	BIMI *store.SenderLogo
	// AutoBIMI is the logo of the most recently authenticated single-person domain with a valid one:
	// the only BIMI logo shown without a pin (sender-logos.md "Picture priority").
	AutoBIMI *store.SenderLogo
	// Domain is the person's only organisational email domain ("" with none or several).
	Domain string
	// FaviconStatus is FaviconEligible or why the person cannot have a website icon.
	FaviconStatus string
	// Favicon is the cached website icon lookup of Domain, when eligible and looked up.
	Favicon *store.SenderLogo
	// FaviconRecipientOnly prevents recipient evidence from adding a sender-poll target.
	FaviconRecipientOnly bool
	// Authenticated are the person's authenticated, not blocked organisational domains.
	Authenticated []string
}

// automatedPieces are the local-part pieces that mark an automated sender, besides the no-reply
// family (sender-logos.md "Automated senders").
var automatedPieces = map[string]bool{
	"notification": true, "notifications": true, "notify": true, "alert": true, "alerts": true,
	"postmaster": true,
}

// rolePieces are the local-part pieces that name a role mailbox rather than a person
// (sender-logos.md "Automated senders").
var rolePieces = map[string]bool{}

func init() {
	for _, p := range strings.Fields(`support help hello info contact team events news newsletter newsletters
		marketing billing bill bills ebill invoice invoices invoicing receipt receipts order orders service
		services customerservice customercare care sales account accounts updates security admin ops
		feedback community communications notice notices statement statements payment payments rewards
		offers promo promotions deals shop store digest welcome careers jobs press members membership
		enquiries inquiries reservations booking bookings`) {
		rolePieces[p] = true
	}
}

// AutomatedLocal reports whether an address's local part is automated (sender-logos.md "Automated
// senders"): no-reply style, or a role mailbox.
func AutomatedLocal(addr string) bool {
	local, _, ok := strings.Cut(strings.ToLower(addr), "@")
	if !ok || local == "" {
		return false
	}
	joined := strings.NewReplacer(".", "", "-", "", "_", "", "+", "").Replace(local)
	if strings.Contains(joined, "noreply") || strings.Contains(joined, "donotreply") {
		return true
	}
	pieces := strings.FieldsFunc(local, func(r rune) bool { return r == '.' || r == '-' || r == '_' || r == '+' })
	for i, p := range pieces {
		if automatedPieces[p] || rolePieces[p] || (p == "mailer" && i+1 < len(pieces) && pieces[i+1] == "daemon") {
			return true
		}
	}
	return false
}

// Automated reports whether a sender address is automated: an automated local part, or its
// latest verdict-bearing message was bulk mail.
func (s *State) Automated(addr string) bool {
	addr = strings.ToLower(addr)
	return AutomatedLocal(addr) || (s.Auth != nil && s.Auth.Bulk[addr])
}

// brandSender reports whether every one of a person's addresses on an organisational domain is
// automated (sender-logos.md "The domain heuristic"); false when the person has none on it.
func (s *State) brandSender(addrs []string, domain string) bool {
	found := false
	for _, a := range addrs {
		if OrgDomain(DomainOf(a)) != domain {
			continue
		}
		if !s.Automated(a) {
			return false
		}
		found = true
	}
	return found
}

// candidate reports whether a domain is a candidate for the person: the only person on it, a brand
// sender on it, or a person who is not personal on a domain no personal person uses.
func (s *State) candidate(addrs []string, domain string, personal bool) bool {
	return s.DomainPersons[domain] == 1 || s.brandSender(addrs, domain) || (!personal && s.DomainPersonal[domain] == 0)
}

// RecipientWebsiteDomain applies the person/domain heuristic and the website icon's
// authentication and lookalike rules to a participant (sender-logos.md "Website icons").
func (s *State) RecipientWebsiteDomain(addrs []string, personal bool) string {
	domains := EmailDomains(addrs)
	if len(domains) != 1 || !s.candidate(addrs, domains[0], personal) {
		return ""
	}
	if s.senderIconAuthenticated(addrs, domains[0]) {
		if Lookalike(domains[0], s.DomainPersonal) == "" {
			return domains[0]
		}
		return ""
	}
	if s.RecipientIconAllowed(addrs, domains[0]) {
		return domains[0]
	}
	return ""
}

// senderIconAuthenticated reports whether one of the addresses has authenticated mail on the
// domain for a website icon and the domain is not blocked.
func (s *State) senderIconAuthenticated(addrs []string, domain string) bool {
	if s.Auth == nil {
		return false
	}
	if d, ok := s.Auth.Domains[domain]; ok && d.Blocked(s.NowMS) {
		return false
	}
	for _, a := range addrs {
		if sa, ok := s.Auth.Senders[strings.ToLower(a)]; ok && sa.OrgDomain == domain && iconAuthenticated(sa.Result) {
			return true
		}
	}
	return false
}

// EmailDomains returns the distinct organisational domains of email addresses.
func EmailDomains(addrs []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, a := range addrs {
		if d := OrgDomain(DomainOf(a)); d != "" && !seen[d] {
			seen[d] = true
			out = append(out, d)
		}
	}
	sort.Strings(out)
	return out
}

// CountDomainPersons counts, per organisational domain, the persons (each a list of email
// addresses) with an address on it; a person counts once per domain.
func CountDomainPersons(persons [][]string) map[string]int {
	out := map[string]int{}
	for _, addrs := range persons {
		for _, d := range EmailDomains(addrs) {
			out[d]++
		}
	}
	return out
}

// ForPerson works out a person's sender logos from all their email addresses (identity addresses
// and contact-card emails alike); only addresses with a kept verdict can authenticate. personal
// says whether the person is personal: the user has a contact card or a chat with them, or has
// emailed them.
func (s *State) ForPerson(addrs []string, personal bool) PersonLogos {
	var pl PersonLogos
	authTS := map[string]int64{}
	if s.Auth != nil {
		for _, a := range addrs {
			sa, ok := s.Auth.Senders[strings.ToLower(a)]
			if !ok || sa.Result != "pass" || sa.OrgDomain == "" {
				continue
			}
			if d, ok := s.Auth.Domains[sa.OrgDomain]; ok && d.Blocked(s.NowMS) {
				continue
			}
			if sa.TS >= authTS[sa.OrgDomain] {
				authTS[sa.OrgDomain] = sa.TS
			}
		}
	}
	for d := range authTS {
		pl.Authenticated = append(pl.Authenticated, d)
	}
	// Most recent first, then by name for a stable order.
	sort.Slice(pl.Authenticated, func(i, j int) bool {
		a, b := pl.Authenticated[i], pl.Authenticated[j]
		if authTS[a] != authTS[b] {
			return authTS[a] > authTS[b]
		}
		return a < b
	})
	for _, d := range pl.Authenticated {
		l := s.Logos[store.LogoBIMI][d]
		if !l.Usable() {
			continue
		}
		if pl.BIMI == nil {
			pl.BIMI = l
		}
		if pl.AutoBIMI == nil && s.candidate(addrs, d, personal) {
			pl.AutoBIMI = l
		}
	}
	domains := EmailDomains(addrs)
	recipient := false
	if s.Settings.Favicon {
		for _, a := range addrs {
			if s.Recipients[strings.ToLower(a)] {
				recipient = true
				break
			}
		}
	}
	// A website icon needs the person's own authenticated mail (DMARC, or aligned DKIM), or, for
	// a recipient who sent none that failed, an authenticated domain.
	switch {
	case len(domains) == 0:
		pl.FaviconStatus = FaviconNoDomain
	case len(domains) > 1:
		pl.FaviconStatus = FaviconConflict
	case !s.candidate(addrs, domains[0], personal):
		pl.Domain, pl.FaviconStatus = domains[0], FaviconShared
	case !s.senderIconAuthenticated(addrs, domains[0]) &&
		!(recipient && s.domainAuthenticated(domains[0]) && !s.unauthenticatedSender(addrs, domains[0])):
		pl.Domain, pl.FaviconStatus = domains[0], FaviconUnauthenticated
	case Lookalike(domains[0], s.DomainPersonal) != "":
		pl.Domain, pl.FaviconStatus = domains[0], FaviconLookalike
	default:
		pl.Domain, pl.FaviconStatus = domains[0], FaviconEligible
		pl.FaviconRecipientOnly = !s.senderIconAuthenticated(addrs, domains[0])
		pl.Favicon = s.Logos[store.LogoFavicon][domains[0]]
	}
	return pl
}

// Pinned logo choices (data-model.md "Chosen photo").
const (
	PinBIMI     = "bimi"
	PinFavicon  = "favicon"
	PinInitials = "initials"
)

// Pick applies the picture order: the pinned choice (pinned is "", "photo" with pinnedAvatar the
// chosen identity's or own picture, or a Pin* logo), then the contact or network photo (auto), then
// the BIMI logo of a single-person domain while BIMI is on, then the website icon while website
// icons are on and the domain is a candidate, then initials (""). A pinned BIMI logo may be of a
// shared domain. A pinned choice that is not available falls through.
func Pick(pinned, pinnedAvatar, auto string, pl PersonLogos, set store.LogoSettings) string {
	switch pinned {
	case "photo":
		if pinnedAvatar != "" {
			return pinnedAvatar
		}
	case PinInitials:
		return ""
	case PinBIMI:
		if set.BIMI && pl.BIMI.Usable() {
			return pl.BIMI.Blob
		}
	case PinFavicon:
		if pl.FaviconStatus == FaviconEligible && pl.Favicon.Usable() {
			return pl.Favicon.Blob
		}
	}
	if auto != "" {
		return auto
	}
	if set.BIMI && pl.AutoBIMI.Usable() {
		return pl.AutoBIMI.Blob
	}
	if set.Favicon && pl.FaviconStatus == FaviconEligible && pl.Favicon.Usable() {
		return pl.Favicon.Blob
	}
	return ""
}

// Targets are the domains due a lookup: BIMI for every authenticated, not blocked domain, and
// website icons for the domains that are a candidate for some authenticated sender.
type Targets struct {
	BIMI    []string
	Favicon []string
}
