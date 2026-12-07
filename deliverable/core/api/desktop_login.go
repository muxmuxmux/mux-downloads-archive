package api

import (
	"errors"
	"fmt"
	"slices"

	"most/core/networks"
	"most/core/sources/gmail"

	"maunium.net/go/mautrix/bridgev2"
)

// macLoginFlows describes the sign-in steps the Mac host supports. It controls Core startup,
// Accounts discovery and direct login requests. Android keeps the connector's existing policy.
var macLoginFlows = map[string][]string{
	"telegram":   {"phone", "qr"},
	"whatsapp":   {"qr", "phone"},
	"signal":     {"qr"},
	"discord":    {"qr", "DEBUG_USERINPUT_token"},
	"line":       {"dev.highest.matrix.line.qr_login", "dev.highest.matrix.line.email_login"},
	"matrix":     {"password", "sso"},
	"xmpp":       {"password"},
	"irc":        {"bouncer", "libera", "oftc", "server"},
	"gmail":      {"app_password"},
	"imap":       {incomingMailFlow},
	"pop3":       {incomingMailFlow},
	"outlook":    {"oauth"},
	"github":     {"token", "device"},
	"googlechat": {networks.GoogleChatPasteFlowID},
	"messenger":  {"messenger", "facebook"},
	"instagram":  {"instagram"},
	"x":          {"cookies"},
	"linkedin":   {"cookies", "password"},
	"reddit":     {"browser"},
	"slack":      {"token", "email"},
	"muxai":      {"chatgpt", "endpoint"},
}

func macBridgeNetworks() []string {
	return slices.DeleteFunc(networks.IDs(), func(id string) bool { return len(macLoginFlows[id]) == 0 })
}

func macLoginFlow(network, flow string) (string, error) {
	allowed := macLoginFlows[network]
	if flow == "" && len(allowed) > 0 {
		return allowed[0], nil
	}
	if !slices.Contains(allowed, flow) {
		return "", fmt.Errorf("this sign-in method is unavailable on Mac")
	}
	return flow, nil
}

func macLoginStepError(network string, step *bridgev2.LoginStep) error {
	if network == "slack" && step.StepID == "fi.mau.slack.login.email_captcha" {
		return errors.New("Slack requires a CAPTCHA for this email sign-in. Mux cannot complete that step on Mac. Try Browser in Mux if Slack accepts it, or use Slack directly.")
	}
	return nil
}

func (c *Core) networkList() []*NetworkInfo {
	out := []*NetworkInfo{}
	if c.steamEnabled() {
		out = append(out, c.steamNetworkInfo())
	}
	for _, id := range networks.IDs() {
		if info := c.networkInfo(id); info != nil {
			out = append(out, info)
		}
	}
	out = append(out, c.gmailNetworkInfo(), c.outlookNetworkInfo(), genericMailNetworkInfo(gmail.IMAPNetwork), genericMailNetworkInfo(gmail.POP3Network), c.githubNetworkInfo(), c.muxAINetworkInfo())
	if !c.cfg.MacHost {
		return out
	}
	out = slices.DeleteFunc(out, func(info *NetworkInfo) bool {
		allowed := macLoginFlows[info.ID]
		if len(allowed) == 0 {
			return true
		}
		info.Flows = slices.DeleteFunc(info.Flows, func(flow LoginFlow) bool {
			return !slices.Contains(allowed, flow.ID)
		})
		if info.ID == "slack" {
			for i := range info.Flows {
				if info.Flows[i].ID == "token" {
					info.Flows[i].Reason = "Sign in here if Slack accepts the Mac sign-in window"
				}
			}
		}
		return info.Running && len(info.Flows) == 0
	})
	return append(out, &NetworkInfo{
		ID: "imessage", DisplayName: "iMessage", Running: true,
		Capabilities: &networks.MacMessagesCapabilities, Flows: []LoginFlow{},
	})
}
