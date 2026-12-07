//go:build !no_bonjour

package networks

import (
	"net"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"

	"most/core/networks/bonjour"
	"most/core/presence"
)

func init() {
	register(&Network{
		ID:          bonjour.Network,
		DisplayName: "Bonjour",
		New: func(settings *Settings) (bridgev2.NetworkConnector, error) {
			connector := bonjour.New()
			connector.PeersChanged = settings.NearbyChanged
			connector.MayReceipt = func(chat networkid.PortalKey) bool {
				return settings.mayBroadcast(presence.Receipt, bonjour.Network, chat)
			}
			// Advertising is how peers reach the user, so it continues in Incognito with the
			// status away instead of avail (safety.md "Incognito and presence").
			connector.Away = func() bool {
				return !settings.mayBroadcast(presence.Session, bonjour.Network, networkid.PortalKey{})
			}
			return connector, nil
		},
		Recommended:     bonjour.LoginFlowID,
		RecommendReason: "No account: pick the name people on your Wi-Fi see",
		FlowNames:       map[string]string{bonjour.LoginFlowID: "Set up"},
		LAN: &LANHooks{
			Want: func(connector bridgev2.NetworkConnector) (bool, string) {
				if bc, ok := connector.(*bonjour.BonjourConnector); ok {
					return bc.Want()
				}
				return false, ""
			},
			SetLink: func(connector bridgev2.NetworkConnector, link *LANLink) {
				bc, ok := connector.(*bonjour.BonjourConnector)
				if !ok {
					return
				}
				bc.SetLink(bonjourLink(link))
			},
		},
	})
}

// bonjourLink turns the app's link into the connector's; a link without an IPv4 address is none.
func bonjourLink(link *LANLink) *bonjour.Link {
	if link == nil {
		return nil
	}
	out := &bonjour.Link{Interface: link.Interface, Index: link.Index}
	for _, s := range link.IPv4 {
		if ip := net.ParseIP(s).To4(); ip != nil && !ip.IsLoopback() {
			out.IPv4 = append(out.IPv4, ip)
		}
	}
	if len(out.IPv4) == 0 {
		return nil
	}
	return out
}
