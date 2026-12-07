//go:build !no_messenger

package networks

import (
	"context"
	"strconv"
	"time"

	meta "go.mau.fi/mautrix-meta/pkg/connector"
	"maunium.net/go/mautrix/bridgev2"
)

func init() {
	register(&Network{ID: "messenger", DisplayName: "Messenger", New: newMessenger, Wake: wakeMessenger, Reset: resetMessenger,
		Recommended: "messenger", RecommendReason: "Least likely to be flagged"})
}

func newMessenger(s *Settings) (bridgev2.NetworkConnector, error) {
	connector := &meta.MetaConnector{}
	cfg, err := loadDefaults[meta.Config](connector)
	if err != nil {
		return nil, err
	}
	// Encrypted history is used only once a login is enrolled in its secure storage backup, which
	// happens from account settings, never at sign-in (chat-networks.md "Messenger encrypted
	// history").
	cfg.E2EEBackfill = true
	connector.DisableLoginHistoryPIN = true
	if err = cfg.PostProcess(); err != nil {
		return nil, err
	}
	if s != nil && s.ContactPresence != nil {
		publish := s.ContactPresence
		connector.PresenceObserver = func(login *bridgev2.UserLogin, update meta.ContactPresenceUpdate) {
			publish(messengerPresenceEvent(login, update, time.Now()))
		}
	}
	connector.CustomizationObserver = newMetaCustomization("messenger", s)
	return &messengerConnector{MetaConnector: connector}, nil
}

// messengerPresenceActive is the LightSpeed contact presence status for "active now".
// [unverified] It matches the legacy Messenger presence value; check it on a live session.
const messengerPresenceActive = 2

// messengerPresenceTTL bounds a row that carries no expiry of its own.
const messengerPresenceTTL = 15 * time.Minute

func messengerPresenceEvent(login *bridgev2.UserLogin, update meta.ContactPresenceUpdate, now time.Time) ContactPresenceEvent {
	evt := ContactPresenceEvent{Network: "messenger", Login: login, Reset: update.Truncate}
	for _, c := range update.Contacts {
		p := ContactPresence{NativeID: strconv.FormatInt(c.ContactID, 10), Online: c.Status == messengerPresenceActive}
		if p.Online {
			p.Expires = now.Add(messengerPresenceTTL)
			if c.ExpirationTimestampMs > 0 {
				p.Expires = time.UnixMilli(c.ExpirationTimestampMs)
			}
		}
		evt.Contacts = append(evt.Contacts, p)
	}
	return evt
}

type messengerConnector struct{ *meta.MetaConnector }

func (c *messengerConnector) GetCapabilities() *bridgev2.NetworkGeneralCapabilities {
	return explicitReadCapabilities(c.MetaConnector.GetCapabilities())
}

// wakeMessenger checks the encrypted-chat (whatsmeow) connection; the main Messenger socket pings
// itself.
// resetMessenger reconnects only the encrypted-chat (whatsmeow) socket the keepalive checks.
func resetMessenger(login *bridgev2.UserLogin) bool {
	mc, ok := login.Client.(*meta.MetaClient)
	return ok && resetWhatsmeow(mc.E2EEClient)
}

func wakeMessenger(ctx context.Context, login *bridgev2.UserLogin) WakeResult {
	mc, ok := login.Client.(*meta.MetaClient)
	if !ok {
		return WakeResult{}
	}
	return wakeWhatsmeow(ctx, mc.E2EEClient)
}
