package api

import (
	"context"
	"errors"
	"slices"
	"strings"

	"maunium.net/go/mautrix/bridgev2"

	"most/core/localmx"
	"most/core/networks"
	"most/core/people"
	"most/core/store"
)

const (
	directPhone = "phone"
	directEmail = "email"
	// directIdentity is a contact multi-send route that starts the 1:1 with the person's exact
	// identity on the exact account (outbound.md "Sending, status and retry"): Address is the
	// identity's native ID on Network.
	directIdentity = "identity"
)

// DirectAddressRoute is the exact new-chat destination a locally available account can prepare.
type DirectAddressRoute struct {
	Network    string
	AccountID  string
	Address    string
	Kind       string
	IdentityID int64
}

type directAddress struct {
	kind, value string
	identityID  int64
}

// directAddressRoutes enumerates routes without querying or modifying any provider. A caller
// supplies either a canonical person, or the destination explicitly entered in the chooser.
func (c *Core) directAddressRoutes(profileID string, personID int64, phone, email string) ([]DirectAddressRoute, error) {
	if personID != 0 && (phone != "" || email != "") || phone != "" && email != "" {
		return nil, errors.New("choose one direct recipient")
	}
	ctx := c.ctx
	allowed, all, err := c.reads.ProfileAccounts(ctx, profileID)
	if err != nil {
		return nil, err
	}
	var addresses []directAddress
	switch {
	case personID != 0:
		person, err := c.people.Person(ctx, personID)
		if err != nil || person == nil {
			return nil, err
		}
		addresses, err = c.directPersonAddresses(ctx, person, profileID, allowed, all)
		if err != nil {
			return nil, err
		}
	case phone != "":
		if n := people.NormalizePhone(phone, ""); n != "" {
			addresses = []directAddress{{kind: directPhone, value: n}}
		}
	case email != "":
		if a := composeAddress(email); a != "" {
			addresses = []directAddress{{kind: directEmail, value: a}}
		}
	}
	return c.addressRoutesFor(profileID, allowed, all, addresses)
}

func (c *Core) directPersonAddresses(ctx context.Context, person *people.PersonDetail, profileID string, allowed map[string]bool, all bool) ([]directAddress, error) {
	if person == nil || person.IsSelf {
		return nil, nil
	}
	explicit, err := c.chatPhoneRecipients(ctx, profileID, person.PersonSummary)
	if err != nil {
		return nil, err
	}
	if !all {
		_, persons, err := c.reads.ProfileScope(ctx, profileID)
		if err != nil || !visibleDirectPerson(person.PersonSummary, persons, allowed) && len(explicit) == 0 {
			return nil, err
		}
	}
	var out []directAddress
	seen := map[[2]string]bool{}
	add := func(kind, value string, identity int64) {
		key := [2]string{kind, value}
		if value != "" && !seen[key] {
			seen[key] = true
			out = append(out, directAddress{kind, value, identity})
		}
	}
	for _, phone := range explicit {
		add(directPhone, phone, 0)
	}
	for _, identity := range person.Identities {
		if !all && !identityAddressInAccounts(identity, allowed) {
			continue
		}
		for _, phone := range identity.Phones {
			add(directPhone, people.NormalizePhone(phone, ""), identity.ID)
		}
		for _, key := range people.KeysFromNativeID(identity.Network, identity.NativeID) {
			if key[0] == directPhone {
				add(directPhone, key[1], identity.ID)
			}
		}
		for _, email := range identity.Emails {
			add(directEmail, composeAddress(email), identity.ID)
		}
	}
	return out, nil
}

func visibleDirectPerson(person *people.PersonSummary, persons map[int64]bool, allowed map[string]bool) bool {
	return persons[person.ID] || slices.ContainsFunc(person.Identities, func(i *people.IdentityInfo) bool {
		return identityAddressInAccounts(i, allowed)
	})
}

func identityAddressInAccounts(identity *people.IdentityInfo, accounts map[string]bool) bool {
	// Device contacts are local address-book entries. Other networks must be known to an
	// account in this profile before providing addresses.
	if identity.Network == "androidcontacts" || identity.Network == "maccontacts" || identity.Network == "qrcontacts" {
		return true
	}
	return slices.ContainsFunc(identity.Sources, func(source *store.IdentitySource) bool {
		return accounts[source.AccountID] && source.Origin != store.OriginSearch && source.Origin != store.OriginLookup
	})
}

// identityObservedInAccounts reports whether an account in the profile observed the identity in
// any way, including its own live search or lookup (people.md "Tiers and directory identities":
// the person's details use account-scoped observations from every tier). It never makes the
// identity's phones or emails addresses; identityAddressInAccounts decides that.
func identityObservedInAccounts(identity *people.IdentityInfo, accounts map[string]bool) bool {
	return identityAddressInAccounts(identity, accounts) || slices.ContainsFunc(identity.Sources, func(source *store.IdentitySource) bool {
		return accounts[source.AccountID]
	})
}

// searchRouteAccounts lists the profile's accounts that found a chat identity only through their
// own live search or lookup: the exact accounts that can start its 1:1 (views.md "Opening a
// person"). It is nil when the identity is an address in the profile or no account found it.
func searchRouteAccounts(identity *people.IdentityInfo, accounts map[string]bool) map[string]bool {
	if identityAddressInAccounts(identity, accounts) || !isChatNetwork(identity.Network) || len(identity.Phones) > 0 || len(identity.Emails) > 0 {
		return nil
	}
	var out map[string]bool
	for _, source := range identity.Sources {
		if accounts[source.AccountID] && (source.Origin == store.OriginSearch || source.Origin == store.OriginLookup) {
			if out == nil {
				out = map[string]bool{}
			}
			out[source.AccountID] = true
		}
	}
	return out
}

// newChatIdentitiesInAccounts keeps the identities a profile's accounts can start a 1:1 with: an
// address in the profile, or a chat identity one of its accounts found by its own search or
// lookup, returned with those exact accounts by identity ID.
func newChatIdentitiesInAccounts(identities []*people.IdentityInfo, allowed map[string]bool) ([]*people.IdentityInfo, map[int64]map[string]bool) {
	searchRoutes := map[int64]map[string]bool{}
	kept := slices.DeleteFunc(slices.Clone(identities), func(i *people.IdentityInfo) bool {
		if identityAddressInAccounts(i, allowed) {
			return false
		}
		if routes := searchRouteAccounts(i, allowed); routes != nil {
			searchRoutes[i.ID] = routes
			return false
		}
		return true
	})
	return kept, searchRoutes
}

// newChatOptionInScope reports whether a new-chat option belongs to the profile: its account is in
// the profile and, for an identity found only by search or lookup, is an account that found it.
func newChatOptionInScope(option *NewChatOption, allowed map[string]bool, all bool, searchRoutes map[int64]map[string]bool) bool {
	if all {
		return true
	}
	if option.AccountID == "" || !allowed[option.AccountID] {
		return false
	}
	routes := searchRoutes[option.IdentityID]
	return routes == nil || routes[option.AccountID]
}

func (c *Core) addressRoutesFor(profileID string, allowed map[string]bool, all bool, addresses []directAddress) ([]DirectAddressRoute, error) {
	var routes []DirectAddressRoute
	havePhone := slices.ContainsFunc(addresses, func(a directAddress) bool { return a.kind == directPhone })
	haveEmail := slices.ContainsFunc(addresses, func(a directAddress) bool { return a.kind == directEmail })
	add := func(address directAddress, network, account string) {
		routes = append(routes, DirectAddressRoute{Network: network, AccountID: account,
			Address: address.value, Kind: address.kind, IdentityID: address.identityID})
	}
	bridgeAccounts := func(network, kind string) {
		for _, account := range c.chatCaps(network).Accounts {
			if !account.StartChat || (!all && !allowed[account.AccountID]) {
				continue
			}
			for _, address := range addresses {
				if address.kind == kind {
					add(address, network, account.AccountID)
				}
			}
		}
	}
	if havePhone {
		bridgeAccounts("gmessages", directPhone)
	}
	if haveEmail {
		bridgeAccounts("googlechat", directEmail)
		accounts, err := c.emailComposeAccounts(profileID)
		if err != nil {
			return nil, err
		}
		for _, account := range accounts {
			network, _, _ := strings.Cut(account.ID, ":")
			for _, address := range addresses {
				if address.kind == directEmail {
					add(address, network, account.ID)
				}
			}
		}
	}
	return routes, nil
}

func supportedDirectAddress(network, kind string) bool {
	if network == "gmessages" {
		return kind == directPhone
	}
	return kind == directEmail && networks.StartsByEmail(network)
}

// openAddressRoute opens the reviewed DM through exactly the listed provider login. A failure
// from this operation is never a signal to substitute another destination or sending account.
func (c *Core) openAddressRoute(ctx context.Context, route DirectAddressRoute) (*store.Conversation, error) {
	if route.Kind == directIdentity {
		return c.openIdentityRoute(ctx, route)
	}
	if route.AccountID == "" || !supportedDirectAddress(route.Network, route.Kind) {
		return nil, errors.New("this route can't open an in-app chat")
	}
	if route.Kind == directPhone && (route.Address == "" || people.NormalizePhone(route.Address, "") != route.Address) ||
		route.Kind == directEmail && (route.Address == "" || composeAddress(route.Address) != route.Address) {
		return nil, errors.New("invalid chat destination")
	}
	h, logins, err := c.chatLogins(route.Network)
	if err != nil {
		return nil, err
	}
	for _, login := range logins {
		if localmx.AccountID(route.Network, login.ID) == route.AccountID {
			if _, ok := login.Client.(bridgev2.IdentifierResolvingNetworkAPI); ok && h.br.Network.GetCapabilities().Provisioning.ResolveIdentifier.CreateDM {
				conv, err := c.openDMContext(ctx, route.Network, login, route.Address)
				if err != nil {
					return nil, err
				}
				if conv == nil || conv.Network != route.Network || conv.AccountID != route.AccountID || conv.Kind != "dm" || conv.Request {
					return nil, errors.New("the network did not return a chat on the selected account")
				}
				return conv, nil
			}
			break
		}
	}
	return nil, errors.New("the selected account can't start this chat")
}

// scopedNewChatOptions adds address-backed routes to identity-backed routes. Phone and mail
// addresses continue to belong to the source identity even when another network delivers them.
func (c *Core) scopedNewChatOptions(ctx context.Context, person *people.PersonDetail, profileID string) []*NewChatOption {
	allowed, all, err := c.reads.ProfileAccounts(ctx, profileID)
	if err != nil {
		return nil
	}
	addresses, err := c.directPersonAddresses(ctx, person, profileID, allowed, all)
	if err != nil {
		return nil
	}
	routes, err := c.addressRoutesFor(profileID, allowed, all, addresses)
	if err != nil {
		return nil
	}
	byKind := map[string]int{}
	for _, address := range addresses {
		byKind[address.kind]++
	}
	scoped := *person
	// A chat identity this profile's account found only by its own search or lookup can be
	// written to on that exact account; sending starts the chat (views.md "Opening a person").
	var searchRoutes map[int64]map[string]bool
	if !all {
		summary := *scoped.PersonSummary
		summary.Identities, searchRoutes = newChatIdentitiesInAccounts(summary.Identities, allowed)
		scoped.PersonSummary = &summary
	}
	out := c.steamChatOptions(&scoped, allowed, all)
	for _, option := range c.newChatOptions(&scoped) {
		if !newChatOptionInScope(option, allowed, all, searchRoutes) {
			continue
		}
		if option.Network == "gmessages" && slices.ContainsFunc(routes, func(r DirectAddressRoute) bool {
			return r.Network == option.Network && r.AccountID == option.AccountID
		}) {
			continue
		}
		out = append(out, option)
	}
	for _, route := range routes {
		if !supportedDirectAddress(route.Network, route.Kind) {
			continue // SMTP is offered in the email composer, which has a subject line.
		}
		if byKind[route.Kind] == 1 && slices.ContainsFunc(person.Channels, func(ch *people.Channel) bool {
			return ch.AccountID == route.AccountID && ch.Kind == "dm" && !ch.Request
		}) {
			continue
		}
		option := &NewChatOption{Network: route.Network, DisplayName: networkDisplayName(route.Network),
			AccountID: route.AccountID, IdentityID: route.IdentityID, Handle: route.Address, Available: true,
			Address: route.Address}
		if h, login, err := c.chatLogin(route.Network, route.AccountID); err == nil {
			option.Media = c.dmMediaOf(h, login)
		}
		out = append(out, option)
	}
	return out
}

func (c *Core) scopedPersonEmailAddresses(ctx context.Context, person *people.PersonDetail, profileID string) ([]emailAddress, error) {
	allowed, all, err := c.reads.ProfileAccounts(ctx, profileID)
	if err != nil {
		return nil, err
	}
	addresses, err := c.directPersonAddresses(ctx, person, profileID, allowed, all)
	if err != nil {
		return nil, err
	}
	accounts, err := c.emailComposeAccounts(profileID)
	if err != nil {
		return nil, err
	}
	out := []emailAddress{}
	for _, address := range addresses {
		if address.kind != directEmail || len(accounts) == 0 {
			continue
		}
		a := emailAddress{Address: address.value, Accounts: accounts, DefaultAccountID: c.defaultEmailAccountFrom(address.value, accounts)}
		for _, acc := range accounts {
			if a.DefaultAccountID == acc.ID {
				a.DefaultAccount = acc.Address
				break
			}
		}
		out = append(out, a)
	}
	return out, nil
}

// openIdentityRoute starts (or finds) the 1:1 with the route's exact identity on its exact account.
// A failure is never a signal to try another account or identity.
func (c *Core) openIdentityRoute(ctx context.Context, route DirectAddressRoute) (*store.Conversation, error) {
	if route.AccountID == "" || route.Address == "" || !isChatNetwork(route.Network) || isEmailNetwork(route.Network) {
		return nil, errors.New("this route can't open an in-app chat")
	}
	var identityID int64
	if err := c.Store.DB.QueryRowContext(ctx, `SELECT id FROM most_identity WHERE network = ? AND native_id = ?`,
		route.Network, route.Address).Scan(&identityID); err != nil {
		return nil, errReviewedAddressUnavailable
	}
	conv, err := c.startChat(identityID, route.AccountID)
	if err != nil {
		return nil, err
	}
	if conv == nil || conv.Network != route.Network || conv.AccountID != route.AccountID || conv.Kind != "dm" || conv.Request {
		return nil, errors.New("the network did not return a chat on the selected account")
	}
	return conv, nil
}

// identityRouteKnown reports whether the account knows the identity directly, from a chat, its
// directory or its email, and not from a live search or lookup (outbound.md "Sending, status and
// retry").
func identityRouteKnown(identity *people.IdentityInfo, accountID string) bool {
	return slices.ContainsFunc(identity.Sources, func(src *store.IdentitySource) bool {
		return src.AccountID == accountID && src.Origin != store.OriginSearch && src.Origin != store.OriginLookup
	})
}
