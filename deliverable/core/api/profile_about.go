package api

import (
	"context"
	"errors"
	"time"
	"unicode/utf8"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/id"

	"most/core/localmx"
	"most/core/networks"
	"most/core/store"
)

func (c *Core) onProfileAbout(e networks.ProfileAboutEvent) {
	if e.Login == nil || e.Network == "" || !utf8.ValidString(e.Text) || len(e.Text) > 4096 {
		return
	}
	accountID := localmx.AccountID(e.Network, e.Login.ID)
	var expiresMS int64
	if !e.Expires.IsZero() {
		expiresMS = e.Expires.UnixMilli()
	}
	changed, err := c.Store.RecordProfileAbout(c.ctx, accountID, e.Network, e.NativeIDs, e.Text, e.Updated.UnixMilli(), expiresMS)
	if err == nil && changed {
		c.publish(map[string]any{"type": "profile.about.changed"})
		if e.Network == "discord" || e.Network == "line" {
			c.storiesChanged()
		}
	}
}

func (c *Core) profileAbout(ctx context.Context, personID, conversationID int64, profileID string) (store.ProfileAboutValue, error) {
	accounts, _, err := c.reads.ProfileAccounts(ctx, profileID)
	if err != nil {
		return store.ProfileAboutValue{}, err
	}
	about, err := c.reads.ProfileAboutInAccounts(ctx, personID, conversationID, c.now().UnixMilli(), accounts)
	if err != nil || about.Text != "" || conversationID == 0 {
		return about, err
	}
	network, login, account, portal, err := c.directProfilePeer(ctx, conversationID)
	if err != nil || network == nil || network.CachedProfileAbout == nil || (accounts != nil && !accounts[account]) {
		return about, err
	}
	about.Text, err = network.CachedProfileAbout(ctx, login, portal)
	return about, err
}

func (c *Core) directProfilePeer(ctx context.Context, conversationID int64) (*networks.Network, *bridgev2.UserLogin, string, networkid.PortalID, error) {
	conversation, err := c.reads.GetConversation(ctx, conversationID)
	if err != nil || conversation == nil || conversation.Kind != "dm" {
		return nil, nil, "", "", err
	}
	network, err := networks.Get(conversation.Network)
	if err != nil || (network.FetchProfileAbout == nil && network.CachedProfileAbout == nil) {
		return nil, nil, "", "", nil
	}
	bridgeID, portal, ok := localmx.ParseRoomID(id.RoomID(conversation.NativeID))
	if !ok || bridgeID != network.ID {
		return nil, nil, "", "", nil
	}
	account, err := c.reads.GetAccount(ctx, conversation.AccountID)
	if err != nil || account == nil || account.BridgeID != bridgeID ||
		portal.Receiver == "" || localmx.AccountID(bridgeID, portal.Receiver) != account.ID {
		return nil, nil, "", "", err
	}
	login, err := c.bridgeLogin(account)
	if err != nil {
		return nil, nil, "", "", nil
	}
	return network, login, account.ID, portal.ID, nil
}

func (c *Core) refreshProfileAbout(ctx context.Context, conversationID int64) (store.ProfileAboutValue, error) {
	network, login, account, portal, err := c.directProfilePeer(ctx, conversationID)
	if err != nil {
		return store.ProfileAboutValue{}, err
	}
	if network == nil || network.FetchProfileAbout == nil {
		return store.ProfileAboutValue{}, errors.New("this chat has no profile refresh")
	}
	if network.ID == "telegram" {
		release, err := c.startTelegramProfileRead(ctx)
		if err != nil {
			return store.ProfileAboutValue{}, err
		}
		defer release()
	} else {
		if !c.profileReadMu.TryLock() {
			return store.ProfileAboutValue{}, errors.New("a profile refresh is already running")
		}
		defer c.profileReadMu.Unlock()
		if c.now().Sub(c.lastProfileRead) < 10*time.Second {
			return store.ProfileAboutValue{}, errors.New("profile refresh is temporarily paused")
		}
		c.lastProfileRead = c.now()
	}
	fetchCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	fetchStarted := c.now().UnixMilli()
	snapshot, err := network.FetchProfileAbout(fetchCtx, login, portal)
	if err != nil {
		if network.ID == "telegram" {
			c.telegramFlood(c.ctx, c.graph, err, networks.Graph)
		}
		return store.ProfileAboutValue{}, err
	}
	if snapshot.NativeID == "" || !utf8.ValidString(snapshot.Text) || len(snapshot.Text) > 4096 {
		return store.ProfileAboutValue{}, errors.New("the provider returned invalid profile text")
	}
	now := c.now().UnixMilli()
	var expiresMS int64
	if !snapshot.Expires.IsZero() {
		expiresMS = snapshot.Expires.UnixMilli()
	}
	updated := now
	if network.ID == "slack" {
		updated = fetchStarted
	}
	changed, err := c.Store.RecordProfileAbout(ctx, account, network.ID, []string{snapshot.NativeID}, snapshot.Text, updated, expiresMS)
	if err != nil {
		return store.ProfileAboutValue{}, err
	}
	if changed {
		c.publish(map[string]any{"type": "profile.about.changed"})
	}
	return c.reads.ProfileAbout(ctx, 0, conversationID, now)
}
