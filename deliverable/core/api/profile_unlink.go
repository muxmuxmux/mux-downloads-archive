package api

import (
	"context"
	"slices"
	"strings"

	"most/core/people"
	"most/core/store"
)

func (c *Core) profileUnlinkable(ctx context.Context, person *people.PersonDetail, profileID string, routes []personDefaultRoute) ([]int64, error) {
	if person == nil || len(person.Identities) < 2 {
		return nil, nil
	}
	profileID = canonicalNewChatProfile(profileID)
	if profileID != store.EverythingProfile {
		profile, err := c.Store.GetProfile(ctx, profileID)
		if err != nil || profile == nil {
			return nil, err
		}
	}
	scope, err := c.newChatSelectionScope(profileID)
	if err != nil {
		return nil, err
	}
	accounts, err := c.Store.ListAccounts(ctx)
	if err != nil {
		return nil, err
	}
	var out []int64
	for _, identity := range person.Identities {
		if identity.Network == "localaddress" || identity.Network == "androidcalllog" || identity.Network == "androidsms" {
			continue
		}
		accountAddress := slices.ContainsFunc(routes, func(route personDefaultRoute) bool {
			return slices.Contains(route.IdentityIDs, identity.ID)
		})
		card := identity.Network == "androidcontacts" || identity.Network == "maccontacts" || identity.Network == "qrcontacts"
		manual := identity.Source == "manual" && (scope.all || identityAddressInAccounts(identity, scope.accounts))
		if !accountAddress && !card && !manual {
			continue
		}
		if person.IsSelf && (!manual || slices.Contains(person.SelfMarked, identity.ID)) {
			continue
		}
		owned, err := c.profileIdentityIsOwned(identity, accounts)
		if err != nil {
			return nil, err
		}
		if !owned {
			out = append(out, identity.ID)
		}
	}
	return out, nil
}

func (c *Core) profileIdentityIsOwned(identity *people.IdentityInfo, accounts []*store.Account) (bool, error) {
	for _, account := range accounts {
		login := account.LoginID
		if login == "" {
			continue
		}
		if identity.Network == account.Network && identity.NativeID == login {
			return true, nil
		}
		if identity.Network == "whatsapp" && account.Network == "whatsapp" {
			if lid, ok := strings.CutPrefix(identity.NativeID, "lid-"); ok {
				aliases, err := c.whatsappRosterAliases(login, []any{lid})
				if err != nil {
					return false, err
				}
				if aliases[lid] == login {
					return true, nil
				}
			}
		}
		if email := people.MatchEmail(login); email != "" {
			if slices.ContainsFunc(identity.Emails, func(address string) bool { return people.MatchEmail(address) == email }) {
				return true, nil
			}
		}
		if account.Network == "whatsapp" {
			if phone := people.NormalizePhone("+"+login, ""); phone != "" && slices.Contains(identity.Phones, phone) {
				return true, nil
			}
		}
	}
	return false, nil
}

func exactProfileUnlink(ids, allowed []int64, total int, routes []personDefaultRoute) bool {
	if len(ids) == 0 || len(ids) >= total {
		return false
	}
	stable := slices.Clone(ids)
	slices.Sort(stable)
	if len(slices.Compact(slices.Clone(stable))) != len(stable) ||
		slices.ContainsFunc(stable, func(id int64) bool { return !slices.Contains(allowed, id) }) {
		return false
	}
	return len(stable) == 1 || slices.ContainsFunc(routes, func(route personDefaultRoute) bool {
		expected := slices.Clone(route.IdentityIDs)
		slices.Sort(expected)
		return slices.Equal(stable, expected)
	})
}
