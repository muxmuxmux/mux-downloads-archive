package api

import (
	"strings"

	"most/core/people"
	"most/core/store"
)

// exactEmailPeople uses only account-scoped local records. A linked identity in
// a different account is not evidence that this address belongs in a result.
func (c *Core) exactEmailPeople(address, profileID string, rail *store.HubFilter) (map[int64][]int64, error) {
	mailAccounts, sourceAccounts, err := c.exactEmailAccounts(profileID, rail)
	if err != nil {
		return nil, err
	}
	return c.reads.EmailAddressPeople(c.ctx, people.NormalizeEmail(address), mailAccounts, sourceAccounts, rail == nil)
}

func (c *Core) exactEmailAccounts(profileID string, rail *store.HubFilter) ([]string, []string, error) {
	allowed, all, err := c.reads.ProfileAccounts(c.ctx, profileID)
	if err != nil {
		return nil, nil, err
	}
	accounts, err := c.reads.ListAccounts(c.ctx)
	if err != nil {
		return nil, nil, err
	}
	var mailAccounts, sourceAccounts []string
	for _, account := range accounts {
		if !all && !allowed[account.ID] {
			continue
		}
		if rail != nil && ((len(rail.AccountIDs) > 0 && !containsStr(rail.AccountIDs, account.ID)) ||
			(len(rail.Networks) > 0 && !containsStr(rail.Networks, account.Network))) {
			continue
		}
		sourceAccounts = append(sourceAccounts, account.ID, store.FileImportAccountID(account.ID))
		if account.Kind == "email" {
			mailAccounts = append(mailAccounts, account.ID)
		}
	}
	return mailAccounts, sourceAccounts, nil
}

// When searching a scoped address, render the address-bearing identity. A
// merged person's canonical name or picture can come from a different profile.
func scopedEmailPerson(p *people.PersonSummary, identityIDs []int64, address string) *people.PersonSummary {
	projected := *p
	projected.DisplayName, projected.Avatar = address, ""
	projected.Identities, projected.Networks = nil, nil
	for _, id := range identityIDs {
		for _, ii := range p.Identities {
			if ii.ID != id {
				continue
			}
			projected.Identities = append(projected.Identities, ii)
			if !containsStr(projected.Networks, ii.Network) {
				projected.Networks = append(projected.Networks, ii.Network)
			}
			if projected.DisplayName == address && ii.DisplayName != "" {
				projected.DisplayName = ii.DisplayName
			}
			if projected.Avatar == "" && ii.Avatar != "" {
				projected.Avatar = ii.Avatar
			}
			break
		}
	}
	return &projected
}

func exactSearchAddress(raw string) string {
	address := composeAddress(raw)
	// A typeahead prefix is not a complete address. Require a dotted domain.
	if domain := address[strings.LastIndexByte(address, '@')+1:]; !strings.Contains(domain, ".") || strings.HasSuffix(domain, ".") {
		return ""
	}
	return address
}
