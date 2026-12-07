package api

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"testing"

	"most/core/store"
)

// Steam's Add friend: the Connect row offers it for a Steam identity that isn't a friend, the core
// hands the Android transport the exact peer, and a sent request shows "Request sent" (people.md
// "Connect and add").
func TestSteamAddFriendTargetAndState(t *testing.T) {
	t.Setenv("TMPDIR", os.Getenv("TMPDIR"))
	key := base64.StdEncoding.EncodeToString(make([]byte, 32))
	c, err := New(Config{DataDir: t.TempDir(), Networks: []string{"none"}, SteamAndroid: true, SecretsKey: key})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Shutdown)
	const account = "steam/76561197960265770"
	const peer = "76561197960265771"
	call(t, c, "steam.register", map[string]any{"id": account, "account": steamCredentials{AccountName: "alice-fixture", Token: "synthetic-token"}})
	call(t, c, "steam.state", map[string]any{"id": account, "state": "CONNECTED"})
	ctx := c.ctx
	ident, _, err := c.Store.EnsureIdentity(ctx, steamNetwork, peer, "")
	if err != nil {
		t.Fatal(err)
	}
	if err = c.Store.AddIdentitySource(ctx, ident, account, store.OriginChat, "", 0); err != nil {
		t.Fatal(err)
	}
	res, _ := c.Store.DB.Exec(`INSERT INTO most_person (display_name) VALUES ('Bob Example')`)
	person, _ := res.LastInsertId()
	_, _ = c.Store.DB.Exec(`INSERT INTO most_person_identity (person_id, identity_id, source) VALUES (?, ?, 'auto')`, person, ident)

	steamOption := func() *ConnectOption {
		t.Helper()
		var out struct{ Options []ConnectOption }
		if err := json.Unmarshal(call(t, c, "person.connect_options", map[string]any{"person_id": person, "profile_id": store.EverythingProfile}), &out); err != nil {
			t.Fatal(err)
		}
		for _, o := range out.Options {
			if o.Network == steamNetwork {
				return &o
			}
		}
		return nil
	}
	o := steamOption()
	if o == nil || o.Kind != ConnectAdd || o.State != "" || o.AccountID != account {
		t.Fatalf("steam option = %+v", o)
	}
	params := map[string]any{"person_id": person, "profile_id": store.EverythingProfile, "account_id": account, "identity_id": ident}
	var target map[string]string
	if err = json.Unmarshal(call(t, c, "steam.connect_target", params), &target); err != nil || target["peer"] != peer || target["id"] != account {
		t.Fatalf("target = %v, %v", target, err)
	}
	if got := callErr(c, "person.connect", map[string]any{"person_id": person, "profile_id": store.EverythingProfile,
		"network": steamNetwork, "account_id": account, "identity_id": ident}); got == "" {
		t.Fatal("the core made a Steam request itself")
	}
	call(t, c, "steam.connect_done", map[string]any{"person_id": person, "account_id": account, "error": ""})
	if o = steamOption(); o == nil || o.State != "Request sent" {
		t.Fatalf("after the request = %+v", o)
	}
	if got := callErr(c, "steam.connect_target", params); got == "" {
		t.Fatal("a second request was allowed")
	}
	if err = c.Store.AddIdentitySource(ctx, ident, account, store.OriginDirectory, "friend", 1); err != nil {
		t.Fatal(err)
	}
	if o = steamOption(); o == nil || o.State != "Friends" {
		t.Fatalf("a friend = %+v", o)
	}
}
