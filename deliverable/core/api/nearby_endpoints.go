package api

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"

	"most/core/localmx"
	"most/core/networks/bonjour"
	"most/core/sources/bitchat"
	"most/core/sources/kdeconnect"
	"most/core/sources/localsend"
	"most/core/store"

	"maunium.net/go/mautrix/bridgev2/networkid"
)

type nearbyEndpointKey struct {
	Network   string `json:"network"`
	AccountID string `json:"account_id"`
	ID        string `json:"id"`
}

type nearbyEndpoint struct {
	nearbyEndpointKey
	Label          string `json:"label"`
	ConversationID int64  `json:"conversation_id,omitempty"`
}

type nearbyRoute struct {
	nearbyEndpoint
	nativeID string
	open     func(context.Context) (int64, error)
}

var errNearbyEndpointUnavailable = errors.New("This endpoint is no longer available in this profile")

// nearbyRoutes reads only the running connectors' own rosters. The closures are for explicit
// opens; enumerating an endpoint never creates a chat, pairs, or refreshes discovery.
func (c *Core) nearbyRoutes(allowed map[string]bool, all bool) []nearbyRoute {
	permitted := func(id string) bool { return id != "" && (all || allowed[id]) }
	var routes []nearbyRoute
	if node, in := c.bitchatNode(); node != nil && in != nil && permitted(in.AccountID) {
		for _, peer := range node.Peers() {
			routes = append(routes, nearbyRoute{
				nearbyEndpoint: nearbyEndpoint{nearbyEndpointKey: nearbyEndpointKey{bitchat.Network, in.AccountID, peer.ID.String()}, Label: peer.Nickname},
				nativeID:       in.DMConversationID(peer.ID),
				open: func(ctx context.Context) (int64, error) {
					current, _ := c.bitchatNode()
					if current == node {
						for _, present := range current.Peers() {
							if present.ID == peer.ID && present.Fingerprint == peer.Fingerprint {
								return in.DMConversation(ctx, present)
							}
						}
					}
					return 0, errNearbyEndpointUnavailable
				},
			})
		}
	}
	if node, in := c.localsendPeer(); node != nil && in != nil && permitted(in.AccountID) {
		for _, device := range node.Devices() {
			label := device.Alias
			if !device.Authenticated {
				if reviewed, err := c.Store.LocalSendTrust(c.ctx, node.Fingerprint(), device.Fingerprint); err != nil {
					continue
				} else if reviewed != "" {
					label = reviewed
				}
			}
			routes = append(routes, nearbyRoute{
				nearbyEndpoint: nearbyEndpoint{nearbyEndpointKey: nearbyEndpointKey{localsend.Network, in.AccountID, device.Fingerprint}, Label: label},
				nativeID:       in.ConversationID(device.Fingerprint),
				open: func(ctx context.Context) (int64, error) {
					current, _ := c.localsendPeer()
					if current != node {
						return 0, errNearbyEndpointUnavailable
					}
					present, ok := current.Device(device.Fingerprint)
					if !ok {
						return 0, errNearbyEndpointUnavailable
					}
					id, _, err := in.Conversation(ctx, present)
					return id, err
				},
			})
		}
	}
	if node, in := c.kdeconnectNode(); node != nil && in != nil && permitted(in.AccountID) {
		for _, device := range node.Devices() {
			if !device.Paired || !device.Reachable {
				continue
			}
			routes = append(routes, nearbyRoute{
				nearbyEndpoint: nearbyEndpoint{nearbyEndpointKey: nearbyEndpointKey{kdeconnect.Network, in.AccountID, device.ID}, Label: device.Name},
				nativeID:       in.ConversationID(device.ID),
				open: func(ctx context.Context) (int64, error) {
					current, _ := c.kdeconnectNode()
					if current != node {
						return 0, errNearbyEndpointUnavailable
					}
					present, ok := current.Device(device.ID)
					if !ok || !present.Paired || !present.Reachable || present.Fingerprint != device.Fingerprint {
						return 0, errNearbyEndpointUnavailable
					}
					return in.Conversation(ctx, present)
				},
			})
		}
	}
	if bridge, err := c.bridge("bonjour"); err == nil {
		user, err := bridge.br.GetExistingUserByMXID(c.ctx, localmx.OwnerMXID)
		if err != nil || user == nil {
			return routes
		}
		for _, login := range user.GetUserLogins() {
			account := localmx.AccountID("bonjour", login.ID)
			client, ok := login.Client.(*bonjour.BonjourClient)
			if !ok || !permitted(account) {
				continue
			}
			for instance, label := range client.NearbyEndpoints() {
				portal := networkid.PortalKey{ID: networkid.PortalID(instance), Receiver: login.ID}
				routes = append(routes, nearbyRoute{
					nearbyEndpoint: nearbyEndpoint{nearbyEndpointKey: nearbyEndpointKey{"bonjour", account, instance}, Label: label},
					nativeID:       string(localmx.RoomIDFor("bonjour", portal)),
					open: func(ctx context.Context) (int64, error) {
						room, err := client.OpenNearbyChat(ctx, instance)
						if err != nil {
							return 0, err
						}
						if room == "" {
							return 0, errNearbyEndpointUnavailable
						}
						conversation, err := c.conversationForRoom(room, account, "dm")
						if err != nil || conversation == nil {
							return 0, err
						}
						return conversation.ID, nil
					},
				})
			}
		}
	}
	return routes
}

func (c *Core) handleNearbyEndpoints(method string, raw json.RawMessage) (any, error) {
	p, err := parse[struct {
		nearbyEndpointKey
		ProfileID string `json:"profile_id"`
	}](raw)
	if err != nil {
		return nil, err
	}
	ctx := c.ctx
	allowed, all, err := c.reads.ProfileAccounts(ctx, p.ProfileID)
	if err != nil {
		return nil, err
	}
	routes := c.nearbyRoutes(allowed, all)
	out := []nearbyEndpoint{}
	if len(routes) == 0 {
		if method == "nearby.endpoint.open" {
			return nil, errNearbyEndpointUnavailable
		}
		return out, nil
	}
	membership, err := c.reads.LoadMembership(ctx)
	if err != nil {
		return nil, err
	}
	archived, err := c.reads.ArchivedThreads(ctx)
	if err != nil {
		return nil, err
	}
	visible := func(conv *store.Conversation, route nearbyRoute) bool {
		return conv != nil && conv.AccountID == route.AccountID && conv.Network == route.Network &&
			conv.NativeID == route.nativeID && !conv.Request && membership.In(conv, p.ProfileID) &&
			(archived[store.ThreadIDOf(conv)] == 0 || conv.LastActivityTS > archived[store.ThreadIDOf(conv)])
	}
	for _, route := range routes {
		if method == "nearby.endpoint.open" && route.nearbyEndpointKey != p.nearbyEndpointKey {
			continue
		}
		id, _, err := c.reads.ConversationIDByNativeID(ctx, route.nativeID)
		if err != nil {
			return nil, err
		}
		if id != 0 {
			conv, err := c.reads.GetConversation(ctx, id)
			if err != nil {
				return nil, err
			}
			if !visible(conv, route) {
				continue
			}
			if method == "nearby.endpoint.open" {
				return conv, nil
			}
		}
		if method == "nearby.endpoint.open" {
			id, err := route.open(ctx)
			if err != nil {
				return nil, err
			}
			conv, err := c.Store.GetConversation(ctx, id)
			if err != nil {
				return nil, err
			}
			if !visible(conv, route) {
				return nil, errNearbyEndpointUnavailable
			}
			c.markPeopleDirty()
			return conv, nil
		}
		route.ConversationID = id
		out = append(out, route.nearbyEndpoint)
	}
	if method == "nearby.endpoint.open" {
		return nil, errNearbyEndpointUnavailable
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if left, right := strings.ToLower(a.Label), strings.ToLower(b.Label); left != right {
			return left < right
		}
		if a.Network != b.Network {
			return a.Network < b.Network
		}
		if a.AccountID != b.AccountID {
			return a.AccountID < b.AccountID
		}
		return a.ID < b.ID
	})
	return out, nil
}
