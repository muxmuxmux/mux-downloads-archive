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

// TestBridgeInfoKeepsTheRequestFlag checks requests.md: a room created as a message request starts
// as one, and the conversation follows the m.bridge flag when bridgev2 resends it.
func TestBridgeInfoKeepsTheRequestFlag(t *testing.T) {
	ctx := context.Background()
	c, _ := newTestConnector(t)
	var seen []bool
	c.RequestChanged = func(_ context.Context, _ int64, request bool) { seen = append(seen, request) }
	key := networkid.PortalKey{ID: "4917000000001@s.whatsapp.net", Receiver: "491700"}
	stranger := c.GhostIntent("4917000000001")
	info := func(request bool) *event.Event {
		empty := ""
		return &event.Event{Type: event.StateBridge, StateKey: &empty, Content: event.Content{Parsed: &event.BridgeEventContent{
			Channel: event.BridgeInfoSection{ID: string(key.ID), MessageRequest: request}}}}
	}
	room, err := c.BotIntent().CreateRoom(ctx, &mautrix.ReqCreateRoom{
		BeeperLocalRoomID:    c.GenerateDeterministicRoomID(key),
		IsDirect:             true,
		BeeperInitialMembers: []id.UserID{OwnerMXID, stranger.GetMXID()},
		InitialState:         []*event.Event{info(true)},
	})
	if err != nil {
		t.Fatal(err)
	}
	convID, _, _ := c.Store.ConversationIDByNativeID(ctx, string(room))
	if conv, _ := c.Store.GetConversation(ctx, convID); conv == nil || !conv.Request {
		t.Fatalf("new room = %+v, want a message request", conv)
	}
	// Accepted (here or on another device): bridgev2 resends m.bridge without the flag.
	if _, err = c.BotIntent().SendState(ctx, room, event.StateBridge, "", &event.Content{Parsed: info(false).Content.Parsed}, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if conv, _ := c.Store.GetConversation(ctx, convID); conv.Request {
		t.Fatal("the flag stayed after m.bridge cleared it")
	}
	if len(seen) != 2 || !seen[0] || seen[1] {
		t.Fatalf("RequestChanged calls = %v, want [true false]", seen)
	}
}

// TestInvitedRoomIsARequest checks requests.md "Google Chat": with InvitesAsRequests, a room the
// user is only invited to is a pending request, m.bridge without the request flag keeps it one,
// joining clears it, and AnswerInviteEvent is the user's join or leave after an invite.
func TestInvitedRoomIsARequest(t *testing.T) {
	ctx := context.Background()
	c, _ := newTestConnector(t)
	c.InvitesAsRequests = true
	key := networkid.PortalKey{ID: "space:AAAA", Receiver: "1001"}
	inviter := c.GhostIntent("1002")
	empty := ""
	info := &event.Event{Type: event.StateBridge, StateKey: &empty, Content: event.Content{Parsed: &event.BridgeEventContent{
		Channel: event.BridgeInfoSection{ID: string(key.ID)}}}}
	room, err := c.BotIntent().CreateRoom(ctx, &mautrix.ReqCreateRoom{
		BeeperLocalRoomID: c.GenerateDeterministicRoomID(key),
		Name:              "Design team",
		// bridgev2 leaves the invited user out of the initial members.
		BeeperInitialMembers: []id.UserID{inviter.GetMXID()},
		InitialState:         []*event.Event{info},
	})
	if err != nil {
		t.Fatal(err)
	}
	convID, _, _ := c.Store.ConversationIDByNativeID(ctx, string(room))
	request := func() bool { conv, _ := c.Store.GetConversation(ctx, convID); return conv != nil && conv.Request }
	if !request() {
		t.Fatal("an invited room must be a request")
	}
	if _, err = c.BotIntent().SendState(ctx, room, event.StateBridge, "", &event.Content{Parsed: info.Content.Parsed}, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if !request() {
		t.Fatal("m.bridge without the flag cleared a pending invitation")
	}
	// The connector reports the user joined (accepted here or elsewhere).
	if err = c.BotIntent().EnsureInvited(ctx, room, OwnerMXID); err != nil {
		t.Fatal(err)
	}
	if request() {
		t.Fatal("joining must clear the invitation")
	}

	// A room the user is in is no request.
	joined, _ := c.BotIntent().CreateRoom(ctx, &mautrix.ReqCreateRoom{
		BeeperLocalRoomID:    c.GenerateDeterministicRoomID(networkid.PortalKey{ID: "space:BBBB", Receiver: "1001"}),
		BeeperInitialMembers: []id.UserID{OwnerMXID, inviter.GetMXID()},
	})
	if id2, _, _ := c.Store.ConversationIDByNativeID(ctx, string(joined)); id2 != 0 {
		if conv, _ := c.Store.GetConversation(ctx, id2); conv.Request {
			t.Error("a joined room is not a request")
		}
	}

	for _, tc := range []struct {
		evt  *event.Event
		want event.Membership
	}{{AnswerInviteEvent(room, true), event.MembershipJoin}, {AnswerInviteEvent(room, false), event.MembershipLeave}} {
		if tc.evt.Type != event.StateMember || tc.evt.GetStateKey() != OwnerMXID.String() || tc.evt.Sender != OwnerMXID ||
			tc.evt.Content.AsMember().Membership != tc.want || tc.evt.Unsigned.PrevContent.AsMember().Membership != event.MembershipInvite {
			t.Errorf("answer event: %+v", tc.evt)
		}
	}
}
