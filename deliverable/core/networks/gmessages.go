//go:build !no_gmessages

package networks

import (
	gmessages "go.mau.fi/mautrix-gmessages/pkg/connector"
	"maunium.net/go/mautrix/bridgev2"
)

func init() {
	register(&Network{ID: "gmessages", DisplayName: "Google Messages", New: newGMessages,
		// Google account pairing, the only method: the pinned connector no longer offers QR
		// pairing, which Google stopped accepting (chat-networks.md "Google Messages").
		LoginFlows:      []string{gmessages.LoginFlowIDGoogle},
		FlowNames:       map[string]string{gmessages.LoginFlowIDGoogle: "Google account"},
		Recommended:     gmessages.LoginFlowIDGoogle,
		RecommendReason: "The only method Google accepts; you confirm with an emoji on your phone",
	})
}

func newGMessages(s *Settings) (bridgev2.NetworkConnector, error) {
	connector := &gmessages.GMConnector{}
	cfg, err := loadDefaults[gmessages.Config](connector)
	if err != nil {
		return nil, err
	}
	cfg.DeviceMeta.OS = deviceName(s)
	return connector, nil
}
