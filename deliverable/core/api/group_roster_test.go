package api

import (
	"encoding/json"
	"strings"
	"testing"

	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/event"

	"most/core/localmx"
	"most/core/store"
)

func TestWhatsAppGroupRosterSeparatesExactSeatsFromContactLinks(t *testing.T) {
	dir := t.TempDir()
	room := localmx.RoomIDFor("whatsapp", networkid.PortalKey{ID: "fixture@g.us", Receiver: "1"}).String()
	var groupID, linkedContact int64
	writeMember := func(c *Core, key, name string, membership event.Membership) {
		t.Helper()
		b, err := json.Marshal(event.MemberEventContent{Membership: membership, Displayname: name})
		if err != nil {
			t.Fatal(err)
		}
		if err = c.Store.PutState(c.ctx, &store.StateEvent{RoomID: room, Type: event.StateMember.Type, StateKey: key, Content: b}); err != nil {
			t.Fatal(err)
		}
	}
	ghost := func(native string) string { return localmx.GhostMXID("whatsapp", networkid.UserID(native)).String() }
	func() {
		c := openCore(t, dir, nil, nil)
		defer c.Shutdown()
		groupID = groupConversation(t, c.Core, room, "Book club")
		for _, stmt := range []string{
			`CREATE TABLE whatsmeow_lid_map (lid TEXT PRIMARY KEY, pn TEXT UNIQUE NOT NULL)`,
			`INSERT INTO whatsmeow_lid_map VALUES ('9001','16135550101'), ('9002','16135550102'), ('9003','16135550103')`,
			`CREATE TABLE whatsmeow_device (jid TEXT, lid TEXT)`,
			`INSERT INTO whatsmeow_device VALUES
				('2:1@s.whatsapp.net', NULL),
				('1:1@s.whatsapp.net', '9099:1@lid'),
				('3:1@s.whatsapp.net', NULL),
				(NULL, '9100:1@lid')`,
		} {
			if _, err := c.Store.DB.ExecContext(c.ctx, stmt); err != nil {
				t.Fatal(err)
			}
		}
		writeMember(c.Core, localmx.OwnerMXID.String(), "", event.MembershipJoin)
		writeMember(c.Core, localmx.BotMXID("whatsapp").String(), "", event.MembershipJoin)
		writeMember(c.Core, ghost("lid-9099"), "", event.MembershipJoin)
		fix := func(native, name string, membership event.Membership) int64 {
			t.Helper()
			id, _, err := c.Store.EnsureIdentity(c.ctx, "whatsapp", native, ghost(native))
			if err != nil {
				t.Fatal(err)
			}
			if err = c.Store.SetIdentityName(c.ctx, id, name); err != nil {
				t.Fatal(err)
			}
			writeMember(c.Core, ghost(native), name, membership)
			return id
		}
		alice := fix("lid-9001", "Alice Example", event.MembershipJoin)
		bob := fix("lid-9002", "Bob Example", event.MembershipJoin)
		charlie := fix("lid-9003", "Charlie Example", event.MembershipJoin)
		departed := fix("lid-9004", "Drew Example", event.MembershipLeave)
		fix("16135550101", "Alice Example", event.MembershipJoin) // an independently verified alias
		var err error
		if linkedContact, _, err = c.people.Merge(c.ctx, nil, []int64{alice, bob}); err != nil {
			t.Fatal(err)
		}
		// Existing databases may have the state without a conversation index row, or historical
		// senders in that index who have already left.
		for _, id := range []int64{alice, bob, charlie, departed} {
			if err = c.Store.AddConversationIdentity(c.ctx, groupID, id); err != nil {
				t.Fatal(err)
			}
		}
	}()

	// Opening an already synced store projects the roster without any provider refresh.
	c := openCore(t, dir, nil, nil)
	defer c.Shutdown()
	group := func() GroupDetail {
		t.Helper()
		var out GroupDetail
		if err := json.Unmarshal(call(t, c.Core, "group.get", map[string]any{"conversation_id": groupID}), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	d := group()
	if d.Roster == nil || len(d.Roster.Members) != 4 || d.Roster.Incomplete || len(d.Members) != 2 {
		t.Fatalf("expected four joined seats and two canonical collage contacts: %+v", d)
	}
	if seats := d.Roster.Members; !seats[0].Self || seats[1].Person != linkedContact || seats[2].Person != linkedContact ||
		seats[1].ID == seats[2].ID || seats[1].Name != "Alice Example" || seats[2].Name != "Bob Example" {
		t.Fatalf("unexpected account roster presentation: %+v", seats)
	}
	params := map[string]any{"group_ids": []int64{groupID}, "person_ids": []int64{}}
	opts := func() groupCreationOptions {
		t.Helper()
		var out groupCreationOptions
		if err := json.Unmarshal(call(t, c.Core, "chat.group_options", params), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	if options := opts(); options.UnresolvedMembers != 1 || options.Reason == "" {
		t.Fatalf("a two-seat contact link was accepted for copying: %+v", options)
	}
	writeMember(c.Core, ghost("lid-9005"), "Unlinked attendee", event.MembershipJoin)
	if d = group(); len(d.Roster.Members) != 5 || d.Roster.Members[4].Person != 0 {
		t.Fatalf("unresolved but joined member was dropped: %+v", d)
	}
	if options := opts(); options.UnresolvedMembers != 2 || !strings.Contains(options.Reason, "cannot be identified") {
		t.Fatalf("unresolved member was accepted for copying: %+v", options)
	}
	writeMember(c.Core, ghost("lid-9003"), "Charlie Example", event.MembershipLeave)
	if d = group(); len(d.Roster.Members) != 4 || len(d.Members) != 1 {
		t.Fatalf("a departed member remained because of old messages: %+v", d)
	}
}
