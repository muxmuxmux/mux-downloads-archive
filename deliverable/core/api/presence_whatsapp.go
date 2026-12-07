package api

import (
	"context"
	"time"

	"maunium.net/go/mautrix/bridgev2"

	"most/core/networks"
	"most/core/presence"
	"most/core/store"
)

// WhatsApp's own presence (chat-networks.md "Contact presence", safety.md "Incognito and
// presence"): available while the app is in the foreground outside Incognito, so WhatsApp
// delivers the subscribed contacts' presence; unavailable otherwise.

const (
	// waSubscribeMax bounds the contacts one pass subscribes to.
	waSubscribeMax = 50
	// waSubscribeEvery spaces subscription passes per account.
	waSubscribeEvery = 10 * time.Minute
)

type waOwnPresence struct {
	available  bool
	subscribed time.Time
}

// ownPresenceState is the gate's input for account-wide presence: global Incognito and the
// app's visibility.
func (c *Core) ownPresenceState() presence.State {
	c.mu.Lock()
	incognito := c.settings.Incognito
	c.mu.Unlock()
	return presence.State{Incognito: incognito, Foreground: c.appVisible()}
}

// syncOwnPresence applies the gate to every connected WhatsApp account. reconnected names an
// account whose session just connected: the connector reset it to unavailable and dropped its
// subscriptions.
func (c *Core) syncOwnPresence(reconnected string) {
	send, subscribe := networks.OwnPresence.WhatsAppSend, networks.OwnPresence.WhatsAppSubscribe
	if c.waPresenceSend != nil {
		send, subscribe = c.waPresenceSend, c.waPresenceSubscribe
	}
	if send == nil {
		return
	}
	accounts, err := c.Store.ListAccountsByNetwork(c.ctx, "whatsapp")
	if err != nil {
		return
	}
	c.waPresenceMu.Lock()
	defer c.waPresenceMu.Unlock()
	if c.waPresence == nil {
		c.waPresence = make(map[string]*waOwnPresence)
	}
	allowed := presence.MayBroadcast(presence.Online, c.ownPresenceState())
	now := c.now()
	for _, acc := range accounts {
		if acc.State != "CONNECTED" {
			continue
		}
		state := c.waPresence[acc.ID]
		if state == nil {
			state = &waOwnPresence{}
			c.waPresence[acc.ID] = state
		}
		if acc.ID == reconnected {
			state.available, state.subscribed = false, time.Time{}
		}
		login, err := c.waLogin(acc)
		if err != nil {
			continue
		}
		ctx, cancel := context.WithTimeout(c.ctx, 30*time.Second)
		if !allowed {
			if state.available {
				if err := send(ctx, login, false); err == nil {
					state.available = false
				}
			}
			cancel()
			continue
		}
		if !state.available {
			if err := send(ctx, login, true); err != nil {
				c.log.Debug().Err(err).Str("account", acc.ID).Msg("Could not send WhatsApp presence")
				cancel()
				continue
			}
			state.available = true
		}
		if subscribe != nil && now.Sub(state.subscribed) >= waSubscribeEvery {
			contacts, err := c.Store.RecentDirectContacts(ctx, acc.ID, waSubscribeMax)
			if err == nil {
				n, err := subscribe(ctx, login, contacts)
				if err == nil {
					state.subscribed = now
				}
				c.log.Debug().Err(err).Str("account", acc.ID).Int("contacts", n).Msg("Subscribed to WhatsApp presence")
			}
		}
		cancel()
	}
}

func (c *Core) waLogin(acc *store.Account) (*bridgev2.UserLogin, error) {
	if c.waPresenceLogin != nil {
		return c.waPresenceLogin(acc)
	}
	return c.bridgeLogin(acc)
}

// ownPresenceChanged re-applies the gate off the caller's goroutine: sessions that apply it
// themselves, then WhatsApp's own presence.
func (c *Core) ownPresenceChanged(reconnected string) {
	go func() {
		c.refreshConnectorBroadcast()
		c.syncOwnPresence(reconnected)
	}()
}
