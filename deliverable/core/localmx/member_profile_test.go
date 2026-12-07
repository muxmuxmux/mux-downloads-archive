package localmx

import (
	"context"
	"testing"

	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/id"
)

// A ghost's new avatar and name reach its member event in every joined room, as on a homeserver, so
// bridgev2's member sync sees no drift and does not push the profile again.
func TestGhostProfileUpdatesMemberEvents(t *testing.T) {
	ctx := context.Background()
	c, _ := newTestConnector(t)
	const user = "16135550106"
	room, _ := tagTestRoom(t, c, user)
	ghost := c.GhostIntent(networkid.UserID(user))

	const avatar = id.ContentURIString("mxc://example.com/avatar-a")
	if err := ghost.SetAvatarURL(ctx, avatar); err != nil {
		t.Fatal(err)
	}
	if err := ghost.SetDisplayName(ctx, "Alice Example"); err != nil {
		t.Fatal(err)
	}
	members, err := c.GetMembers(ctx, room)
	if err != nil {
		t.Fatal(err)
	}
	m := members[ghost.GetMXID()]
	if m == nil {
		t.Fatal("the ghost has no member event")
	}
	if m.AvatarURL != avatar || m.Displayname != "Alice Example" {
		t.Fatalf("member event = %q %q, want the ghost's new profile", m.AvatarURL, m.Displayname)
	}

	// Removing the avatar removes it from the member event too.
	if err = ghost.SetAvatarURL(ctx, ""); err != nil {
		t.Fatal(err)
	}
	if m, _ = c.GetMemberInfo(ctx, room, ghost.GetMXID()); m.AvatarURL != "" {
		t.Fatalf("member avatar = %q after removal", m.AvatarURL)
	}
	if m.Membership != "join" {
		t.Fatalf("membership = %q, want join", m.Membership)
	}
}
