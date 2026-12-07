package api

import (
	"encoding/json"
	"os"
	"testing"
	"time"

	"most/core/sources/gmail"
	"most/core/store"
)

func TestAccountSettingsAndRemoval(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TMPDIR", os.Getenv("TMPDIR"))
	t.Setenv("HOME", os.Getenv("HOME"))
	core, err := New(Config{DataDir: dir, LogLevel: "warn", Networks: []string{"whatsapp"}})
	if err != nil {
		t.Fatal(err)
	}
	defer core.Shutdown()
	ctx := core.ctx
	call := func(req string) Response {
		t.Helper()
		var resp Response
		if err := json.Unmarshal(core.Call([]byte(req)), &resp); err != nil {
			t.Fatal(err)
		}
		return resp
	}

	const id = "gmail:me@example.com"
	if err = core.Store.UpsertAccount(ctx, &store.Account{ID: id, Kind: "email", Network: gmail.Network, LoginID: "me@example.com"}); err != nil {
		t.Fatal(err)
	}
	convID, _, _ := core.Store.EnsureConversation(ctx, "contacts-conv", id, "dm")
	_, _ = core.Store.InsertItem(ctx, &store.Item{AccountID: id, ConversationID: convID, Kind: "message", NativeID: "x1", TS: time.Now().UnixMilli(), Summary: "hi"}, true)

	if resp := call(`{"method":"account.set_prefs","params":{"account_id":"` + id + `","label":" Home ","muted":true}}`); !resp.OK {
		t.Fatalf("set_prefs: %s", resp.Error)
	}
	if !core.accountMuted(ctx, id) {
		t.Error("account not muted")
	}
	resp := call(`{"method":"accounts.list"}`)
	raw, _ := json.Marshal(resp.Result)
	var views []AccountView
	_ = json.Unmarshal(raw, &views)
	views = withoutTracking(views)
	if len(views) != 1 || views[0].Prefs.Label != "Home" || !views[0].Prefs.Muted || !views[0].CanRemove || views[0].CanReconnect {
		t.Fatalf("accounts.list = %s", raw)
	}
	if resp = call(`{"method":"account.set_prefs","params":{"account_id":"` + id + `","contacts_sync":"hourly"}}`); resp.OK {
		t.Error("an unknown contacts sync mode was accepted")
	}

	if resp = call(`{"method":"account.remove","params":{"account_id":"` + id + `"}}`); !resp.OK {
		t.Fatalf("remove: %s", resp.Error)
	}
	if acc, _ := core.Store.GetAccount(ctx, id); acc != nil {
		t.Error("account still there")
	}
	if conv, _ := core.Store.GetConversation(ctx, convID); conv != nil {
		t.Error("conversation still there")
	}
	var items int
	_ = core.Store.DB.QueryRow(`SELECT COUNT(*) FROM most_item WHERE account_id = ?`, id).Scan(&items)
	if items != 0 {
		t.Errorf("%d items left", items)
	}
}

func TestNetworkFlowsRecommendAndSettings(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TMPDIR", os.Getenv("TMPDIR"))
	t.Setenv("HOME", os.Getenv("HOME"))
	core, err := New(Config{DataDir: dir, LogLevel: "warn", Networks: []string{"whatsapp"}})
	if err != nil {
		t.Fatal(err)
	}
	defer core.Shutdown()
	// The core starts its networks itself; wait for that rather than starting one a second time.
	core.startWG.Wait()
	wa := core.networkInfo("whatsapp")
	if len(wa.Flows) == 0 || !wa.Flows[0].Recommended || wa.Flows[0].ID != "qr" || wa.Flows[0].Reason == "" {
		t.Errorf("whatsapp flows = %+v", wa.Flows)
	}
	gm := core.gmailNetworkInfo()
	for _, f := range gm.Flows {
		if f.Recommended != (f.ID == "app_password") {
			t.Errorf("without a Google client, only the app password is recommended: %+v", gm.Flows)
		}
	}

	var resp Response
	_ = json.Unmarshal(core.Call([]byte(`{"method":"network.set_settings","params":{"slack_unmute_channels":true,"linkedin_sync_conversations":40}}`)), &resp)
	if !resp.OK {
		t.Fatalf("set_settings: %s", resp.Error)
	}
	data, _ := os.ReadFile(dir + "/settings.json")
	var s map[string]any
	_ = json.Unmarshal(data, &s)
	if s["slack"].(map[string]any)["unmute_channels"] != true || s["linkedin"].(map[string]any)["sync_conversations"] != float64(40) {
		t.Errorf("settings.json = %s", data)
	}
}

// TestGoogleOAuthLeftoversRemoved: what the removed Google sign-in and Google Contacts stored is
// cleared at startup, locally (contacts.md).
func TestGoogleOAuthLeftoversRemoved(t *testing.T) {
	t.Setenv("TMPDIR", os.Getenv("TMPDIR"))
	t.Setenv("HOME", os.Getenv("HOME"))
	core, err := New(Config{DataDir: t.TempDir(), LogLevel: "warn", Networks: []string{"none"}})
	if err != nil {
		t.Fatal(err)
	}
	defer core.Shutdown()
	ctx := core.ctx
	const acc = "gcontacts:me@example.com"
	_ = core.Store.UpsertAccount(ctx, &store.Account{ID: acc, Kind: "contacts", Network: "gcontacts", LoginID: "me@example.com"})
	card, _, _ := core.Store.EnsureIdentity(ctx, "gcontacts", acc+"/people/c1", "")
	_ = core.Store.AddIdentityKey(ctx, card, "email", "nadja@example.com")
	_ = core.Store.SetSourceState(ctx, acc, "sync_token", "s1")
	_ = core.secrets.Put("google/oauth_client", `{"client_id":"x"}`)
	_ = core.secrets.Put("google/me@example.com/refresh_token", "rt")
	_ = core.Store.SetMeta(ctx, "migrated:google_oauth_removed_v1", "")
	core.removeGoogleOAuth()
	if a, _ := core.Store.GetAccount(ctx, acc); a != nil {
		t.Fatal("the Google Contacts account stayed")
	}
	if cards, _ := core.Store.IdentitiesWithPrefix(ctx, "gcontacts", acc+"/"); len(cards) != 0 {
		t.Fatal("contact cards stayed")
	}
	for _, k := range []string{"google/oauth_client", "google/me@example.com/refresh_token"} {
		if _, err := core.secrets.Get(k); err == nil {
			t.Fatalf("secret %s stayed", k)
		}
	}
}
