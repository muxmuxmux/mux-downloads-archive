package api

import (
	"encoding/json"
	"slices"
	"testing"

	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/event"

	"most/core/localmx"
	"most/core/people"
	"most/core/store"
)

func TestExistingWhatsAppGroupShowsActualJoinedAddress(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := c.ctx
	if _, err := c.Store.DB.ExecContext(ctx, `CREATE TABLE portal (
		bridge_id TEXT, id TEXT, receiver TEXT, mxid TEXT, parent_id TEXT,
		room_type TEXT, user_blocked BOOL, message_request BOOL, metadata TEXT)`); err != nil {
		t.Fatal(err)
	}
	const account = "whatsapp:1"
	const portal = "example@g.us"
	key := networkid.PortalKey{ID: portal, Receiver: "1"}
	room := localmx.RoomIDFor("whatsapp", key).String()
	conv := groupConversation(t, c, room, "Example group")
	if _, err := c.Store.DB.ExecContext(ctx, `INSERT INTO portal VALUES ('whatsapp', ?, '1', ?, '', '', 0, 0, '{"last_sync":1}')`,
		portal, room); err != nil {
		t.Fatal(err)
	}
	put := func(ghost, name string) {
		t.Helper()
		data, err := json.Marshal(event.MemberEventContent{Membership: event.MembershipJoin, Displayname: name})
		if err != nil {
			t.Fatal(err)
		}
		if err = c.Store.PutState(ctx, &store.StateEvent{RoomID: room, Type: event.StateMember.Type, StateKey: ghost, Content: data}); err != nil {
			t.Fatal(err)
		}
	}
	put(localmx.OwnerMXID.String(), "")
	want := map[int64]bool{}
	joinedPeers := []string{"16135550111", "16135550121"}
	for _, native := range joinedPeers {
		person := broadcastPerson(t, c, "Example contact", native, false)
		want[person] = true
		put(localmx.GhostMXID("whatsapp", networkid.UserID(native)).String(), "Example contact")
	}
	local := &localmx.Connector{Store: c.Store}
	if err := local.SetGroupRosterProof(ctx, "whatsapp", key, joinedPeers); err != nil {
		t.Fatal(err)
	}
	match, err := c.exactGroupMatch(store.EverythingProfile, newChatScope{all: true}, conv, want)
	if err != nil || match == nil || match.AccountID != account || len(match.Recipients) != 2 {
		t.Fatalf("no exact WhatsApp group match: %+v, %v", match, err)
	}
	addresses := []string{match.Recipients[0].Address, match.Recipients[1].Address}
	slices.Sort(addresses)
	if !slices.Equal(addresses, []string{"+16135550111", "+16135550121"}) {
		t.Fatalf("wrong joined addresses: %v", addresses)
	}
	if _, err = c.Store.DB.ExecContext(ctx, `UPDATE portal SET parent_id='community-example'`); err != nil {
		t.Fatal(err)
	}
	if match, err = c.exactGroupMatch(store.EverythingProfile, newChatScope{all: true}, conv, want); err != nil || match != nil {
		t.Fatalf("possible partial community roster was exposed: %+v, %v", match, err)
	}
}

func TestWhatsAppGroupChoicesKeepDistinctSeatsAndVerifyExactRecipient(t *testing.T) {
	c, _ := newBareCore(t)
	if _, err := c.Store.DB.ExecContext(c.ctx, `
		CREATE TABLE IF NOT EXISTS whatsmeow_lid_map (lid TEXT PRIMARY KEY, pn TEXT);
		INSERT INTO whatsmeow_lid_map (lid, pn) VALUES ('800000000001', '16135550111')`); err != nil {
		t.Fatal(err)
	}
	const account, otherAccount = "whatsapp:16135550100", "whatsapp:16135550101"
	from := func(account string) []*store.IdentitySource {
		return []*store.IdentitySource{{AccountID: account, Origin: store.OriginChat}}
	}
	alice := &people.PersonSummary{ID: 10, DisplayName: "Alice Example", Identities: []*people.IdentityInfo{
		{ID: 13, Network: "whatsapp", NativeID: "lid-800000000001", Sources: from(account)},
		{ID: 11, Network: "whatsapp", NativeID: "16135550111", Sources: from(account)},
		{ID: 12, Network: "whatsapp", NativeID: "16135550112", Sources: from(account)},
		{ID: 14, Network: "whatsapp", NativeID: "16135550114", Sources: from(otherAccount)},
		{ID: 15, Network: "whatsapp", NativeID: "16135550115", Sources: []*store.IdentitySource{{AccountID: account, Origin: store.OriginSearch}}},
	}}
	bob := &people.PersonSummary{ID: 20, DisplayName: "Bob Example", Identities: []*people.IdentityInfo{
		{ID: 21, Network: "whatsapp", NativeID: "16135550121", Sources: from(account)},
	}}
	opts := &groupCreationOptions{Members: []*people.PersonSummary{alice, bob}}
	caps := &NetworkChatCaps{Network: "whatsapp", DisplayName: "WhatsApp", GroupMinMembers: 2}
	scope := newChatScope{accounts: map[string]bool{account: true}}
	selection := groupSelection{ProfileID: "profile-work"}
	known := func(*people.IdentityInfo) bool { return true }
	got, err := c.whatsappGroupCandidate(selection, scope, opts, caps, account, true, known)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Available || !got.RequiresRecipientChoice || len(got.RecipientOptions) != 2 || len(got.IdentityIDs) != 0 {
		t.Fatalf("an ambiguous recipient was silently selected: %+v", got)
	}
	a, b := got.RecipientOptions[0], got.RecipientOptions[1]
	if len(a.Options) != 2 || a.Options[0].Address != "+16135550111" || a.Options[1].Address != "+16135550112" ||
		a.Options[0].IdentityID != 11 || a.Options[1].IdentityID != 12 || len(b.Options) != 1 {
		t.Fatalf("distinct accounts, known aliases or scope were confused: %+v and %+v", a, b)
	}
	if _, err = reviewGroupRecipientChoices(got, nil); err == nil {
		t.Fatal("could create with multiple possible recipients and no choice")
	}
	chosen := map[int64]string{alice.ID: a.Options[1].RecipientKey}
	if ids, err := reviewGroupRecipientChoices(got, chosen); err != nil || !slices.Equal(ids, []int64{12, 21}) {
		t.Fatalf("wrong reviewed identities: %v, %v", ids, err)
	}
	chosen[bob.ID] = a.Options[0].RecipientKey
	if _, err = reviewGroupRecipientChoices(got, chosen); err == nil {
		t.Fatal("could move one person's token to another person")
	}
	delete(chosen, bob.ID)
	differentSender, err := c.whatsappGroupCandidate(selection, scope, opts, caps, otherAccount, true, known)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = reviewGroupRecipientChoices(differentSender, chosen); err == nil {
		t.Fatal("could use the first sender's token on another sending account")
	}
	alice.Identities = slices.DeleteFunc(alice.Identities, func(identity *people.IdentityInfo) bool { return identity.ID == 12 })
	updated, err := c.whatsappGroupCandidate(selection, scope, opts, caps, account, true, known)
	if err != nil || updated.RequiresRecipientChoice || !slices.Equal(updated.IdentityIDs, []int64{11, 21}) {
		t.Fatalf("unexpected remaining unambiguous route: %+v, %v", updated, err)
	}
	if _, err = reviewGroupRecipientChoices(updated, chosen); err == nil {
		t.Fatal("a disappeared identity silently rerouted to the remaining account")
	}
}
