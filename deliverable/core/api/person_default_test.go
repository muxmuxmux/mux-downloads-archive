package api

import (
	"encoding/json"
	"testing"

	"maunium.net/go/mautrix/bridgev2/networkid"

	"most/core/localmx"
	"most/core/store"
)

func TestPersonDefaultDistinguishesWhatsAppDestinationsAndScope(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := c.ctx
	first := broadcastPerson(t, c, "Alice Fixture", "16135550101", true)
	second := broadcastPerson(t, c, "Alice Fixture", "16135550102", true)
	type seat struct {
		conversation int64
		identity     int64
	}
	var seats []seat
	for i, person := range []int64{first, second} {
		convs, _, err := c.Store.PersonConversations(ctx, person)
		if err != nil || len(convs) != 1 {
			t.Fatalf("fixture conversation: %v, %v", convs, err)
		}
		ids, err := c.Store.ConversationIdentities(ctx, convs[0].ID)
		if err != nil || len(ids) != 1 {
			t.Fatalf("fixture identity: %v, %v", ids, err)
		}
		peer := []string{"16135550101", "16135550102"}[i]
		room := localmx.RoomIDFor("whatsapp", networkid.PortalKey{ID: networkid.PortalID(peer), Receiver: "1"}).String()
		if _, err := c.Store.DB.ExecContext(ctx, `UPDATE most_conversation SET native_id = ? WHERE id = ?`, room, convs[0].ID); err != nil {
			t.Fatal(err)
		}
		seats = append(seats, seat{convs[0].ID, ids[0]})
	}
	person, _, err := c.people.Merge(ctx, nil, []int64{seats[0].identity, seats[1].identity})
	if err != nil {
		t.Fatal(err)
	}
	detail := func(profile string) personView {
		t.Helper()
		var got personView
		if err := json.Unmarshal(call(t, c, "person.get", map[string]any{"person_id": person, "profile_id": profile}), &got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	got := detail(store.EverythingProfile)
	if len(got.DefaultRoutes) != 2 || got.DefaultRoutes[0].Recipient == got.DefaultRoutes[1].Recipient {
		t.Fatalf("distinct destination seats collapsed: %+v", got.DefaultRoutes)
	}
	p := map[string]any{"person_id": person, "profile_id": store.EverythingProfile,
		"conversation_id": seats[1].conversation, "account_id": "whatsapp:1"}
	call(t, c, "person.set_default_channel", p)
	got = detail(store.EverythingProfile)
	if got.DefaultChannel == nil || got.DefaultChannel.ConversationID != seats[1].conversation ||
		got.DefaultChannel.AccountID != "whatsapp:1" {
		t.Fatalf("substituted default destination: %+v", got.DefaultChannel)
	}
	p["account_id"] = "whatsapp:wrong"
	if err := callErr(c, "person.set_default_channel", p); err == "" {
		t.Fatal("accepted a different sending account")
	}
	p["account_id"] = "whatsapp:1"
	p["peer"] = "16135550101"
	if err := callErr(c, "person.set_default_channel", p); err == "" {
		t.Fatal("accepted a stale peer for the selected conversation")
	}

	profile, err := c.Store.CreateProfile(ctx, "Fixture profile", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if got := detail(profile.ID); got.DefaultChannel != nil || len(got.DefaultRoutes) != 0 {
		t.Fatal("exposed a route outside the profile")
	}
	if _, _, err := c.people.Split(ctx, person, []int64{seats[1].identity}); err != nil {
		t.Fatal(err)
	}
	if got := detail(store.EverythingProfile); got.DefaultChannel != nil {
		t.Fatalf("kept a default to a detached destination: %+v", got.DefaultChannel)
	}
}

func TestPersonDefaultRejectsAmbiguousLegacyEmail(t *testing.T) {
	routes := []personDefaultRoute{
		{DefaultChannel: store.DefaultChannel{Address: "recipient@example.com", AccountID: "gmail:first"}},
		{DefaultChannel: store.DefaultChannel{Address: "recipient@example.com", AccountID: "gmail:second"}},
	}
	if got := selectPersonDefault(&store.DefaultChannel{Address: "recipient@example.com"}, routes); got != nil {
		t.Fatalf("selected an account by guess: %+v", got)
	}
	if got := selectPersonDefault(&routes[1].DefaultChannel, routes); got == nil || got.AccountID != "gmail:second" {
		t.Fatalf("lost the exact account: %+v", got)
	}
}

func TestExactDefaultPeerGroupsOnlyVerifiedWhatsAppAliases(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := c.ctx
	ids := make([]int64, 0, 3)
	for _, native := range []string{"16135550101", "lid-77", "lid-88"} {
		id, _, err := c.Store.EnsureIdentity(ctx, "whatsapp", native, "")
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if _, err := c.Store.DB.ExecContext(ctx, `CREATE TABLE whatsmeow_lid_map (lid TEXT PRIMARY KEY, pn TEXT NOT NULL);
		INSERT INTO whatsmeow_lid_map VALUES ('77', '16135550101')`); err != nil {
		t.Fatal(err)
	}
	personID, _, err := c.people.Merge(ctx, nil, ids)
	if err != nil {
		t.Fatal(err)
	}
	person, err := c.people.Person(ctx, personID)
	if err != nil || person == nil {
		t.Fatalf("fixture contact: %v", err)
	}
	grouped, peer, label, err := c.exactDefaultPeer(ctx, person, "whatsapp", "1", ids[:2])
	if err != nil || len(grouped) != 2 || peer != "16135550101" || label != "+16135550101" {
		t.Fatalf("verified alias join: %v %q %q %v", grouped, peer, label, err)
	}
	if got, _, _, err := c.exactDefaultPeer(ctx, person, "whatsapp", "1", ids); err != nil || len(got) != 0 {
		t.Fatalf("unverified alias was accepted into one route: %v %v", got, err)
	}
}
