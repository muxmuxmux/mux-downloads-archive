//go:build goolm

package matrix

import (
	"net/url"
	"strings"
	"time"

	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"
)

// Invite is one pending Matrix room invitation, read from its invite state (matrix.md
// "Conversations", requests.md). It is read-only: mux never accepts, declines, joins or leaves.
type Invite struct {
	Inviter     id.UserID `json:"inviter"`
	InviterName string    `json:"inviter_name,omitempty"`
	RoomName    string    `json:"room_name,omitempty"`
	Direct      bool      `json:"direct,omitempty"`
	TS          int64     `json:"ts,omitempty"`
}

// noteInvites keeps the pending invitations in the login metadata: an invite adds one, the room
// showing up as joined or left (answered in another client) removes it. The caller saves the
// metadata with the sync position.
func (c *MatrixClient) noteInvites(resp *mautrix.RespSync) {
	c.mu.Lock()
	defer c.mu.Unlock()
	meta := c.meta()
	own := meta.UserID
	for roomID, room := range resp.Rooms.Invite {
		if room == nil {
			continue
		}
		inv := &Invite{}
		var create *event.Event
		for _, evt := range room.State.Events {
			if evt == nil || evt.StateKey == nil {
				continue
			}
			evt.Type.Class = event.StateEventType
			parse(evt)
			switch evt.Type.Type {
			case event.StateMember.Type:
				if m, _ := evt.Content.Parsed.(*event.MemberEventContent); m != nil && id.UserID(*evt.StateKey) == own && m.Membership == event.MembershipInvite {
					inv.Inviter, inv.Direct, inv.TS = evt.Sender, m.IsDirect, evt.Timestamp
				}
			case event.StateRoomName.Type:
				if n, _ := evt.Content.Parsed.(*event.RoomNameEventContent); n != nil {
					inv.RoomName = strings.TrimSpace(n.Name)
				}
			case event.StateCreate.Type:
				create = evt
			}
		}
		if create != nil && isSpace([]*event.Event{create}) {
			// A space is not a chat (matrix.md "Conversations").
			continue
		}
		for _, evt := range room.State.Events {
			if evt != nil && evt.StateKey != nil && inv.Inviter != "" && id.UserID(*evt.StateKey) == inv.Inviter && evt.Type.Type == event.StateMember.Type {
				if m, _ := evt.Content.Parsed.(*event.MemberEventContent); m != nil {
					inv.InviterName = strings.TrimSpace(m.Displayname)
				}
			}
		}
		if old := meta.Invites[roomID]; old != nil && old.TS != 0 {
			inv.TS = old.TS
		}
		if inv.TS == 0 {
			inv.TS = time.Now().UnixMilli()
		}
		if meta.Invites == nil {
			meta.Invites = map[id.RoomID]*Invite{}
		}
		meta.Invites[roomID] = inv
	}
	for roomID := range resp.Rooms.Join {
		delete(meta.Invites, roomID)
	}
	for roomID := range resp.Rooms.Leave {
		delete(meta.Invites, roomID)
	}
}

// Invites lists the pending invitations by room.
func (c *MatrixClient) Invites() map[id.RoomID]Invite {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := map[id.RoomID]Invite{}
	for roomID, inv := range c.meta().Invites {
		if inv != nil {
			out[roomID] = *inv
		}
	}
	return out
}

// InviteLink is the matrix.to link that opens an invited room in the user's Matrix client, with
// the inviter's server to route through (requests.md "Open in app").
func InviteLink(roomID id.RoomID, inviter id.UserID) string {
	link := "https://matrix.to/#/" + strings.ReplaceAll(url.PathEscape(string(roomID)), "%21", "!")
	if server := inviter.Homeserver(); server != "" {
		link += "?via=" + url.QueryEscape(server)
	}
	return link
}
