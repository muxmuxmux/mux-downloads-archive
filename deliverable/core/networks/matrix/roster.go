//go:build goolm

package matrix

import (
	"context"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"
)

// RosterMembers reads a joined room's members for its roster (directory.md "Rosters"): each joined
// member's display name by user ID, through /joined_members. When the members the client already
// knows joined exceed limit, it makes no request and returns nil with that count.
func (c *MatrixClient) RosterMembers(ctx context.Context, roomID string, limit int) (map[string]string, int, error) {
	cli := c.client()
	if cli == nil {
		return nil, 0, bridgev2.ErrNotLoggedIn
	}
	room := id.RoomID(roomID)
	if cli.StateStore != nil {
		if known, err := cli.StateStore.GetAllMembers(ctx, room); err == nil {
			joined := 0
			for _, m := range known {
				if m != nil && m.Membership == event.MembershipJoin {
					joined++
				}
			}
			if joined > limit {
				return nil, joined, nil
			}
		}
	}
	resp, err := cli.JoinedMembers(ctx, room)
	if err != nil {
		return nil, 0, err
	}
	out := make(map[string]string, len(resp.Joined))
	for u, m := range resp.Joined {
		out[string(u)] = m.DisplayName
	}
	return out, len(out), nil
}

// The roster scheduler finds RosterMembers by this method set (api/rosters_matrix.go).
var _ interface {
	RosterMembers(ctx context.Context, roomID string, limit int) (map[string]string, int, error)
} = (*MatrixClient)(nil)
