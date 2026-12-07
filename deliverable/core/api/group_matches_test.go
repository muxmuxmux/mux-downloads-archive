package api

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"most/core/localmx"
	"most/core/people"
	"most/core/store"
)

func TestGroupMatchesUseExactJoinedRoomAndScopedAccount(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := c.ctx
	if _, err := c.Store.DB.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS portal (
		bridge_id TEXT, id TEXT, receiver TEXT, mxid TEXT, parent_id TEXT,
		room_type TEXT, user_blocked BOOL, message_request BOOL, metadata TEXT
	)`); err != nil {
		t.Fatal(err)
	}
	const workAccount, hiddenAccount = "matrix:@alex:example.com", "matrix:@owner:example.com"
	for _, account := range []string{workAccount, hiddenAccount} {
		if err := c.Store.UpsertAccount(ctx, &store.Account{ID: account, Network: "matrix", Kind: "chat"}); err != nil {
			t.Fatal(err)
		}
	}
	work, err := c.Store.CreateProfile(ctx, "Work", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err = c.Store.SetAccountMember(ctx, work.ID, workAccount, true); err != nil {
		t.Fatal(err)
	}
	addIdentity := func(native string, person int64) id.UserID {
		t.Helper()
		mxid := localmx.GhostMXID("matrix", networkid.UserID(native))
		identity, _, err := c.Store.EnsureIdentity(ctx, "matrix", native, mxid.String())
		if err != nil {
			t.Fatal(err)
		}
		if _, err = c.Store.DB.ExecContext(ctx, `INSERT INTO most_person_identity (person_id, identity_id, source)
			VALUES (?, ?, 'manual')`, person, identity); err != nil {
			t.Fatal(err)
		}
		return mxid
	}
	addPerson := func(native, name string, self bool) (int64, id.UserID) {
		t.Helper()
		var person int64
		if err := c.Store.DB.QueryRowContext(ctx, `INSERT INTO most_person (display_name, is_self)
			VALUES (?, ?) RETURNING id`, name, self).Scan(&person); err != nil {
			t.Fatal(err)
		}
		if !self {
			conv, _, err := c.Store.EnsureConversation(ctx, "!direct-"+native+":most.local", workAccount, "dm")
			if err != nil {
				t.Fatal(err)
			}
			if _, err = c.Store.DB.ExecContext(ctx, `UPDATE most_conversation SET thread_kind='person', thread_person_id=? WHERE id=?`, person, conv); err != nil {
				t.Fatal(err)
			}
		}
		return person, addIdentity(native, person)
	}
	_, _ = addPerson("@owner:example.com", "Other Example", true)
	_, _ = addPerson("@alex:example.com", "Alex Example", true)
	alice, aliceSeat := addPerson("@alice:example.com", "Alice Example", false)
	bob, bobSeat := addPerson("@bob:example.com", "Bob Example", false)
	_, charlieSeat := addPerson("@charlie:example.com", "Charlie Example", false)
	put := func(room string, seat id.UserID, membership event.Membership) {
		t.Helper()
		raw, err := json.Marshal(event.MemberEventContent{Membership: membership})
		if err != nil {
			t.Fatal(err)
		}
		if err = c.Store.PutState(ctx, &store.StateEvent{
			RoomID: room, Type: event.StateMember.Type, StateKey: seat.String(), Content: raw,
		}); err != nil {
			t.Fatal(err)
		}
	}
	makeRoom := func(portal, account string, blocked, request bool, owner event.Membership, seats ...id.UserID) (int64, string) {
		t.Helper()
		portal = "!" + strings.TrimPrefix(portal, "space:") + ":example.com"
		key := networkid.PortalKey{ID: networkid.PortalID(portal), Receiver: networkid.UserLoginID(strings.TrimPrefix(account, "matrix:"))}
		native := localmx.RoomIDFor("matrix", key).String()
		conv, _, err := c.Store.EnsureConversation(ctx, native, account, "group")
		if err != nil {
			t.Fatal(err)
		}
		if _, err = c.Store.DB.ExecContext(ctx, `INSERT INTO portal VALUES ('matrix', ?, ?, ?, '', '', ?, ?, '{}')`,
			portal, key.Receiver, native, blocked, request); err != nil {
			t.Fatal(err)
		}
		if err = c.Store.SetConversationTitle(ctx, conv, "Same label"); err != nil {
			t.Fatal(err)
		}
		if owner != "" {
			put(native, localmx.OwnerMXID, owner)
		}
		var peers []string
		for _, seat := range seats {
			put(native, seat, event.MembershipJoin)
			peer, _ := localmx.ParseGhostMXID("matrix", seat)
			peers = append(peers, string(peer))
		}
		local := &localmx.Connector{Store: c.Store}
		if err := local.SetGroupRosterProof(ctx, "matrix", key, peers); err != nil {
			t.Fatal(err)
		}
		return conv, native
	}
	exact, exactRoom := makeRoom("space:exact", workAccount, false, false, event.MembershipJoin, aliceSeat, bobSeat)
	put(exactRoom, charlieSeat, event.MembershipLeave)
	left, _ := makeRoom("space:left", workAccount, false, false, event.MembershipJoin, aliceSeat)
	right, _ := makeRoom("space:right", workAccount, false, false, event.MembershipJoin, bobSeat)
	if _, err = c.Store.DB.ExecContext(ctx, `UPDATE most_conversation SET thread_group_id = ? WHERE id IN (?, ?)`, left, left, right); err != nil {
		t.Fatal(err)
	}
	_, _ = makeRoom("space:hidden", hiddenAccount, false, false, event.MembershipJoin, aliceSeat, bobSeat)
	_, _ = makeRoom("space:blocked", workAccount, true, false, event.MembershipJoin, aliceSeat, bobSeat)
	_, _ = makeRoom("space:request", workAccount, false, true, event.MembershipJoin, aliceSeat, bobSeat)
	_, _ = makeRoom("space:departed", workAccount, false, false, event.MembershipLeave, aliceSeat, bobSeat)
	_, _ = makeRoom("space:partial", workAccount, false, false, "", aliceSeat, bobSeat)
	_, _ = makeRoom("space:unknown", workAccount, false, false, event.MembershipJoin, aliceSeat, bobSeat, "@ghost:most.local")
	_, _ = makeRoom("space:extra", workAccount, false, false, event.MembershipJoin, aliceSeat, bobSeat, charlieSeat)
	otherBob := addIdentity("@bob-alt:example.com", bob)
	_, _ = makeRoom("space:ambiguous", workAccount, false, false, event.MembershipJoin, aliceSeat, bobSeat, otherBob)
	input := groupSelection{PersonIDs: []int64{bob, alice}, ProfileID: work.ID}
	var got groupCreationOptions
	if err = json.Unmarshal(call(t, c, "chat.group_options", input), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.ExistingGroups) != 1 || got.ExistingGroups[0].ConversationID != exact {
		t.Fatalf("not exactly one linked native room: %+v", got.ExistingGroups)
	}
	if got.SuggestedGroupName != "Alex · Alice · Bob" || len(got.Members) != 2 {
		t.Fatalf("invalid scope or self entered recipient roster: %q (%d)", got.SuggestedGroupName, len(got.Members))
	}
	for _, candidate := range got.Candidates {
		if candidate.Available {
			t.Fatal("fixture started a group connector")
		}
	}
	open := openGroupMatchRequest{groupSelection: input, ConversationID: exact, MatchKey: got.ExistingGroups[0].MatchKey}
	var target directChatTarget
	if err = json.Unmarshal(call(t, c, "chat.open_group_match", open), &target); err != nil || target.ConversationID != exact || target.GroupID != 0 {
		t.Fatalf("open redirected away from reviewed room: %+v %v", target, err)
	}
	put(exactRoom, bobSeat, event.MembershipLeave)
	put(exactRoom, otherBob, event.MembershipJoin)
	if !strings.Contains(callErr(c, "chat.open_group_match", open), "recipients changed") {
		t.Fatal("a different provider seat for the same person reused the reviewed match")
	}
}

func TestSuggestedNewGroupNameKeepsOwnNameWithinProviderLimit(t *testing.T) {
	members := []*people.PersonSummary{{DisplayName: "Alice Example"}, {DisplayName: "Bob Example"}, {DisplayName: "Charlie Example"}}
	got := suggestedNewGroupName("Émilie Example", members, 17)
	if !strings.HasPrefix(got, "Émilie") || len(got) > 17 || !utf8.ValidString(got) {
		t.Fatalf("provider name suggestion dropped the user or clipped UTF-8: %q", got)
	}
	if slices.Contains(strings.Fields(suggestedNewGroupName("owner@example.com", members, 0)), "owner@example.com") {
		t.Fatal("email leaked into a suggested group name")
	}
}
