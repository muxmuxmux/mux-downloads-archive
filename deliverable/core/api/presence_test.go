package api

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"

	"most/core/networks"
	"most/core/store"
)

func presencePerson(t *testing.T, c *Core, name, network, native string) int64 {
	t.Helper()
	ident, _, err := c.Store.EnsureIdentity(context.Background(), network, native, "")
	if err != nil {
		t.Fatal(err)
	}
	res, err := c.Store.DB.Exec(`INSERT INTO most_person (display_name) VALUES (?)`, name)
	if err != nil {
		t.Fatal(err)
	}
	pid, _ := res.LastInsertId()
	if _, err = c.Store.DB.Exec(`INSERT INTO most_person_identity (person_id, identity_id, source) VALUES (?, ?, 'auto')`, pid, ident); err != nil {
		t.Fatal(err)
	}
	return pid
}

// TestPresenceOnlineListsOnlyOnlinePeople covers chat-networks.md "Contact presence": only
// online counts, on every network, within the active profile's accounts.
func TestPresenceOnlineListsOnlyOnlinePeople(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := context.Background()
	for _, acc := range []*store.Account{
		{ID: "discord:d", Kind: "chat", Network: "discord"},
		{ID: "messenger:m", Kind: "chat", Network: "messenger"},
	} {
		if err := c.Store.UpsertAccount(ctx, acc); err != nil {
			t.Fatal(err)
		}
	}
	alice := presencePerson(t, c, "Alice", "discord", "22")
	presencePerson(t, c, "Carol", "discord", "23")
	presencePerson(t, c, "Erin", "discord", "24")
	bob := presencePerson(t, c, "Bob", "messenger", "1001")
	presencePerson(t, c, "Dan", "messenger", "1002")
	now := c.now()
	for native, presence := range map[string]string{"22": "Online", "23": "Idle", "24": "Do not disturb"} {
		body, _ := json.Marshal(map[string]any{"presence": presence, "custom": "Busy day"})
		if _, err := c.Store.RecordProfileAbout(ctx, "discord:d", "discord", []string{native}, string(body), now.UnixMilli(), 0); err != nil {
			t.Fatal(err)
		}
	}
	login := &bridgev2.UserLogin{UserLogin: &database.UserLogin{ID: "m"}}
	c.onContactPresence(networks.ContactPresenceEvent{Network: "messenger", Login: login, Contacts: []networks.ContactPresence{
		{NativeID: "1001", Online: true, Expires: now.Add(time.Minute)},
		{NativeID: "1002", Online: false},
		{NativeID: "9999", Online: true, Expires: now.Add(time.Minute)},
	}})
	read := func(profile string) []onlineContact {
		t.Helper()
		var out []onlineContact
		if err := json.Unmarshal(call(t, c, "presence.online", map[string]any{"profile_id": profile}), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	got := read("")
	if len(got) != 2 || got[0].PersonID != alice || got[0].Networks[0] != "discord" ||
		got[1].PersonID != bob || got[1].Networks[0] != "messenger" {
		t.Fatalf("online = %+v", got)
	}

	var profile store.Profile
	if err := json.Unmarshal(call(t, c, "profiles.create", map[string]any{"name": "Work"}), &profile); err != nil {
		t.Fatal(err)
	}
	if got := read(profile.ID); len(got) != 0 {
		t.Fatalf("presence leaked into a profile without the accounts: %+v", got)
	}

	// A newer row turning Bob inactive, a reset, and an expired row all remove him.
	c.onContactPresence(networks.ContactPresenceEvent{Network: "messenger", Login: login, Contacts: []networks.ContactPresence{{NativeID: "1001"}}})
	if got := read(""); len(got) != 1 || got[0].PersonID != alice {
		t.Fatalf("inactive row kept Bob online: %+v", got)
	}
	c.onContactPresence(networks.ContactPresenceEvent{Network: "messenger", Login: login, Contacts: []networks.ContactPresence{
		{NativeID: "1001", Online: true, Expires: now.Add(time.Minute)}}})
	c.onContactPresence(networks.ContactPresenceEvent{Network: "messenger", Login: login, Reset: true})
	if got := read(""); len(got) != 1 {
		t.Fatalf("reset kept Messenger presence: %+v", got)
	}
	c.onContactPresence(networks.ContactPresenceEvent{Network: "messenger", Login: login, Contacts: []networks.ContactPresence{
		{NativeID: "1001", Online: true, Expires: now.Add(-time.Second)}}})
	if got := read(""); len(got) != 1 {
		t.Fatalf("expired row counted as online: %+v", got)
	}
}

func TestSteamOnlineIsPlainOnlineOnly(t *testing.T) {
	for _, tc := range []struct {
		p    steamPersona
		want bool
	}{
		{steamPersona{status: "Online"}, true},
		{steamPersona{status: "Online", inGame: true}, false},
		{steamPersona{status: "Away"}, false},
		{steamPersona{status: "Busy"}, false},
		{steamPersona{status: "Offline"}, false},
		{steamPersona{status: "Looking to play"}, false},
	} {
		if got := steamOnline(tc.p); got != tc.want {
			t.Fatalf("steamOnline(%+v) = %v", tc.p, got)
		}
	}
}
