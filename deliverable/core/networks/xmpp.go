//go:build !no_xmpp

package networks

import (
	"time"

	xmpp "github.com/keplersj/mautrix-xmpp/pkg/connector"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"

	"most/core/presence"
)

// XMPP runs through keplersj/mautrix-xmpp, a bridgev2 connector on mellium.im/xmpp, from the
// muxmuxmux fork that lets mux keep a session quiet in Incognito (xmpp.md "XMPP").
const (
	// XMPPResourcePrefix names the resource most binds, so the user's other clients see "most.<id>".
	XMPPResourcePrefix = "most"
	// XMPPPingInterval is how often the connector pings the server. Stream management acks and the
	// MAM catch-up after a reconnect cover what a dead connection missed, so a phone pings rarely.
	XMPPPingInterval = 4 * time.Minute
	// XMPPContactPresenceTTL bounds how long a contact's available presence counts as online
	// without a newer one; a new session resets them all.
	XMPPContactPresenceTTL = 12 * time.Hour
	// XMPPLoginHint is added to the connector's login step (xmpp.md "Login").
	XMPPLoginHint = "mux connects as one more client of your account, over TLS. Messages are not end-to-end encrypted in mux: OMEMO chats show a notice to read them in your XMPP app."
)

func init() {
	register(&Network{
		ID:              "xmpp",
		DisplayName:     "XMPP",
		New:             newXMPP,
		Recommended:     "password",
		RecommendReason: "The only method; your JID and password",
		FlowLabels: map[string]bridgev2.LoginFlow{"password": {
			Name:        "JID and password",
			Description: "Sign in to your XMPP (Jabber) account, like user@example.org",
		}},
		AdjustLoginStep: adjustXMPPStep,
	})
}

// XMPPCredentialsStep is the connector's JID-and-password step.
const XMPPCredentialsStep = "fi.mau.xmpp.login.credentials"

// adjustXMPPStep replaces the connector's instructions, which speak of "the bridge", with most's.
func adjustXMPPStep(step *bridgev2.LoginStep) {
	if step.Type != bridgev2.LoginStepTypeUserInput || step.StepID != XMPPCredentialsStep {
		return
	}
	step.Instructions = "Enter your XMPP address and password. " + XMPPLoginHint
}

func newXMPP(s *Settings) (bridgev2.NetworkConnector, error) {
	connector := &xmpp.XMPPConnector{Version: "mux"}
	connector.MayBroadcast = xmppMayBroadcast(s)
	if s != nil && s.ContactPresence != nil {
		publish := s.ContactPresence
		connector.OnContactPresence = func(login *bridgev2.UserLogin, p xmpp.ContactPresence) {
			publish(xmppContactPresence(login, p, time.Now()))
		}
	}
	cfg, err := loadDefaults[xmpp.Config](connector)
	if err != nil {
		return nil, err
	}
	cfg.ResourcePrefix = XMPPResourcePrefix
	cfg.PingInterval = xmpp.Duration(XMPPPingInterval)
	// No metrics listener on the phone; no message content in the log (safety.md).
	cfg.Metrics.Enabled = false
	cfg.Metrics.Pprof = false
	cfg.LogMessageContent = false
	// Markers and typing go out only when localmx hands them over, which follows the receipt
	// policy (chat-networks.md "Incognito").
	cfg.SendReadMarkers = true
	cfg.SendTyping = true
	if err = cfg.Validate(); err != nil {
		return nil, err
	}
	return connector, nil
}

// xmppMayBroadcast maps the connector's question to the gate (safety.md "Incognito and presence").
// Available presence, which also joins group chats, is Session availability: XMPP delivers 1:1
// messages only to an available session, so outside Incognito it stays available in the
// background too. Delivery receipts are receipts, decided for their chat.
func xmppMayBroadcast(s *Settings) func(*bridgev2.UserLogin, xmpp.BroadcastKind, networkid.PortalKey) bool {
	return func(_ *bridgev2.UserLogin, kind xmpp.BroadcastKind, chat networkid.PortalKey) bool {
		switch kind {
		case xmpp.BroadcastPresence:
			return s.mayBroadcast(presence.Session, "xmpp", networkid.PortalKey{})
		case xmpp.BroadcastReceipt:
			return s.mayBroadcast(presence.Receipt, "xmpp", chat)
		}
		return false
	}
}

// xmppContactPresence turns one received presence into the core's event. Available counts as
// online whatever its show value; unavailable does not.
func xmppContactPresence(login *bridgev2.UserLogin, p xmpp.ContactPresence, now time.Time) ContactPresenceEvent {
	e := ContactPresenceEvent{Network: "xmpp", Login: login}
	if p.Reset {
		e.Reset = true
		return e
	}
	c := ContactPresence{NativeID: p.JID.Bare().String(), Online: p.Available}
	if p.Available {
		c.Expires = now.Add(XMPPContactPresenceTTL)
	}
	e.Contacts = []ContactPresence{c}
	return e
}
