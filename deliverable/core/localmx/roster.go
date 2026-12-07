package localmx

import (
	"context"

	"maunium.net/go/mautrix/bridgev2/networkid"

	"most/core/store"
)

// EnsureRosterIdentity writes a member an account's roster listed (directory.md "Rosters"): the
// same identity the member's ghost would get, its keys, a name when it has none yet, and the
// account's roster source with the given relation.
func (c *Connector) EnsureRosterIdentity(ctx context.Context, accountID string, userID networkid.UserID, name, relation string) (int64, error) {
	id, err := c.ensureIdentity(ctx, userID)
	if err != nil {
		return 0, err
	}
	if name != "" {
		if cur, err := c.Store.GetIdentity(ctx, id); err == nil && cur != nil && cur.DisplayName == "" {
			if err = c.Store.SetIdentityName(ctx, id, name); err != nil {
				return 0, err
			}
		}
	}
	if err = c.Store.AddIdentitySource(ctx, id, accountID, store.OriginRoster, relation, 0); err != nil {
		return 0, err
	}
	return id, nil
}
