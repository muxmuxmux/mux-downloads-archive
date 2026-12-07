package api

import (
	"context"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix/bridgev2"

	"most/core/directory"
	"most/core/networks"
	"most/core/store"
)

const linkedInOpenCooldown = 5 * time.Minute

type linkedInOpenKey struct {
	account string
	id      int64
	slug    string
}

type linkedInOpenResult struct {
	State    string `json:"state"`
	PersonID int64  `json:"person_id,omitempty"`
}

type linkedInOpenCheck struct {
	done    chan struct{}
	result  linkedInOpenResult
	expires time.Time
}

type linkedInOpenContact struct {
	linkedInOpenKey
	name      string
	available bool
}

func (c *Core) linkedInContact(ctx context.Context, personID int64, profileID string) (linkedInOpenContact, bool) {
	p, err := c.people.Person(ctx, personID)
	if err != nil || p == nil || p.IsSelf {
		return linkedInOpenContact{}, false
	}
	allowed, all, err := c.reads.ProfileAccounts(ctx, profileID)
	if err != nil {
		return linkedInOpenContact{}, false
	}
	var contact linkedInOpenContact
	for _, identity := range p.Identities {
		if !store.IsLinkedInArchiveIdentity(identity.Network, identity.NativeID) {
			continue
		}
		for _, source := range identity.Sources {
			account, imported := strings.CutPrefix(source.AccountID, store.FileImportAccountID(""))
			if !imported || source.Origin != store.OriginDirectory || (!all && !allowed[account]) {
				continue
			}
			if contact.id != 0 {
				return linkedInOpenContact{}, false
			}
			var profileURL string
			if err := c.Store.DB.QueryRowContext(ctx, `
				SELECT COALESCE(CASE WHEN json_valid(extra) THEN json_extract(extra,'$.export_url') END,'')
				FROM most_identity WHERE id=?`, identity.ID).Scan(&profileURL); err != nil {
				return linkedInOpenContact{}, false
			}
			contact = linkedInOpenContact{
				linkedInOpenKey: linkedInOpenKey{account, identity.ID, store.LinkedInProfileSlug(profileURL)},
				name:            strings.TrimSpace(identity.DisplayName),
			}
		}
	}
	if contact.id == 0 || contact.slug == "" {
		return linkedInOpenContact{}, false
	}
	for _, identity := range p.Identities {
		if identity.Network == "linkedin" && !store.IsLinkedInArchiveIdentity(identity.Network, identity.NativeID) &&
			linkedInCandidateSlug(identity.Username, identity.NativeID) == contact.slug &&
			slices.ContainsFunc(identity.Sources, func(s *store.IdentitySource) bool { return s.AccountID == contact.account }) {
			contact.available = true
		}
	}
	return contact, true
}

func (c *Core) openLinkedInProfile(ctx context.Context, personID int64, profileID string) linkedInOpenResult {
	unavailable := linkedInOpenResult{State: "unavailable"}
	contact, ok := c.linkedInContact(ctx, personID, profileID)
	if !ok {
		return unavailable
	}
	if contact.available {
		return linkedInOpenResult{State: "available", PersonID: personID}
	}
	target, ok := c.directoryTarget(contact.account).(*bridgeTarget)
	if !ok || target.network != "linkedin" || utf8.RuneCountInString(contact.name) < directory.PolicyOf("linkedin").MinChars {
		return unavailable
	}
	client := target.login.Client
	search, ok := client.(bridgev2.UserSearchingNetworkAPI)
	n, err := networks.Get("linkedin")
	if !ok || err != nil || n.PublicHandles == nil {
		return unavailable
	}
	return c.shareLinkedInOpen(ctx, contact.linkedInOpenKey, func() linkedInOpenResult {
		// The pinned typeahead logs the query and may log a raw empty response at debug level.
		ctx, cancel := context.WithTimeout(zerolog.Nop().WithContext(ctx), 45*time.Second)
		defer cancel()
		sameLogin := func() bool {
			current, ok := c.directoryTarget(contact.account).(*bridgeTarget)
			return ok && current.login == target.login && current.login.Client == client
		}
		if !sameLogin() {
			return unavailable
		}
		var candidates []*bridgev2.ResolveIdentifierResponse
		if err := c.live().RunCandidateSearch(ctx, target, func(ctx context.Context) error {
			var err error
			candidates, err = search.SearchUsers(ctx, contact.name)
			return err
		}); err != nil {
			return unavailable
		}
		matched := verifyLinkedInOpen(contact.slug, candidates, func(ids []string) (map[string]string, error) {
			if !sameLogin() {
				return nil, context.Canceled
			}
			var handles map[string]string
			err := c.live().RunLookup(ctx, target, func(ctx context.Context) error {
				var err error
				handles, err = n.PublicHandles(ctx, target.login, ids)
				return err
			})
			return handles, err
		})
		if matched == nil || ctx.Err() != nil || !sameLogin() {
			return unavailable
		}
		current, ok := c.linkedInContact(ctx, personID, profileID)
		if !ok || current.linkedInOpenKey != contact.linkedInOpenKey {
			return unavailable
		}
		entries := target.entries([]*bridgev2.ResolveIdentifierResponse{matched}, "")
		if len(entries) != 1 {
			return unavailable
		}
		entries[0].Extra["handle"] = contact.slug
		id, err := c.saveLinkedInOpen(ctx, contact, entries[0].DirectoryEntry)
		if err != nil || id == 0 {
			return unavailable
		}
		if matched.UserInfo != nil && usableSearchAvatar(matched.UserInfo.Avatar) {
			// Bind the connector callback to the exact login that verified this member.
			photo := *matched.UserInfo.Avatar
			photo.Get = func(ctx context.Context) ([]byte, error) {
				if !sameLogin() {
					return nil, context.Canceled
				}
				return matched.UserInfo.Avatar.Get(ctx)
			}
			go c.applySearchAvatar(target, matched.UserID, &photo)
		}
		return linkedInOpenResult{State: "available", PersonID: id}
	})
}

func (c *Core) shareLinkedInOpen(ctx context.Context, key linkedInOpenKey, run func() linkedInOpenResult) linkedInOpenResult {
	c.dir.mu.Lock()
	now := c.now()
	for key, check := range c.dir.linkedInOpens {
		if !check.expires.IsZero() && !now.Before(check.expires) {
			delete(c.dir.linkedInOpens, key)
		}
	}
	if check := c.dir.linkedInOpens[key]; check != nil {
		c.dir.mu.Unlock()
		select {
		case <-check.done:
			return check.result
		case <-ctx.Done():
			return linkedInOpenResult{State: "unavailable"}
		}
	}
	check := &linkedInOpenCheck{done: make(chan struct{})}
	if c.dir.linkedInOpens == nil {
		c.dir.linkedInOpens = make(map[linkedInOpenKey]*linkedInOpenCheck)
	}
	c.dir.linkedInOpens[key] = check
	c.dir.mu.Unlock()

	result := run()
	c.dir.mu.Lock()
	check.result = result
	if result.State == "available" {
		delete(c.dir.linkedInOpens, key)
	} else {
		check.expires = c.now().Add(linkedInOpenCooldown)
	}
	close(check.done)
	c.dir.mu.Unlock()
	return result
}

func linkedInCandidateSlug(value, id string) string {
	if decoded, err := url.PathUnescape(value); err == nil {
		value = decoded
	}
	if strings.EqualFold(value, id) || strings.HasPrefix(strings.ToLower(value), "acoaa") {
		return ""
	}
	return store.LinkedInProfileSlug("https://www.linkedin.com/in/" + url.PathEscape(value))
}

// verifyLinkedInOpen keeps candidate identities private until every distinct result can be
// checked. Missing data, conflicting slugs and oversized responses fail closed.
func verifyLinkedInOpen(slug string, results []*bridgev2.ResolveIdentifierResponse,
	read func([]string) (map[string]string, error)) *bridgev2.ResolveIdentifierResponse {
	type candidate struct {
		response *bridgev2.ResolveIdentifierResponse
		slug     string
	}
	candidates := make(map[string]candidate)
	for _, result := range results {
		if result == nil || result.UserID == "" {
			return nil
		}
		id := string(result.UserID)
		c, seen := candidates[id]
		if !seen {
			if len(candidates) == publicHandleBatchSize {
				return nil
			}
			c.response = result
		}
		if result.UserInfo != nil {
			for _, identifier := range result.UserInfo.Identifiers {
				raw, ok := strings.CutPrefix(identifier, "linkedin-public:")
				if !ok {
					continue
				}
				if next := linkedInCandidateSlug(raw, id); next != "" {
					if c.slug != "" && c.slug != next {
						return nil
					}
					c.slug, c.response = next, result
				}
			}
		}
		candidates[id] = c
	}
	var missing []string
	for id, c := range candidates {
		if c.slug == "" {
			missing = append(missing, id)
		}
	}
	var handles map[string]string
	if len(missing) != 0 {
		var err error
		slices.Sort(missing)
		handles, err = read(missing)
		if err != nil {
			return nil
		}
	}
	var matched *bridgev2.ResolveIdentifierResponse
	for id, c := range candidates {
		verified := c.slug
		if verified == "" {
			verified = linkedInCandidateSlug(handles[id], id)
		}
		if verified == "" {
			return nil
		}
		if verified == slug {
			if matched != nil {
				return nil
			}
			matched = c.response
		}
	}
	return matched
}

func (c *Core) saveLinkedInOpen(ctx context.Context, contact linkedInOpenContact, entry store.DirectoryEntry) (int64, error) {
	key := "linkedin/" + entry.NativeID
	forgotten, err := c.Store.ForgottenKeys(ctx, []string{key})
	if err != nil || forgotten[key] {
		return 0, err
	}
	ids, err := c.Store.ImportIdentities(ctx, contact.account, store.OriginSearch, 0, []store.DirectoryEntry{entry})
	if err != nil {
		return 0, err
	}
	change, err := c.people.Recompute(ctx)
	if err != nil {
		return 0, err
	}
	c.publishPeopleChange(change)
	// The normal grouping rules enforce same-account uniqueness and preserve explicit splits.
	var personID int64
	err = c.Store.DB.QueryRowContext(ctx, `
		SELECT a.person_id FROM most_person_identity a JOIN most_person_identity l ON l.person_id=a.person_id
		WHERE a.identity_id=? AND l.identity_id=?`, contact.id, ids[0]).Scan(&personID)
	return personID, err
}
