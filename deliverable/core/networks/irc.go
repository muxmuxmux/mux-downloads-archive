//go:build !no_irc

package networks

import (
	"context"

	"maunium.net/go/mautrix/bridgev2"

	"most/core/networks/irc"
)

func init() {
	register(&Network{
		ID:              irc.Network,
		DisplayName:     "IRC",
		New:             func(*Settings) (bridgev2.NetworkConnector, error) { return irc.New(), nil },
		LoginFlows:      []string{irc.FlowBouncer, irc.FlowLibera, irc.FlowOFTC, irc.FlowServer},
		Recommended:     irc.FlowBouncer,
		RecommendReason: "Keeps history while the phone sleeps",
		Wake:            wakeIRC,
		Reset: func(login *bridgev2.UserLogin) bool {
			c, ok := login.Client.(*irc.IRCClient)
			return ok && c.Reset()
		},
		KeepaliveWanted: func(login *bridgev2.UserLogin) bool {
			c, ok := login.Client.(*irc.IRCClient)
			return ok && c.HasOpenConnection()
		},
		AppVisible: func(br *bridgev2.Bridge, visible bool) {
			if ic, ok := br.Network.(*irc.IRCConnector); ok {
				ic.SetVisible(visible)
			}
		},
	})
}

// wakeIRC sends one keepalive PING on each open connection of the login (irc.md "Battery and
// connection").
func wakeIRC(ctx context.Context, login *bridgev2.UserLogin) WakeResult {
	c, ok := login.Client.(*irc.IRCClient)
	if !ok {
		return WakeResult{}
	}
	checked, unanswered := c.Wake(ctx)
	return WakeResult{Checked: checked, Unanswered: unanswered}
}
