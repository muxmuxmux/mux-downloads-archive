package people

import (
	"context"
	"database/sql"
	"slices"
	"sort"
	"strings"
	"time"

	"most/core/logos"
	"most/core/store"
)

// Sender logos in the grouping (sender-logos.md): the people engine counts persons per email domain
// and applies the picture order when it computes each person's picture.

func loadLogoState(ctx context.Context, s *store.Store) (*logos.State, error) {
	auth, err := s.LoadAuthState(ctx)
	if err != nil {
		return nil, err
	}
	lg, err := s.SenderLogos(ctx)
	if err != nil {
		return nil, err
	}
	set, err := s.LogoSettings(ctx)
	if err != nil {
		return nil, err
	}
	var recipients map[string]bool
	if set.Favicon {
		recipients, err = s.EmailRecipientAddresses(ctx)
		if err != nil {
			return nil, err
		}
	}
	return &logos.State{Auth: auth, Recipients: recipients, Logos: lg, Settings: set, NowMS: time.Now().UnixMilli()}, nil
}

// emailAddrs are a person's email addresses: the native IDs of email identities and every email
// key of every identity, contact cards included.
func emailAddrs(snap *snapshot, members []int) []string {
	var out []string
	for _, i := range members {
		id := snap.idents[i]
		if strings.Contains(id.Ref.NativeID, "@") && !strings.Contains(id.Ref.NativeID, "/") {
			out = append(out, strings.ToLower(id.Ref.NativeID))
		}
		for _, k := range id.Keys {
			if v, ok := strings.CutPrefix(k, "email:"); ok {
				out = append(out, v)
			}
		}
	}
	return out
}

// isPersonal reports whether a planned person (member indexes) is personal (sender-logos.md "The
// domain heuristic"): an identity on a network other than email (a contact card or a chat), or an
// identity the user has emailed.
func (s *snapshot) isPersonal(members []int) bool {
	for _, i := range members {
		id := s.idents[i]
		if !emailNetworks[id.Ref.Network] || s.emailed[id.ID] {
			return true
		}
	}
	return false
}

// loadEmailed reads the identities the user has sent an email to, as To or Cc.
func loadEmailed(ctx context.Context, db *sql.DB) (map[int64]bool, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT DISTINCT ii.identity_id FROM most_item_identity ii JOIN most_item it ON it.id = ii.item_id
		WHERE ii.role IN ('to', 'cc') AND it.from_me = 1 AND it.kind = 'email'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]bool{}
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

// bimiTargets are the authenticated, not blocked domains: each may have a BIMI logo.
func bimiTargets(st *logos.State) logos.Targets {
	var t logos.Targets
	if st.Auth == nil {
		return t
	}
	seen := map[string]bool{}
	for _, sa := range st.Auth.Senders {
		if sa.Result != "pass" || sa.OrgDomain == "" || seen[sa.OrgDomain] {
			continue
		}
		if d, ok := st.Auth.Domains[sa.OrgDomain]; ok && d.Blocked(st.NowMS) {
			continue
		}
		seen[sa.OrgDomain] = true
		t.BIMI = append(t.BIMI, sa.OrgDomain)
	}
	sort.Strings(t.BIMI)
	return t
}

// LogoTargets returns the domains a sender-logo lookup may be due for, as of the last
// recomputation: BIMI for authenticated domains, website icons for candidate domains.
func (e *Engine) LogoTargets() logos.Targets {
	e.mu.Lock()
	defer e.mu.Unlock()
	t := logos.Targets{BIMI: append([]string(nil), e.logoTargets.BIMI...), Favicon: append([]string(nil), e.logoTargets.Favicon...)}
	// Several brand senders of one domain each make it a target; it is looked up once.
	sort.Strings(t.Favicon)
	t.Favicon = slices.Compact(t.Favicon)
	return t
}

// PersonLogos works out what sender logos a person can show, with the domain counts of the last
// recomputation (sender-logos.md "Picture priority").
func (e *Engine) PersonLogos(ctx context.Context, personID int64) (logos.PersonLogos, store.LogoSettings, error) {
	st, err := loadLogoState(ctx, e.s)
	if err != nil {
		return logos.PersonLogos{}, store.LogoSettings{}, err
	}
	e.mu.Lock()
	st.DomainPersons, st.DomainPersonal = e.domainPersons, e.domainPersonal
	personal := e.personal[personID]
	e.mu.Unlock()
	addrs, err := e.personEmailAddresses(ctx, personID)
	if err != nil {
		return logos.PersonLogos{}, store.LogoSettings{}, err
	}
	return st.ForPerson(addrs, personal), st.Settings, nil
}

func (e *Engine) personEmailAddresses(ctx context.Context, personID int64) ([]string, error) {
	rows, err := e.s.DB.QueryContext(ctx, `
		SELECT i.native_id, '' FROM most_person_identity pi JOIN most_identity i ON i.id = pi.identity_id
			WHERE pi.person_id = ? AND i.native_id LIKE '%@%' AND i.native_id NOT LIKE '%/%'
		UNION ALL
		SELECT k.value, 'key' FROM most_person_identity pi JOIN most_identity_key k ON k.identity_id = pi.identity_id
			WHERE pi.person_id = ? AND k.type = 'email'`, personID, personID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var addrs []string
	for rows.Next() {
		var v, kind string
		if err = rows.Scan(&v, &kind); err != nil {
			return nil, err
		}
		if kind == "key" {
			v = MatchEmail(v)
		}
		addrs = append(addrs, strings.ToLower(v))
	}
	return addrs, rows.Err()
}

// RecipientWebsiteDomains applies the ordinary person/domain rules to exact visible mail
// recipients. A chip without a person can use a website icon while the domain has no saved
// person and only one such recipient in the supplied batch.
func (e *Engine) RecipientWebsiteDomains(ctx context.Context, recipients map[string]int64) (map[string]string, error) {
	out := map[string]string{}
	if len(recipients) == 0 {
		return out, nil
	}
	auth, err := e.s.LoadAuthState(ctx)
	if err != nil {
		return nil, err
	}
	e.mu.Lock()
	state := logos.State{Auth: auth, DomainPersons: e.domainPersons, DomainPersonal: e.domainPersonal}
	personal := e.personal
	e.mu.Unlock()
	unknown := map[string]int{}
	for address, personID := range recipients {
		if personID == 0 {
			unknown[logos.OrgDomain(logos.DomainOf(address))]++
		}
	}
	domains := map[int64]string{}
	for address, personID := range recipients {
		domain := logos.OrgDomain(logos.DomainOf(address))
		switch {
		case domain == "" || personID < 0:
			continue
		case personID == 0:
			if state.DomainPersons[domain] == 0 && unknown[domain] == 1 && state.RecipientIconAllowed([]string{address}, domain) {
				out[address] = domain
			}
		default:
			if _, done := domains[personID]; !done {
				addrs, err := e.personEmailAddresses(ctx, personID)
				if err != nil {
					return nil, err
				}
				domains[personID] = state.RecipientWebsiteDomain(addrs, personal[personID])
			}
			if domains[personID] == domain {
				out[address] = domain
			}
		}
	}
	return out, nil
}
