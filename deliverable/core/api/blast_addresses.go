package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"

	"most/core/localmx"
	"most/core/outbound"
	"most/core/people"
	"most/core/sources/gmail"
	"most/core/store"
)

const blastAddressPrefix = "address:"

var errReviewedAddressUnavailable = outbound.RouteUnavailable("the reviewed address is no longer available")

// Address route IDs are an encoding of an exact choice, not an authorization token.
// The choice is compared with the currently available routes and checked again before send.
func blastAddressID(route DirectAddressRoute) string {
	data, _ := json.Marshal([4]string{route.Network, route.AccountID, route.Kind, route.Address})
	return blastAddressPrefix + base64.RawURLEncoding.EncodeToString(data)
}

func parseBlastAddress(key string) (DirectAddressRoute, bool) {
	route, ok := decodeBlastAddressID(key)
	return route, ok && blastAddressAllowed(route)
}

func decodeBlastAddressID(key string) (DirectAddressRoute, bool) {
	packed, ok := strings.CutPrefix(key, blastAddressPrefix)
	if !ok || len(packed) > 2048 {
		return DirectAddressRoute{}, false
	}
	data, err := base64.RawURLEncoding.DecodeString(packed)
	if err != nil {
		return DirectAddressRoute{}, false
	}
	var fields [4]string
	if json.Unmarshal(data, &fields) != nil {
		return DirectAddressRoute{}, false
	}
	route := DirectAddressRoute{Network: fields[0], AccountID: fields[1], Kind: fields[2], Address: fields[3]}
	return route, key == blastAddressID(route) && route.AccountID != ""
}

func blastAddressAllowed(route DirectAddressRoute) bool {
	if route.Address == "" {
		return false
	}
	if route.Network == "gmessages" {
		return route.Kind == directPhone && people.NormalizePhone(route.Address, "") == route.Address
	}
	// Generic sources enter discovery only once their account has a configured sender.
	return isEmailNetwork(route.Network) && route.Kind == directEmail && composeAddress(route.Address) == route.Address
}

func (c *Core) validateBlastAddress(ctx context.Context, lane *store.BroadcastRecipient, thread string) (DirectAddressRoute, error) {
	route, ok := parseBlastAddress(lane.AddressRoute)
	return c.validateExactBlastAddress(ctx, lane, thread, route, ok)
}

func (c *Core) validateExactBlastAddress(ctx context.Context, lane *store.BroadcastRecipient, thread string,
	route DirectAddressRoute, ok bool) (DirectAddressRoute, error) {
	bad := errReviewedAddressUnavailable
	kind, memberID, err := store.ParseThreadID(thread)
	if !ok || err != nil || kind != 'p' || lane.PersonID == nil || memberID != *lane.PersonID ||
		route.Network != lane.Network || route.AccountID != lane.FrozenAccountID {
		return route, bad
	}
	account, err := c.Store.GetAccount(ctx, route.AccountID)
	if err != nil {
		return route, err
	} else if account == nil || account.Network != route.Network {
		return route, bad
	}
	person, err := c.people.Person(ctx, memberID)
	if err != nil {
		return route, err
	} else if person == nil || person.IsSelf {
		return route, bad
	}
	allowed, all, err := c.Store.ProfileAccounts(ctx, lane.ProfileID)
	if err != nil {
		return route, err
	} else if !all && !allowed[route.AccountID] {
		return route, bad
	}
	if route.Kind == directIdentity {
		// The exact identity must still be the person's and known to this account directly.
		for _, ii := range person.Identities {
			if ii.Network == route.Network && ii.NativeID == route.Address && identityRouteKnown(ii, route.AccountID) {
				return route, nil
			}
		}
		return route, bad
	}
	addresses, err := c.directPersonAddresses(ctx, person, lane.ProfileID, allowed, all)
	if err != nil {
		return route, err
	}
	for _, address := range addresses {
		if address.kind == route.Kind && address.value == route.Address {
			return route, nil
		}
	}
	return route, bad
}

func (s *broadcastSender) readyBlastAddress(ctx context.Context, lane *store.BroadcastRecipient) error {
	c := (*Core)(s)
	account, err := c.Store.GetAccount(ctx, lane.FrozenAccountID)
	if err != nil {
		return err
	}
	if account == nil || account.State != "CONNECTED" && account.State != "BACKFILLING" {
		return outbound.ErrOffline
	}
	if isEmailNetwork(lane.Network) {
		acc := c.gmailByID(lane.FrozenAccountID)
		if acc == nil {
			return outbound.ErrOffline
		}
		if !acc.CanSend() {
			return outbound.RouteUnavailable("the reviewed email account can no longer send")
		}
		return nil
	}
	_, logins, err := c.chatLogins(lane.Network)
	if err != nil {
		return outbound.ErrOffline
	}
	for _, login := range logins {
		if localmx.AccountID(lane.Network, login.ID) == lane.FrozenAccountID {
			return nil
		}
	}
	return outbound.ErrOffline
}

func (s *broadcastSender) sendBlastAddress(ctx context.Context, lane *store.BroadcastRecipient) error {
	c := (*Core)(s)
	route, ok := parseBlastAddress(lane.AddressRoute)
	if !ok {
		return errors.New("the reviewed address is unavailable")
	}
	if route.Kind == directEmail {
		account := c.gmailByID(route.AccountID)
		if account == nil {
			return outbound.ErrOffline
		}
		if people.MatchEmail(account.Address()) == people.MatchEmail(route.Address) {
			return errors.New("the reviewed address belongs to this account")
		}
		_, err := account.SendNew(ctx, []gmail.Address{{Addr: route.Address}}, nil, "", lane.Text)
		return err
	}
	conv, err := c.openAddressRoute(ctx, route)
	if err != nil {
		return err
	}
	if conv == nil || conv.Network != route.Network || conv.AccountID != route.AccountID ||
		conv.Kind != "dm" || conv.Request || (lane.ConversationID != 0 && conv.ID != lane.ConversationID) ||
		(conv.ThreadPersonID != nil && (lane.PersonID == nil || *conv.ThreadPersonID != *lane.PersonID)) {
		return errors.New("the network did not return the reviewed direct chat")
	}
	if err := c.validateBlastLane(ctx, lane); err != nil {
		return err
	}
	return s.sendBlastChat(ctx, conv, lane.Text)
}
