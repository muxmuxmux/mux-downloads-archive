package localmx

import (
	"context"
	"testing"
	"time"

	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"
)

// Invited and knocking members are not participants until they join (chat-networks.md "Chat state").
func TestPendingMembersAreNotParticipants(t *testing.T) {
	ctx := context.Background()
	c, _ := newTestConnector(t)
	alice := c.GhostIntent(networkid.UserID("alice"))
	room, err := c.BotIntent().CreateRoom(ctx, &mautrix.ReqCreateRoom{
		BeeperLocalRoomID:    c.GenerateDeterministicRoomID(networkid.PortalKey{ID: "group1", Receiver: "1613555"}),
		Name:                 "Climbing",
		BeeperInitialMembers: []id.UserID{OwnerMXID, alice.GetMXID()},
	})
	if err != nil {
		t.Fatal(err)
	}
	convID := mustConv(t, c, room)
	count := func() int {
		ids, err := c.Store.ConversationIdentities(ctx, convID)
		if err != nil {
			t.Fatal(err)
		}
		return len(ids)
	}
	base := count()
	setMember := func(user id.UserID, m event.Membership) {
		t.Helper()
		if _, err := c.BotIntent().SendState(ctx, room, event.StateMember, user.String(),
			&event.Content{Parsed: &event.MemberEventContent{Membership: m}}, time.Time{}); err != nil {
			t.Fatal(err)
		}
	}
	bob := c.GhostIntent(networkid.UserID("bob")).GetMXID()
	carol := c.GhostIntent(networkid.UserID("carol")).GetMXID()
	dan := c.GhostIntent(networkid.UserID("dan")).GetMXID()
	setMember(bob, event.MembershipKnock)
	setMember(carol, event.MembershipInvite)
	setMember(dan, event.MembershipBan)
	for _, user := range []id.UserID{bob, carol, dan} {
		if ident, err := c.Store.IdentityByMXID(ctx, user.String()); ident != nil || err != nil {
			t.Fatalf("non-join introduced an identity: found=%t, err=%v", ident != nil, err)
		}
	}
	if got := count(); got != base {
		t.Fatalf("knock or invite added participants: %d, want %d", got, base)
	}
	setMember(carol, event.MembershipJoin)
	if got := count(); got != base+1 {
		t.Fatalf("join did not add participant: %d, want %d", got, base+1)
	}
	setMember(carol, event.MembershipLeave)
	if got := count(); got != base {
		t.Fatalf("leave did not remove participant: %d, want %d", got, base)
	}
}
