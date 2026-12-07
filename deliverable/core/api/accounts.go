package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	srctracking "most/core/sources/tracking"
	"strings"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/bridgev2/status"

	"most/core/directory"
	"most/core/networks"
	"most/core/sources/androidsms"
	"most/core/sources/arrivals"
	"most/core/sources/bitchat"
	"most/core/sources/gmail"
	"most/core/sources/kdeconnect"
	"most/core/sources/localsend"
	"most/core/store"
)

// The Accounts page's per-account settings and actions (login-and-health.md "Accounts page").

// AccountPrefs are the user's settings for one account, kept in most_meta.
type AccountPrefs struct {
	// Label replaces the network's account name; "" keeps it.
	Label string `json:"label,omitempty"`
	// Muted turns off notifications from this account; messages still arrive.
	Muted bool `json:"muted,omitempty"`
	// ContactsSync is "off", "on_demand" or "weekly". For a chat account it is the account's
	// directory sync mode (directory.md "Sync modes"); for an address book "" keeps the source's own
	// behaviour.
	ContactsSync string `json:"contacts_sync,omitempty"`
	// CallAlertsOff turns off the account's incoming-call alerts (chat-networks.md "Incoming calls");
	// they are on by default, so the zero value keeps them on.
	CallAlertsOff bool `json:"call_alerts_off,omitempty"`
}

// AccountView is an account with the user's settings, as accounts.list returns it.
type AccountView struct {
	*store.Account
	Prefs AccountPrefs `json:"prefs"`
	// CanRemove and CanReconnect say which actions this account offers.
	CanRemove           bool `json:"can_remove"`
	CanReconnect        bool `json:"can_reconnect"`
	OutgoingSMTP        bool `json:"outgoing_smtp,omitempty"`
	ImportedPlaceholder bool `json:"imported_placeholder,omitempty"`
	// Attention is set while the account needs the user (login-and-health.md "Needs attention").
	Attention *Attention `json:"attention,omitempty"`
}

func accountPrefsKey(id string) string { return "account_prefs:" + id }

func (c *Core) accountPrefs(ctx context.Context, id string) AccountPrefs {
	return accountPrefsIn(ctx, c.Store, id)
}

// accountPrefsIn reads one account's settings from st, the shared store or the read pool's.
func accountPrefsIn(ctx context.Context, st *store.Store, id string) AccountPrefs {
	var p AccountPrefs
	if raw, err := st.Meta(ctx, accountPrefsKey(id)); err == nil && raw != "" {
		_ = json.Unmarshal([]byte(raw), &p)
	}
	return p
}

// accountMuted reports whether the user muted notifications from the account.
func (c *Core) accountMuted(ctx context.Context, id string) bool {
	return c.accountPrefs(ctx, id).Muted
}

func (c *Core) accountView(ctx context.Context, a *store.Account) *AccountView {
	v := c.accountViewIn(ctx, c.Store, a)
	c.attend(ctx, c.Store, []*AccountView{v}, false)
	return v
}

func (c *Core) accountViewIn(ctx context.Context, from *store.Store, a *store.Account) *AccountView {
	v := &AccountView{Account: a, Prefs: accountPrefsIn(ctx, from, a.ID)}
	if gmail.IsGenericMailNetwork(a.Network) {
		running := c.gmailByID(a.ID)
		v.OutgoingSMTP = running != nil && running.CanSend()
	}
	if a.Kind == "chat" {
		if st, err := directory.LoadState(ctx, from, a.ID, a.Network); err == nil {
			v.Prefs.ContactsSync = st.Mode
		}
	}
	switch {
	case a.Network == macPhotosNetwork:
		v.CanRemove = c.cfg.MacHost && a.ID == macPhotosAccount && a.Kind == "photos" && a.BridgeID == ""
	case a.BridgeID != "":
		v.CanRemove, v.CanReconnect = true, true
	case isEmailNetwork(a.Network) || a.Network == store.GitHubNetwork || a.Network == srctracking.Network || a.Network == androidsms.Network || a.Network == steamNetwork || a.Network == "imessage":
		v.CanRemove = true
	}
	return v
}

// listAccountViews answers accounts.list from the read pool (architecture.md "The UI's reads").
func (c *Core) listAccountViews(ctx context.Context) ([]*AccountView, error) {
	accounts, err := c.reads.ListAccounts(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*AccountView, 0, len(accounts))
	for _, a := range accounts {
		if a.Network == macPhotosNetwork && !c.cfg.MacHost {
			continue
		}
		out = append(out, c.accountViewIn(ctx, c.reads, a))
	}
	c.attend(ctx, c.reads, out, true)
	prefs, err := c.reads.Prefs(ctx, "")
	if err != nil {
		return nil, err
	}
	profileID := prefs["profile.active"]
	if profileID == "" {
		profileID = store.GlobalProfile
	}
	archives, err := c.reads.ListArchiveAccounts(ctx, profileID)
	if err != nil {
		return nil, err
	}
	for _, a := range archives {
		out = append(out, &AccountView{Account: &a.Account, ImportedPlaceholder: true})
	}
	return out, nil
}

// setAccountPrefs changes the given settings of one account.
func (c *Core) setAccountPrefs(id string, label *string, muted *bool, contactsSync *string, callAlerts *bool) (*AccountView, error) {
	acc, err := c.Store.GetAccount(c.ctx, id)
	if err != nil {
		return nil, err
	} else if acc == nil {
		return nil, errors.New("no such account")
	}
	p := c.accountPrefs(c.ctx, id)
	if label != nil {
		p.Label = strings.TrimSpace(*label)
	}
	if muted != nil {
		p.Muted = *muted
	}
	if callAlerts != nil {
		p.CallAlertsOff = !*callAlerts
	}
	if contactsSync != nil {
		switch *contactsSync {
		case "", "off", "on_demand", "weekly":
			p.ContactsSync = *contactsSync
			if acc.Kind == "chat" && *contactsSync != "" {
				// The directory's own state is the source of truth for chat accounts.
				if _, err = directory.SetModeFor(c.ctx, c.Store, acc.ID, acc.Network, *contactsSync); err != nil {
					return nil, err
				}
				c.publishNextTimer()
				c.publish(map[string]any{"type": "directory.changed"})
			}
		default:
			return nil, fmt.Errorf("unknown contacts sync mode %q", *contactsSync)
		}
	}
	raw, _ := json.Marshal(p)
	if err = c.Store.SetMeta(c.ctx, accountPrefsKey(id), string(raw)); err != nil {
		return nil, err
	}
	c.publishAccount(id)
	return c.accountView(c.ctx, acc), nil
}

// bridgeLogin finds the bridgev2 login of an account.
func (c *Core) bridgeLogin(acc *store.Account) (*bridgev2.UserLogin, error) {
	h, err := c.bridge(acc.BridgeID)
	if err != nil {
		return nil, err
	}
	login := h.br.GetCachedUserLoginByID(networkid.UserLoginID(acc.LoginID))
	if login == nil || login.Client == nil {
		return nil, errors.New("this account is not loaded right now")
	}
	return login, nil
}

// reconnectAccount disconnects and connects a bridge account again, which also catches up on chats.
func (c *Core) reconnectAccount(id string) error {
	acc, err := c.Store.GetAccount(c.ctx, id)
	if err != nil {
		return err
	} else if acc == nil {
		return errors.New("no such account")
	} else if acc.BridgeID == "" {
		return errors.New("this account cannot be reconnected by hand")
	}
	if _, err = c.bridgeLogin(acc); err != nil {
		return err
	}
	// A new client is loaded and connected; a second tap while it runs does nothing more.
	c.keeper.requestRestart(id, "user")
	return nil
}

// removeAccount removes an account from this device only (safety.md): a bridge login is deleted
// without logging out remotely, so the network still lists this device until the user removes it
// there; a native source is stopped. The account's conversations and messages are deleted here.
func (c *Core) removeAccount(id string) error {
	c.genericMailMu.Lock()
	defer c.genericMailMu.Unlock()
	acc, err := c.Store.GetAccount(c.ctx, id)
	if err != nil {
		return err
	} else if acc == nil {
		return errors.New("no such account")
	}
	if acc.Network == store.CalendarFeedNetwork {
		c.calendarSubscriptionMu.Lock()
		defer c.calendarSubscriptionMu.Unlock()
		return c.removeCalendarSubscription(id)
	}
	log := c.log.With().Str("network", acc.Network).Str("account", id).Logger()
	switch {
	case acc.Network == macPhotosNetwork:
		if !c.cfg.MacHost || id != macPhotosAccount || acc.Kind != "photos" || acc.BridgeID != "" {
			return errors.New("this account cannot be removed here")
		}
	case acc.BridgeID != "":
		login, err := c.bridgeLogin(acc)
		if err != nil {
			return err
		}
		// Signing out ends the account's shares, with the network's stop (location-sharing.md "Sending").
		_ = c.stopLiveSharesWhere(func(s *liveShare) bool { return s.accountID == id })
		// LogoutRemote stays false: most never logs out or unlinks a session (safety.md).
		login.Delete(c.ctx, status.BridgeState{StateEvent: status.StateLoggedOut, Reason: "REMOVED_FROM_DEVICE"},
			bridgev2.DeleteOpts{LogoutRemote: false, BlockingCleanup: true})
	case isEmailNetwork(acc.Network):
		c.mu.Lock()
		h := c.gmail[id]
		delete(c.gmail, id)
		c.mu.Unlock()
		if h != nil {
			if gmail.IsGenericMailNetwork(acc.Network) {
				h.acc.SetOutgoingSMTP(nil)
			}
			h.cancel()
			<-h.done
		}
		_ = c.secrets.Delete(gmailSecretKey(id))
		_ = c.secrets.Delete(outlookRefreshKey(id))
		_ = c.secrets.Delete(genericMailSecretKey(id))
	case acc.Network == store.GitHubNetwork:
		c.removeGitHub(acc)
	case acc.Network == bitchat.Network:
		c.bitchatRemoveAccount()
	case acc.Network == localsend.Network:
		c.localsendRemoveAccount()
	case acc.Network == steamNetwork:
		c.steamMu.Lock()
		defer c.steamMu.Unlock()
		if err := c.secrets.Delete(steamSecretKey(id)); err != nil {
			return err
		}
	case acc.Network == "imessage":
		c.macMessagesMu.Lock()
		defer c.macMessagesMu.Unlock()
	case acc.Network == androidsms.Network:
		c.smsMu.Lock()
		defer c.smsMu.Unlock()
	case acc.Network == arrivals.Network:
		// Nothing runs in the core; the app releases its folder grant (nearby-share.md).
	case acc.Network == kdeconnect.Network:
		c.kdeconnectRemoveAccount()
	case acc.Network == srctracking.Network:
		// Its chats go below; its keys and findings go here (tracking.md "What the user sees").
		if c.tracking != nil {
			c.tracking.Remove(c.ctx)
			c.tracking.RemoveData(c.ctx)
		}
	default:
		return errors.New("this account cannot be removed here")
	}
	if err = c.Store.DeleteAccountData(c.ctx, id); err != nil {
		return err
	}
	_ = c.Store.SetMeta(c.ctx, accountPrefsKey(id), "")
	c.keeper.forget(id)
	log.Info().Msg("Removed account from this device (no remote logout)")
	if acc.Network == steamNetwork {
		c.steamPresence.Delete(id)
		c.steamRosterDirty.Store(true)
	}
	c.markPeopleDirty()
	c.mcpForget("", id)
	c.publish(map[string]any{"type": "account.removed", "account_id": id})
	c.publish(map[string]any{"type": "hub.changed"})
	return nil
}

// handleAccounts answers the account settings and action methods; ok is false for any other.
func (c *Core) handleAccounts(method string, params json.RawMessage) (result any, ok bool, err error) {
	ok = true
	switch method {
	case "account.set_prefs":
		p, err := parse[struct {
			AccountID    string  `json:"account_id"`
			Label        *string `json:"label"`
			Muted        *bool   `json:"muted"`
			ContactsSync *string `json:"contacts_sync"`
			CallAlerts   *bool   `json:"call_alerts"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		v, err := c.setAccountPrefs(p.AccountID, p.Label, p.Muted, p.ContactsSync, p.CallAlerts)
		return v, ok, err
	case "account.reconnect", "account.remove":
		p, err := parse[struct {
			AccountID string `json:"account_id"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		if method == "account.reconnect" {
			return nil, ok, c.reconnectAccount(p.AccountID)
		}
		return nil, ok, c.removeAccount(p.AccountID)
	case "network.settings":
		c.mu.Lock()
		s := c.settings
		c.mu.Unlock()
		return networkSettingsView(&s), ok, nil
	case "network.set_settings":
		p, err := parse[struct {
			UnmuteSlackChannels       *bool `json:"slack_unmute_channels"`
			LinkedInSyncConversations *int  `json:"linkedin_sync_conversations"`
			MatrixPrivateReceipts     *bool `json:"matrix_private_receipts"`
			MatrixUnmuteLargeRooms    *bool `json:"matrix_unmute_large_rooms"`
		}](params)
		if err != nil {
			return nil, ok, err
		}
		c.mu.Lock()
		if p.UnmuteSlackChannels != nil {
			c.settings.Slack.UnmuteChannels = *p.UnmuteSlackChannels
		}
		if n := p.LinkedInSyncConversations; n != nil {
			if *n < 0 || *n > 1000 {
				c.mu.Unlock()
				return nil, ok, errors.New("pick between 1 and 1000 conversations, or 0 for the default")
			}
			c.settings.LinkedIn.SyncConversations = *n
		}
		if p.MatrixPrivateReceipts != nil {
			c.settings.Matrix.PrivateReceipts = *p.MatrixPrivateReceipts
		}
		if p.MatrixUnmuteLargeRooms != nil {
			c.settings.Matrix.UnmuteLargeRooms = *p.MatrixUnmuteLargeRooms
		}
		err = c.saveSettings()
		s := c.settings
		c.mu.Unlock()
		return networkSettingsView(&s), ok, err
	}
	return nil, false, nil
}

func networkSettingsView(s *networks.Settings) map[string]any {
	return map[string]any{
		"slack_unmute_channels":       s.Slack.UnmuteChannels,
		"linkedin_sync_conversations": s.LinkedIn.SyncConversations,
		"matrix_private_receipts":     s.Matrix.PrivateReceipts,
		"matrix_unmute_large_rooms":   s.Matrix.UnmuteLargeRooms,
		"applies":                     "next_start",
	}
}
