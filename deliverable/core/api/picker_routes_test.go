package api

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"

	"most/core/localmx"
	"most/core/networks"
	"most/core/people"
	"most/core/sources/gmail"
	"most/core/store"
)

func TestGoogleChatGroupUsesAdvertisedSpace(t *testing.T) {
	spec, err := networks.Get("googlechat")
	if err != nil {
		t.Fatal(err)
	}
	connector, err := spec.New(&networks.Settings{})
	if err != nil {
		t.Fatal(err)
	}
	kind := providerGroupType(spec.ID)
	actual, ok := connector.GetCapabilities().Provisioning.GroupCreation[kind]
	if !ok || kind != "space" || !actual.Name.Required || !actual.Participants.Allowed {
		t.Fatalf("Google Chat group route does not match its named space capability: %q, %+v", kind, actual)
	}
	var valid bridgev2.IdentifierValidatingNetwork = connector.(bridgev2.IdentifierValidatingNetwork)
	if valid.ValidateUserID("TWORKSPACE-UUSER") || !valid.ValidateUserID("100000000001") {
		t.Fatal("Slack workspace ID admitted as a Google Chat participant")
	}
}

func TestGroupAndBlastKeepGoogleChatAndSlackRouteLabelsSeparate(t *testing.T) {
	c, _ := newBareCore(t)
	fixture := func(name, googleID, slackID string) int64 {
		t.Helper()
		res, err := c.Store.DB.ExecContext(c.ctx, `INSERT INTO most_person (display_name) VALUES (?)`, name)
		if err != nil {
			t.Fatal(err)
		}
		id, _ := res.LastInsertId()
		for network, native := range map[string]string{"googlechat": googleID, "slack": slackID} {
			identity, _, err := c.Store.EnsureIdentity(c.ctx, network, native, "")
			if err != nil {
				t.Fatal(err)
			}
			if _, err = c.Store.DB.ExecContext(c.ctx, `INSERT INTO most_person_identity (person_id, identity_id, source)
				VALUES (?, ?, 'manual')`, id, identity); err != nil {
				t.Fatal(err)
			}
			login := "1000"
			if network == "slack" {
				login = "TEXAMPLE-UME"
			}
			account := localmx.AccountID(network, networkid.UserLoginID(login))
			if err = c.Store.UpsertAccount(c.ctx, &store.Account{ID: account, Network: network, Kind: "chat", RemoteName: "Example Slack workspace"}); err != nil {
				t.Fatal(err)
			}
			room := localmx.RoomIDFor(network, networkid.PortalKey{ID: networkid.PortalID(native), Receiver: networkid.UserLoginID(login)})
			conv, _, err := c.Store.EnsureConversation(c.ctx, room.String(), account, "dm")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := c.Store.DB.ExecContext(c.ctx, `UPDATE most_conversation SET thread_kind = 'person', thread_person_id = ? WHERE id = ?`, id, conv); err != nil {
				t.Fatal(err)
			}
			if err = c.Store.AddConversationIdentity(c.ctx, conv, identity); err != nil {
				t.Fatal(err)
			}
		}
		return id
	}
	alice := fixture("Issue tracker", "100000000001", "texample-ualice")
	bob := fixture("Bob Example", "100000000002", "texample-ubob")
	group, err := c.groupSelectionMembers(groupSelection{PersonIDs: []int64{alice, bob}})
	if err != nil {
		t.Fatal(err)
	}
	spec, _ := networks.Get("googlechat")
	connector, err := spec.New(&networks.Settings{})
	if err != nil {
		t.Fatal(err)
	}
	kind := providerGroupType(spec.ID)
	typeSpec := connector.GetCapabilities().Provisioning.GroupCreation[kind]
	validator := connector.(bridgev2.IdentifierValidatingNetwork)
	google := groupCandidate(group, &NetworkChatCaps{
		Network: spec.ID, GroupType: kind, DisplayName: spec.DisplayName,
		GroupNameAllowed: typeSpec.Name.Allowed, GroupNameRequired: typeSpec.Name.Required,
	}, "googlechat:1000", true, func(identity *people.IdentityInfo) bool {
		return validator.ValidateUserID(networkid.UserID(identity.NativeID))
	})
	if !google.Available || google.GroupType != "space" || google.DisplayName != "Google Chat" || len(google.IdentityIDs) != 2 {
		t.Fatalf("a common Google Chat space was not offered: %+v", google)
	}
	result, err := c.blastCandidates(blastCandidateParams{ThreadIDs: []string{store.PersonThreadID(alice)}})
	if err != nil {
		t.Fatal(err)
	}
	row := result["recipients"].([]*broadcastPreviewRecipient)[0]
	if !row.Eligible || len(row.Channels) != 1 || row.Channels[0].Network != "slack" ||
		row.Channels[0].AccountID != "slack:TEXAMPLE-UME" || row.Channels[0].AccountLabel != "Example Slack workspace" ||
		len(row.UnavailableChannels) != 1 || row.UnavailableChannels[0].Network != "googlechat" {
		t.Fatalf("Blast presented routes of a different account or network: %+v", row)
	}
}

func TestBlastPickerAllowsVerifiedEmptyDMAndShowsRefusedNetwork(t *testing.T) {
	c, _ := newBareCore(t)
	person := broadcastPerson(t, c, "Alice Example", "alice", false)
	convs, _, err := c.Store.PersonConversations(c.ctx, person)
	if err != nil || len(convs) != 1 {
		t.Fatalf("fixture DM: %v", err)
	}
	good := convs[0].ID
	if _, err = c.Store.DB.ExecContext(c.ctx, `UPDATE most_conversation SET native_id = ? WHERE id = ?`,
		string(localmx.RoomIDFor("whatsapp", networkid.PortalKey{ID: "alice", Receiver: "1"})), good); err != nil {
		t.Fatal(err)
	}
	if err = c.Store.UpsertAccount(c.ctx, &store.Account{ID: "googlechat:1", Network: "googlechat", Kind: "chat"}); err != nil {
		t.Fatal(err)
	}
	google, _, err := c.Store.EnsureConversation(c.ctx, "!google-fixture:most.local", "googlechat:1", "dm")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = c.Store.DB.ExecContext(c.ctx, `UPDATE most_conversation SET thread_kind = 'person', thread_person_id = ? WHERE id = ?`, person, google); err != nil {
		t.Fatal(err)
	}
	thread := store.PersonThreadID(person)
	var got broadcastPreview
	if err = json.Unmarshal(call(t, c, "blast.candidates", map[string]any{"thread_ids": []string{thread}}), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Recipients) != 1 || !got.Recipients[0].Eligible || got.Recipients[0].ConversationID != good ||
		got.Recipients[0].Network != "whatsapp" || !slices.ContainsFunc(got.Recipients[0].UnavailableChannels,
		func(ch unavailableBroadcastChannel) bool { return ch.Network == "googlechat" && ch.Reason != "" }) {
		t.Fatalf("routes should preserve exact network and use a verified empty DM: %+v", got.Recipients)
	}
}

func TestBlastAddressPreviewIsReadOnlyAndRechecksExactAddress(t *testing.T) {
	c, _ := newBareCore(t)
	c.deviceState(deviceParams{Network: "none"})
	const accountID, own, destination = "gmail:fixture", "owner@example.com", "alice@example.com"
	if err := c.Store.UpsertAccount(c.ctx, &store.Account{
		ID: accountID, Network: "gmail", Kind: "email", LoginID: own, State: "CONNECTED",
	}); err != nil {
		t.Fatal(err)
	}
	provider := gmail.GmailProvider
	provider.SyncsDrafts = false
	c.mu.Lock()
	c.gmail[accountID] = &gmailHandle{acc: gmail.New(gmail.Options{
		AccountID: accountID, Address: own, Provider: provider, Store: c.Store, SMTPAddr: "127.0.0.1:1",
	})}
	c.mu.Unlock()
	person := broadcastPerson(t, c, "Alice Example", "ales", false)
	ident, _, err := c.Store.EnsureIdentity(c.ctx, "linkedin", "fixture-alice", "")
	if err != nil {
		t.Fatal(err)
	}
	if err = c.Store.AddIdentityKey(c.ctx, ident, "email", destination); err != nil {
		t.Fatal(err)
	}
	if _, err = c.Store.DB.ExecContext(c.ctx, `INSERT INTO most_person_identity (person_id, identity_id, source)
		VALUES (?, ?, 'manual')`, person, ident); err != nil {
		t.Fatal(err)
	}
	thread := store.PersonThreadID(person)
	var options broadcastPreview
	if err = json.Unmarshal(call(t, c, "blast.candidates", blastCandidateParams{ThreadIDs: []string{thread}}), &options); err != nil {
		t.Fatal(err)
	}
	if len(options.Recipients) != 1 {
		t.Fatal("no candidate")
	}
	route := options.Recipients[0]
	if !route.Eligible || route.RouteID == "" || route.Address != destination || route.AccountID != accountID || route.ConversationID != 0 {
		t.Fatalf("unexpected deferred Gmail route: %+v", route)
	}
	var saved blastGroup
	if err = json.Unmarshal(call(t, c, "blast.save", map[string]any{
		"name": "Reading", "members": []map[string]any{{"thread_id": thread, "route_id": route.RouteID}},
	}), &saved); err != nil {
		t.Fatal(err)
	}
	if len(saved.Members) != 1 || saved.Members[0].PreferredRouteID != route.RouteID {
		t.Fatalf("route not preserved: %+v", saved.Members)
	}
	var preview blastPreview
	if err = json.Unmarshal(call(t, c, "blast.preview", blastPreviewParams{ID: saved.ID, Body: "Hello"}), &preview); err != nil {
		t.Fatal(err)
	}
	if preview.ReviewID == "" {
		t.Fatal("could not review")
	}
	var convs, dispatches int
	if err = c.Store.DB.QueryRowContext(c.ctx, `SELECT
		(SELECT COUNT(*) FROM most_conversation WHERE account_id = ?),
		(SELECT COUNT(*) FROM most_blast)`, accountID).Scan(&convs, &dispatches); err != nil || convs != 0 || dispatches != 0 {
		t.Fatalf("save/preview opened chat or queued send: %d, %d, %v", convs, dispatches, err)
	}
	if err = c.Store.RemoveIdentityKey(c.ctx, ident, "email", destination); err != nil {
		t.Fatal(err)
	}
	action := blastActionParams{ID: saved.ID, ReviewID: preview.ReviewID}
	if err := callErr(c, "blast.send", action); !strings.Contains(err, "review the Blast again") {
		t.Fatalf("removed address accepted: %q", err)
	}
	if err = c.Store.AddIdentityKey(c.ctx, ident, "email", destination); err != nil {
		t.Fatal(err)
	}
	if _, err = c.Store.SetAccountState(c.ctx, accountID, "DISCONNECTED", "", "", ""); err != nil {
		t.Fatal(err)
	}
	var confirmed store.Broadcast
	if err = json.Unmarshal(call(t, c, "blast.send", action), &confirmed); err != nil {
		t.Fatal(err)
	}
	if len(confirmed.Recipients) != 1 || confirmed.Recipients[0].ConversationID != 0 {
		t.Fatalf("confirmed offline lane should defer conversation creation: %+v", confirmed.Recipients)
	}
	if err = json.Unmarshal(call(t, c, "blast.send", action), &confirmed); err != nil || confirmed.Total != 1 {
		t.Fatalf("replayed review: %+v, %v", confirmed, err)
	}
}

func TestTypedPhoneRecipientStaysLocalAndScoped(t *testing.T) {
	c, _ := newBareCore(t)
	work, err := c.Store.CreateProfile(c.ctx, "Work", "", "")
	if err != nil {
		t.Fatal(err)
	}
	home, err := c.Store.CreateProfile(c.ctx, "Personal", "", "")
	if err != nil {
		t.Fatal(err)
	}
	const phone = "+16135550112"
	existing := broadcastPerson(t, c, "Alice Example", "alice", false)
	who, err := c.people.Person(c.ctx, existing)
	if err != nil {
		t.Fatal(err)
	}
	if err = c.Store.AddIdentityKey(c.ctx, who.Identities[0].ID, "phone", phone); err != nil {
		t.Fatal(err)
	}
	add := func(input, profile string) people.PersonSummary {
		t.Helper()
		var out people.PersonSummary
		if err := json.Unmarshal(call(t, c, "chat.add_phone_recipient", map[string]string{
			"phone": input, "profile_id": profile,
		}), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	a, b := add(phone, work.ID), add("+1 (613) 555-0112", work.ID)
	if a.ID == 0 || a.ID == existing || a.ID != b.ID || a.DisplayName != phone {
		t.Fatalf("typed number did not reuse a scoped literal without merging: %+v, %+v", a, b)
	}
	other := add(phone, home.ID)
	if other.ID == a.ID {
		t.Fatal("reused a local recipient in another profile")
	}
	second := add("+16135550116", work.ID)
	participants, missing, err := c.groupPhoneParticipants([]*people.PersonSummary{&a, &second}, work.ID)
	if err != nil || missing != 0 || !slices.Equal(participants, []string{phone, "+16135550116"}) {
		t.Fatalf("Google Messages group did not preserve the exact contact numbers: %v, %d, %v", participants, missing, err)
	}
	_, missing, err = c.groupPhoneParticipants([]*people.PersonSummary{&a, &second}, home.ID)
	if err != nil || missing != 2 {
		t.Fatalf("phone routes escaped their original scope: %d, %v", missing, err)
	}
	result, err := c.blastCandidates(blastCandidateParams{ProfileID: home.ID, ThreadIDs: []string{store.PersonThreadID(a.ID)}})
	if err != nil {
		t.Fatal(err)
	}
	row := result["recipients"].([]*broadcastPreviewRecipient)[0]
	if row.Name != "Unavailable recipient" || row.Eligible || len(row.Channels) != 0 {
		t.Fatalf("another profile's explicit number escaped its scope: %+v", row)
	}
	var count int
	if err = c.Store.DB.QueryRowContext(c.ctx, `SELECT COUNT(*) FROM most_conversation`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("typed add created a provider conversation: %d, %v", count, err)
	}
}
