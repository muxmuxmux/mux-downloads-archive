package api

import (
	"context"

	"maunium.net/go/mautrix/id"

	"most/core/logos"
	"most/core/people"
	"most/core/sources/gmail"
	"most/core/store"
)

func (c *Core) queueRecentRecipientLogos(ctx context.Context) {
	if done, err := c.Store.Meta(ctx, logoRecipientsBackfill); err != nil || done == "1" {
		return
	}
	items, err := c.reads.RecentLogoMail(ctx, logoRecentMailLimit)
	if err != nil || len(items) == 0 {
		return
	}
	for _, itemID := range items {
		c.queueFaviconArrival("", itemID)
	}
	c.logos.mu.Lock()
	c.logos.backfill = c.logos.favicons
	c.logos.mu.Unlock()
}

// mailRecipientKeys only considers the addresses on the saved, connected account's message.
// The caller supplies Bcc read from the retained outgoing copy, as the reader does.
func (c *Core) mailRecipientKeys(ctx context.Context, item *store.Item, p *gmail.Payload, bcc []gmail.Address) (map[string]bool, error) {
	account, err := c.reads.GetAccount(ctx, item.AccountID)
	if err != nil || account == nil || account.Kind != "email" {
		return nil, err
	}
	login, address := people.NormalizeEmail(account.LoginID), people.NormalizeEmail(account.RemoteName)
	keys := map[string]bool{}
	for _, recipients := range [][]gmail.Address{p.To, p.Cc, bcc} {
		for _, recipient := range recipients {
			addr := people.NormalizeEmail(recipient.Addr)
			if addr != "" && addr != login && addr != address {
				keys[addr] = true
			}
		}
	}
	return keys, nil
}

func (c *Core) dueRecipientAddresses(ctx context.Context, items map[int64]struct{}) (map[string]bool, error) {
	keys := map[string]bool{}
	due := map[string]bool{}
	for itemID := range items {
		item, err := c.reads.GetItem(ctx, itemID)
		if err != nil {
			return nil, err
		}
		if item == nil || item.Kind != "email" || item.Redacted || item.RelationType != "" {
			continue
		}
		p, err := gmail.DecodePayload(item.Payload)
		if err != nil {
			continue
		}
		addresses, err := c.mailRecipientKeys(ctx, item, p, c.cachedOutgoingBCC(item))
		if err != nil {
			return nil, err
		}
		for address := range addresses {
			domain := logos.OrgDomain(logos.DomainOf(address))
			if domain == "" {
				continue
			}
			if _, checked := due[domain]; !checked {
				due[domain] = c.logoDue(ctx, domain, store.LogoFavicon)
			}
			if due[domain] {
				keys[address] = true
			}
		}
	}
	return keys, nil
}

func (c *Core) recipientFaviconDomains(ctx context.Context, keys map[string]bool) (map[string]string, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	// This is only a private eligibility check for stored recipients. Nothing from these
	// unscoped contact matches is published to the reader.
	contacts, err := c.emailHeaderContacts(&store.Item{}, keys, nil, true)
	if err != nil {
		return nil, err
	}
	return c.people.RecipientWebsiteDomains(ctx, recipientPeople(keys, contacts))
}

func recipientPeople(keys map[string]bool, contacts map[string]emailHeaderContact) map[string]int64 {
	ids := make(map[string]int64, len(keys))
	for address := range keys {
		ids[address] = contacts[address].PersonID
	}
	return ids
}

// cachedRecipientFavicons supplies only public pictures for the exact already-visible roles;
// no contact information is copied into the result for an unmatched address.
func (c *Core) cachedRecipientFavicons(ctx context.Context, item *store.Item, p *gmail.Payload, display emailDisplay) (map[string]string, error) {
	set, err := c.reads.LogoSettings(ctx)
	if err != nil || !set.Favicon {
		return nil, err
	}
	keys, err := c.mailRecipientKeys(ctx, item, p, display.BCC)
	if err != nil || len(keys) == 0 {
		return nil, err
	}
	// Filter to cached icons before resolving eligibility, so an email showing initials does
	// not repeatedly scan person evidence or make any lookup.
	byDomain := map[string]string{}
	for addr := range keys {
		domain := logos.OrgDomain(logos.DomainOf(addr))
		if _, checked := byDomain[domain]; checked {
			continue
		}
		byDomain[domain] = ""
		if domain == "" {
			continue
		}
		logo, err := c.reads.SenderLogo(ctx, domain, store.LogoFavicon)
		if err != nil {
			return nil, err
		}
		if logo.Usable() {
			if _, err := c.blobs.PathFor(id.ContentURIString(logo.Blob)); err == nil {
				byDomain[domain] = logo.Blob
			}
		}
	}
	ids := recipientPeople(keys, display.Contacts)
	any := false
	for addr := range ids {
		if byDomain[logos.OrgDomain(logos.DomainOf(addr))] != "" {
			any = true
			break
		}
	}
	if !any {
		return nil, nil
	}
	domains, err := c.people.RecipientWebsiteDomains(ctx, ids)
	if err != nil {
		return nil, err
	}
	icons := map[string]string{}
	for address, domain := range domains {
		if avatar := byDomain[domain]; avatar != "" {
			icons[address] = avatar
		}
	}
	return icons, nil
}

// participantIcons returns the cached website icons of email thread participants that have no
// picture of their own, by address, under the same person, domain, authentication and lookalike
// rules as the email header (sender-logos.md "Website icons"). A person who pinned initials keeps
// them.
func (c *Core) participantIcons(ctx context.Context, recipients map[string]int64) (map[string]string, error) {
	if c.people == nil || c.blobs == nil || len(recipients) == 0 {
		return nil, nil
	}
	set, err := c.reads.LogoSettings(ctx)
	if err != nil || !set.Favicon {
		return nil, err
	}
	byDomain := map[string]string{}
	eligible := map[string]int64{}
	for addr, person := range recipients {
		domain := logos.OrgDomain(logos.DomainOf(addr))
		if domain == "" {
			continue
		}
		icon, checked := byDomain[domain]
		if !checked {
			logo, err := c.reads.SenderLogo(ctx, domain, store.LogoFavicon)
			if err != nil {
				return nil, err
			}
			if logo.Usable() {
				if _, err := c.blobs.PathFor(id.ContentURIString(logo.Blob)); err == nil {
					icon = logo.Blob
				}
			}
			byDomain[domain] = icon
		}
		if icon != "" {
			eligible[addr] = person
		}
	}
	if len(eligible) == 0 {
		return nil, nil
	}
	persons := []int64{}
	for _, person := range eligible {
		if person > 0 {
			persons = append(persons, person)
		}
	}
	pinned, err := c.reads.PersonsPinnedInitials(ctx, persons)
	if err != nil {
		return nil, err
	}
	for addr, person := range eligible {
		if pinned[person] {
			delete(eligible, addr)
		}
	}
	domains, err := c.people.RecipientWebsiteDomains(ctx, eligible)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for addr, domain := range domains {
		if icon := byDomain[domain]; icon != "" {
			out[addr] = icon
		}
	}
	return out, nil
}
