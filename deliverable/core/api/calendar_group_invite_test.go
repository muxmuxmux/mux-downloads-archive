package api

import (
	"bytes"
	"encoding/json"
	"testing"

	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/event"

	"most/core/localmx"
	"most/core/store"
)

func TestCalendarGroupInviteCandidatesKeepsExactSeatsAndScopesRoutes(t *testing.T) {
	c, _ := newBareCore(t)
	room := func(native string) string {
		return localmx.RoomIDFor("whatsapp", networkid.PortalKey{ID: networkid.PortalID(native), Receiver: "1"}).String()
	}
	groupRoom := room("readers@g.us")
	group := groupConversation(t, c, groupRoom, "Readers")
	person := broadcastPerson(t, c, "Alice Example", "fixture-person", true)
	convs, _, err := c.Store.PersonConversations(c.ctx, person)
	if err != nil || len(convs) != 1 {
		t.Fatalf("person chats: %v, %v", convs, err)
	}
	dm := convs[0].ID
	dmRoom := room("16135550101@s.whatsapp.net")
	if _, err := c.Store.DB.ExecContext(c.ctx, `UPDATE most_conversation SET native_id = ? WHERE id = ?`, dmRoom, dm); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Store.DB.ExecContext(c.ctx, `CREATE TABLE whatsmeow_lid_map (lid TEXT PRIMARY KEY, pn TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Store.DB.ExecContext(c.ctx, `INSERT INTO whatsmeow_lid_map VALUES ('9001', '16135550101')`); err != nil {
		t.Fatal(err)
	}
	join := func(roomID, native, name string, membership event.Membership, link bool) {
		t.Helper()
		mxid := localmx.GhostMXID("whatsapp", networkid.UserID(native)).String()
		identity, _, err := c.Store.EnsureIdentity(c.ctx, "whatsapp", native, mxid)
		if err != nil {
			t.Fatal(err)
		}
		if link {
			if _, err := c.Store.DB.ExecContext(c.ctx, `INSERT INTO most_person_identity (person_id, identity_id, source) VALUES (?, ?, 'auto')`, person, identity); err != nil {
				t.Fatal(err)
			}
		}
		body, err := json.Marshal(event.MemberEventContent{Membership: membership, Displayname: name})
		if err != nil {
			t.Fatal(err)
		}
		if err := c.Store.PutState(c.ctx, &store.StateEvent{RoomID: roomID, Type: event.StateMember.Type, StateKey: mxid, Content: body}); err != nil {
			t.Fatal(err)
		}
	}
	join(groupRoom, "lid-9001", "Alice", event.MembershipJoin, true)
	join(groupRoom, "16135550101", "Alice alias", event.MembershipJoin, true)
	join(groupRoom, "16135550102", "Bob", event.MembershipJoin, true)
	join(groupRoom, "16135550103", "Drew", event.MembershipLeave, false)
	join(groupRoom, "1", "Organizer", event.MembershipJoin, false)
	join(dmRoom, "16135550101", "Alice alias", event.MembershipJoin, false)
	join(groupRoom, "16135550104", "Private Unknown", event.MembershipJoin, false)
	join(groupRoom, "16135550105", "Private Organizer Alias", event.MembershipJoin, false)
	if _, err := c.Store.DB.ExecContext(c.ctx, `UPDATE most_identity SET avatar = ? WHERE network = 'whatsapp' AND native_id IN ('lid-9001','16135550101','16135550102','16135550104','16135550105')`, "mxc://most.local/private-fixture"); err != nil {
		t.Fatal(err)
	}
	organizer := broadcastPerson(t, c, "Organizer Fixture", "organizer-fixture", false)
	if _, err := c.Store.DB.ExecContext(c.ctx, `UPDATE most_person SET is_self = 1 WHERE id = ?`, organizer); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Store.DB.ExecContext(c.ctx, `INSERT INTO most_person_identity (person_id, identity_id, source)
		SELECT ?, id, 'auto' FROM most_identity WHERE network = 'whatsapp' AND native_id = '16135550105'`, organizer); err != nil {
		t.Fatal(err)
	}

	charlie := broadcastPerson(t, c, "Charlie Fixture", "fixture-charlie", false)
	join(groupRoom, "16135550106", "Charlie", event.MembershipJoin, false)
	addAddress := func(personID int64, network, native, address string) {
		t.Helper()
		identity, _, err := c.Store.EnsureIdentity(c.ctx, network, native, "")
		if err != nil {
			t.Fatal(err)
		}
		if err := c.Store.AddIdentityKey(c.ctx, identity, "email", address); err != nil {
			t.Fatal(err)
		}
		if _, err := c.Store.DB.ExecContext(c.ctx, `INSERT INTO most_person_identity (person_id, identity_id, source) VALUES (?, ?, 'auto')`, personID, identity); err != nil {
			t.Fatal(err)
		}
	}
	addAddress(charlie, "whatsapp", "16135550106", "unverified@example.com")
	addAddress(charlie, "emailsig", "signature-fixture", "signature@example.com")
	addAddress(charlie, "androidcontacts", "device/charlie", "charlie@example.com")
	addAddress(person, "maccontacts", "device/ambiguous", "ambiguous@example.com")

	lookup := func(profile string) calendarGroupInviteCandidates {
		t.Helper()
		var got calendarGroupInviteCandidates
		raw := call(t, c, "calendar.group_invite_candidates", calendarGroupInviteParams{GroupID: group, ProfileID: profile})
		for _, hidden := range []string{"Private Unknown", "Private Organizer Alias"} {
			if bytes.Contains(raw, []byte(hidden)) {
				t.Fatal("serialized roster exposed a private member")
			}
		}
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	got := lookup(store.EverythingProfile)
	if !got.Incomplete || got.UnresolvedCount != 2 || len(got.Members) != 3 {
		t.Fatalf("unexpected roster: %+v", got)
	}
	alice, bob := got.Members[0], got.Members[1]
	if alice.Name != "Alice" || alice.Avatar != "mxc://most.local/private-fixture" || bob.Name != "Bob" || alice.PersonID != bob.PersonID || alice.Key == bob.Key ||
		len(alice.Routes) != 1 || alice.Routes[0].ConversationID != dm || len(bob.Routes) != 0 {
		t.Fatalf("routes were not bound to exact seats: %+v", got.Members)
	}

	contact := got.Members[2]
	if contact.Name != "Charlie" || len(contact.Emails) != 1 || contact.Emails[0] != "charlie@example.com" ||
		len(contact.Routes) != 0 || len(alice.Emails) != 0 || len(bob.Emails) != 0 {
		t.Fatalf("unexpected device contact address choices: %+v", got.Members)
	}

	var work store.Profile
	if err := json.Unmarshal(call(t, c, "profiles.create", map[string]any{"name": "Work"}), &work); err != nil {
		t.Fatal(err)
	}
	call(t, c, "profiles.assign", map[string]any{"conversation_id": group, "profile_id": work.ID})
	if err := callErr(c, "calendar.group_invite_candidates", calendarGroupInviteParams{GroupID: group, ProfileID: work.ID}); err == "" {
		t.Fatal("explicit group assignment exposed a group on an out-of-scope account")
	}
	call(t, c, "profiles.set_account", map[string]any{"profile_id": work.ID, "account_id": "whatsapp:1", "member": true})
	call(t, c, "profiles.assign", map[string]any{"thread_id": store.PersonThreadID(person), "profile_id": store.GlobalProfile})
	call(t, c, "profiles.assign", map[string]any{"thread_id": store.PersonThreadID(charlie), "profile_id": store.GlobalProfile})
	got = lookup(work.ID)
	raw := call(t, c, "calendar.group_invite_candidates", calendarGroupInviteParams{GroupID: group, ProfileID: work.ID})
	for _, hidden := range []string{"Alice", "Bob", "Charlie", "charlie@example.com", "mxc://most.local/private-fixture", alice.Key, bob.Key} {
		if bytes.Contains(raw, []byte(hidden)) {
			t.Fatal("serialized roster exposed out-of-scope member details")
		}
	}
	if len(got.Members) != 0 || !got.Incomplete || got.UnresolvedCount != 4 {
		t.Fatalf("out-of-scope DM was offered: %+v", got)
	}

	second := groupConversation(t, c, room("other@g.us"), "Other readers")
	if _, err := c.Store.DB.ExecContext(c.ctx, `UPDATE most_conversation SET thread_group_id = ? WHERE id IN (?, ?)`, group, group, second); err != nil {
		t.Fatal(err)
	}
	got = lookup(store.EverythingProfile)
	if !got.NeedsRoomSelection || got.ConversationID != 0 || len(got.Rooms) != 2 || len(got.Members) != 0 {
		t.Fatalf("merged roster was exposed without an explicit room: %+v", got)
	}
	var selected calendarGroupInviteCandidates
	if err := json.Unmarshal(call(t, c, "calendar.group_invite_candidates", calendarGroupInviteParams{
		GroupID: group, ProfileID: store.EverythingProfile, ConversationID: second,
	}), &selected); err != nil {
		t.Fatal(err)
	}
	if selected.NeedsRoomSelection || selected.ConversationID != second || !selected.Incomplete || len(selected.Members) != 0 {
		t.Fatalf("selected unavailable roster leaked members from a sibling room: %+v", selected)
	}
	if err := callErr(c, "calendar.group_invite_candidates", calendarGroupInviteParams{
		GroupID: group, ProfileID: store.EverythingProfile, ConversationID: dm,
	}); err == "" {
		t.Fatal("accepted a room outside the canonical group")
	}

}
