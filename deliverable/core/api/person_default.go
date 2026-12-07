package api

import (
	"context"
	"strings"

	"maunium.net/go/mautrix/id"

	"most/core/localmx"
	"most/core/networks"
	"most/core/people"
	"most/core/store"
)

type personDefaultRoute struct {
	store.DefaultChannel
	Network     string  `json:"network"`
	Recipient   string  `json:"recipient"`
	IdentityIDs []int64 `json:"identity_ids,omitempty"`
}

func (c *Core) exactDefaultPeer(ctx context.Context, person *people.PersonDetail, network, receiver string, ids []int64) ([]int64, string, string, error) {
	var aliases map[string]string
	if network == "whatsapp" {
		var lids []any
		for _, identity := range person.Identities {
			if lid, ok := strings.CutPrefix(identity.NativeID, "lid-"); identity.Network == network && ok {
				lids = append(lids, lid)
			}
		}
		var err error
		aliases, err = c.whatsappRosterAliases(receiver, lids)
		if err != nil {
			return nil, "", "", err
		}
	}
	canonical := func(native string) string {
		if lid, ok := strings.CutPrefix(native, "lid-"); ok && aliases[lid] != "" {
			return aliases[lid]
		}
		return native
	}
	linked := map[int64]bool{}
	for _, identity := range person.Identities {
		linked[identity.ID] = true
	}
	var target, label string
	for _, identityID := range ids {
		identity, err := c.Store.GetIdentity(ctx, identityID)
		if err != nil {
			return nil, "", "", err
		}
		if identity == nil || identity.Network != network {
			return nil, "", "", nil
		}
		peer := canonical(identity.NativeID)
		if peer == receiver {
			continue
		}
		if !linked[identityID] || (target != "" && (target != peer || network != "whatsapp")) {
			return nil, "", "", nil
		}
		target, label = peer, peer
	}
	if target == "" {
		return nil, "", "", nil
	}
	var exact []int64
	for _, identity := range person.Identities {
		if identity.Network == network && canonical(identity.NativeID) == target {
			exact = append(exact, identity.ID)
			if network != "whatsapp" && identity.Username != "" {
				label = identity.Username
			}
		}
	}
	if network == "whatsapp" {
		if phone := people.NormalizePhone("+"+target, ""); phone != "" {
			label = phone
		}
	}
	return exact, target, label, nil
}

func selectPersonDefault(want *store.DefaultChannel, routes []personDefaultRoute) *store.DefaultChannel {
	if want == nil {
		return nil
	}
	var found *store.DefaultChannel
	for _, route := range routes {
		if route.ConversationID != want.ConversationID || !strings.EqualFold(route.Address, want.Address) ||
			(want.AccountID != "" && route.AccountID != want.AccountID) || (want.Peer != "" && route.Peer != want.Peer) {
			continue
		}
		if found != nil {
			return nil
		}
		value := route.DefaultChannel
		found = &value
	}
	return found
}

func (c *Core) scopedPersonDefault(ctx context.Context, person *people.PersonDetail, profileID string) (*store.DefaultChannel, []personDefaultRoute, error) {
	routes, err := c.personDefaultRoutes(ctx, person, profileID)
	if err != nil {
		return nil, nil, err
	}
	want, err := c.Store.PersonDefaultChannel(ctx, person.ID)
	return selectPersonDefault(want, routes), routes, err
}

func (c *Core) personDefaultRoutes(ctx context.Context, person *people.PersonDetail, profileID string) ([]personDefaultRoute, error) {
	if person == nil || person.IsSelf {
		return nil, nil
	}
	scope, err := c.newChatSelectionScope(profileID)
	if err != nil {
		return nil, err
	}
	var out []personDefaultRoute
	for _, channel := range person.Channels {
		if channel.Kind != "dm" || channel.Request || !scope.conversation(channel.ID) || !scope.account(channel.AccountID) {
			continue
		}
		network, portal, ok := localmx.ParseRoomID(id.RoomID(channel.NativeID))
		if !ok || network != channel.Network {
			continue
		}
		if _, err := networks.Get(network); err != nil {
			continue
		}
		receiver := portal.Receiver
		if receiver == "" && network == "googlechat" {
			receiver = localmx.LoginOfAccount(network, channel.AccountID)
		}
		if receiver == "" || localmx.AccountID(network, receiver) != channel.AccountID {
			continue
		}
		ids, err := c.Store.ConversationIdentities(ctx, channel.ID)
		if err != nil {
			return nil, err
		}
		peerIDs, peer, recipient, err := c.exactDefaultPeer(ctx, person, network, string(receiver), ids)
		if err != nil {
			return nil, err
		}
		if len(peerIDs) == 0 {
			continue
		}
		out = append(out, personDefaultRoute{DefaultChannel: store.DefaultChannel{ConversationID: channel.ID, AccountID: channel.AccountID, Peer: peer},
			Network: network, Recipient: recipient, IdentityIDs: peerIDs})
	}
	mail, err := c.scopedPersonEmailAddresses(ctx, person, profileID)
	if err != nil {
		return nil, err
	}
	for _, option := range mail {
		var ids []int64
		for _, identity := range person.Identities {
			for _, email := range identity.Emails {
				if strings.EqualFold(email, option.Address) {
					ids = append(ids, identity.ID)
					break
				}
			}
		}
		if len(ids) != 1 {
			ids = nil
		}
		for _, account := range option.Accounts {
			out = append(out, personDefaultRoute{DefaultChannel: store.DefaultChannel{Address: option.Address, AccountID: account.ID},
				Network: strings.SplitN(account.ID, ":", 2)[0], Recipient: option.Address, IdentityIDs: ids})
		}
	}
	return out, nil
}
