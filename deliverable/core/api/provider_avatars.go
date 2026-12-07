package api

import (
	"context"
	"time"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"

	"most/core/localmx"
)

const searchAvatarLifetime = 5 * time.Minute
const searchAvatarLimit = 128

type providerAvatarKey struct {
	account string
	user    networkid.UserID
}

type pendingProviderAvatar struct {
	login *bridgev2.UserLogin
	photo bridgev2.Avatar
	at    time.Time
}

func usableSearchAvatar(photo *bridgev2.Avatar) bool {
	return photo != nil && !photo.Remove && photo.Get != nil && photo.ID != ""
}

func (c *Core) rememberSearchAvatar(target *bridgeTarget, user networkid.UserID, photo *bridgev2.Avatar) {
	if !usableSearchAvatar(photo) {
		return
	}
	now := c.now()
	c.dir.mu.Lock()
	defer c.dir.mu.Unlock()
	if c.dir.searchAvatars == nil {
		c.dir.searchAvatars = make(map[providerAvatarKey]pendingProviderAvatar)
	}
	key := providerAvatarKey{target.accountID, user}
	var oldest providerAvatarKey
	var oldestAt time.Time
	for candidate, avatar := range c.dir.searchAvatars {
		if now.Sub(avatar.at) >= searchAvatarLifetime {
			delete(c.dir.searchAvatars, candidate)
		} else if oldestAt.IsZero() || avatar.at.Before(oldestAt) {
			oldest, oldestAt = candidate, avatar.at
		}
	}
	if _, ok := c.dir.searchAvatars[key]; !ok && len(c.dir.searchAvatars) >= searchAvatarLimit {
		delete(c.dir.searchAvatars, oldest)
	}
	c.dir.searchAvatars[key] = pendingProviderAvatar{target.login, *photo, now}
}

func (c *Core) takeSearchAvatar(target *bridgeTarget, user networkid.UserID) *bridgev2.Avatar {
	c.dir.mu.Lock()
	defer c.dir.mu.Unlock()
	key := providerAvatarKey{target.accountID, user}
	avatar, ok := c.dir.searchAvatars[key]
	delete(c.dir.searchAvatars, key)
	if !ok || avatar.login != target.login || c.now().Sub(avatar.at) >= searchAvatarLifetime {
		return nil
	}
	return &avatar.photo
}

// Refresh a photo returned by the same login's recent search only after its result is chosen.
// The provider profile cooldown also covers this connector avatar download.
func (c *Core) useSearchAvatar(target *bridgeTarget, user networkid.UserID) {
	c.applySearchAvatar(target, user, c.takeSearchAvatar(target, user))
}

// applySearchAvatar also accepts a photo supplied directly for a verified result.
func (c *Core) applySearchAvatar(target *bridgeTarget, user networkid.UserID, photo *bridgev2.Avatar) {
	if !usableSearchAvatar(photo) {
		return
	}
	login := target.login
	mx, local := login.Bridge.Matrix.(*localmx.Connector)
	if !local || login.Client == nil || !login.Client.IsLoggedIn() {
		return
	}
	ctx, cancel := context.WithTimeout(c.ctx, 30*time.Second)
	defer cancel()
	ghost, err := login.Bridge.GetGhostByID(ctx, user)
	if err != nil || ghost == nil || !c.claimProfileRefresh(profileRefresh{target, user}, c.now()) {
		return
	}
	if mx.ApplyProfileRefresh(ctx, ghost, &bridgev2.UserInfo{Avatar: photo}) {
		c.markPeopleDirty()
	}
}
