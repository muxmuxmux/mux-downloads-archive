package localmx

import (
	"context"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/id"
)

// projectCachedAvatar repairs a missing local copy of a known bridge picture using existing bytes.
func (c *Connector) projectCachedAvatar(ctx context.Context, user networkid.UserID, uri id.ContentURIString) error {
	if c.Blobs == nil || !c.Blobs.HasLocalAvatar(string(uri)) {
		return nil
	}
	identity, err := c.Store.IdentityByMXID(ctx, string(c.FormatGhostMXID(user)))
	if err != nil || identity == nil || c.Blobs.HasLocalAvatar(identity.Avatar) {
		return err
	}
	return c.Store.RestoreIdentityAvatar(ctx, identity.ID, identity.Avatar, string(uri))
}

// ApplyProfileRefresh uses the bridge's normal update and repairs the case where it considers a
// provider picture unchanged although Mux lost its projection or its local file. ExtraUpdates
// runs under bridgev2's ghost lock, with the caller's existing refresh deadline and avatar source.
func (c *Connector) ApplyProfileRefresh(ctx context.Context, ghost *bridgev2.Ghost, info *bridgev2.UserInfo) (restoredFile bool) {
	copyInfo := *info
	copyInfo.ExtraUpdates = func(ctx context.Context, ghost *bridgev2.Ghost) bool {
		changed := info.ExtraUpdates != nil && info.ExtraUpdates(ctx, ghost)
		if c.Blobs == nil || !ghost.AvatarSet || ghost.AvatarMXC == "" {
			return changed
		}
		if c.Blobs.HasLocalAvatar(string(ghost.AvatarMXC)) {
			_ = c.projectCachedAvatar(ctx, ghost.ID, ghost.AvatarMXC)
			return changed
		}
		photo := info.Avatar
		if photo == nil || photo.Remove || photo.ID != ghost.AvatarID || photo.Get == nil || ctx.Err() != nil {
			return changed
		}
		uri, hash, err := photo.Reupload(ctx, ghost.Intent, [32]byte{}, "")
		if err != nil || !c.Blobs.HasLocalAvatar(string(uri)) || ghost.Intent.SetAvatarURL(ctx, uri) != nil {
			return changed
		}
		ghost.AvatarMXC, ghost.AvatarHash = uri, hash
		restoredFile = true
		return true
	}
	ghost.UpdateInfo(ctx, &copyInfo)
	return restoredFile
}
