package api

import (
	"encoding/json"
	"testing"
	"time"

	"most/core/sources/devicecontacts"
	"most/core/sources/gphotos"
	"most/core/store"
)

func TestAccountAttention(t *testing.T) {
	t0 := time.Date(2026, 11, 25, 9, 0, 0, 0, time.UTC)
	chat := func(state string) *store.Account {
		return &store.Account{ID: "whatsapp:1", Network: "whatsapp", BridgeID: "whatsapp", LoginID: "1", State: state}
	}
	at := func(a *store.Account, held time.Duration, signIn bool) *Attention {
		return accountAttention(a, attentionInput{Since: t0, Now: t0.Add(held), GPhotosSignIn: signIn, CanReconnect: true})
	}
	for state, fix := range map[string]string{"BAD_CREDENTIALS": "relogin", "LOGGED_OUT": "relogin", "UNKNOWN_ERROR": "reconnect",
		"CONTACTS_OFF": "contacts", "ACCESS_OFF": ""} {
		got := at(chat(state), 0, false)
		if got == nil || got.Fix != fix {
			t.Errorf("%s: got %+v, want fix %q", state, got, fix)
		}
	}
	for _, state := range []string{"CONNECTED", "BACKFILLING", "PAUSED", "OFF", "", "STARTING"} {
		if got := at(chat(state), 24*time.Hour, false); got != nil {
			t.Errorf("%s needs no attention, got %+v", state, got)
		}
	}
	for _, state := range []string{"CONNECTING", "TRANSIENT_DISCONNECT", "BRIDGE_UNREACHABLE"} {
		if got := at(chat(state), StuckAfter, false); got != nil {
			t.Errorf("%s for 30 min is not stuck yet, got %+v", state, got)
		}
		if got := at(chat(state), 2*time.Hour, false); got == nil || got.Reason != "stuck" || got.Text != "Not connected for 2 h" {
			t.Errorf("%s for 2 h: got %+v", state, got)
		}
	}
	limited := chat("TRANSIENT_DISCONNECT")
	limited.StateMessage = "Rate limited until 14:00"
	if got := at(limited, 2*time.Hour, false); got != nil {
		t.Errorf("a rate limit ends by itself, got %+v", got)
	}
	// A bridge installed with no login is the network's state, not an account the user added.
	for _, net := range []string{"googlechat", "irc", "line", "xmpp"} {
		bare := &store.Account{ID: net + ":", Network: net, BridgeID: net, State: "UNCONFIGURED"}
		if got := at(bare, 24*time.Hour, false); got != nil {
			t.Errorf("%s with no login: got %+v", net, got)
		}
		bare.State = "UNKNOWN_ERROR"
		if got := at(bare, 0, false); got != nil {
			t.Errorf("%s with no login in error: got %+v", net, got)
		}
	}
	photos := &store.Account{ID: gphotos.AccountID, Network: gphotos.Network, LoginID: "takeout", State: "CONNECTED"}
	if got := at(photos, 0, true); got == nil || got.Fix != "gphotos_sign_in" || got.Text != "Sign in to continue the export" {
		t.Errorf("Google Photos waiting for a sign-in: got %+v", got)
	}
	if got := at(photos, 0, false); got != nil {
		t.Errorf("Google Photos with nothing waiting: got %+v", got)
	}
}

func TestProviderImportIssuesStayOutOfAccountAttention(t *testing.T) {
	c, events := newBareCore(t)
	owners := []*store.Account{
		{ID: "instagram:fixture", Network: "instagram", Kind: "chat", LoginID: "fixture", State: "CONNECTED"},
		{ID: "linkedin:fixture", Network: "linkedin", Kind: "chat", LoginID: "fixture", State: "CONNECTED"},
		{ID: "messenger:fixture", Network: "messenger", Kind: "chat", LoginID: "fixture", State: "LOGGED_OUT"},
	}
	for _, owner := range owners {
		if err := c.Store.UpsertAccount(c.ctx, owner); err != nil {
			t.Fatal(err)
		}
	}

	setState := func(owner *store.Account, state store.FileExportState, detail, key string) {
		t.Helper()
		call(t, c, "directory.set_export_state", map[string]any{
			"account_id": owner.ID, "state": state, "detail": detail, "archive_key": key,
		})
	}
	setState(owners[0], store.FileExportError, "instagram_archive_html", "")
	setState(owners[1], store.FileExportSignIn, "", "")
	call(t, c, "directory.set_export_folder_issue", map[string]any{"account_id": owners[1].ID, "issue": store.FileExportFolderAccess})
	call(t, c, "directory.accept_export", map[string]any{"account_id": owners[2].ID})
	setState(owners[2], store.FileExportReauthRequired, "checkpoint", "1234567890abcdef1234567890abcdef1234567890abcdef1234567890abcdef")

	checkAccount := func(view AccountView) {
		t.Helper()
		switch view.ID {
		case owners[0].ID, owners[1].ID:
			if view.State != "CONNECTED" || view.Attention != nil {
				t.Errorf("%s: connected account reports %s / %+v", view.ID, view.State, view.Attention)
			}
		case owners[2].ID:
			if view.State != "LOGGED_OUT" || view.Attention == nil || view.Attention.Fix != "relogin" {
				t.Errorf("%s: account lost connection recovery: %s / %+v", view.ID, view.State, view.Attention)
			}
		}
	}
	var listed []AccountView
	if err := json.Unmarshal(call(t, c, "accounts.list", nil), &listed); err != nil {
		t.Fatal(err)
	}
	seen := make(map[string]bool)
	for _, view := range listed {
		checkAccount(view)
		seen[view.ID] = true
	}
	for _, owner := range owners {
		if !seen[owner.ID] {
			t.Errorf("accounts.list is missing %s", owner.ID)
		}
	}

	published := make(map[string]bool)
	for _, event := range events() {
		if event["type"] != "account.changed" {
			continue
		}
		data, err := json.Marshal(event["account"])
		if err != nil {
			t.Fatal(err)
		}
		var view AccountView
		if err := json.Unmarshal(data, &view); err != nil {
			t.Fatal(err)
		}
		checkAccount(view)
		published[view.ID] = true
	}
	for i, want := range []store.FileImportStatus{
		{ExportIssue: store.FileExportError, ExportDetail: "instagram_archive_html"},
		{ExportIssue: store.FileExportSignIn, FolderIssue: store.FileExportFolderAccess},
		{ExportIssue: store.FileExportReauthRequired, ExportDetail: "checkpoint"},
	} {
		owner := owners[i]
		if !published[owner.ID] {
			t.Errorf("account.changed is missing %s", owner.ID)
		}
		var got store.FileImportStatus
		if err := json.Unmarshal(call(t, c, "directory.import_status", map[string]any{"account_id": owner.ID}), &got); err != nil {
			t.Fatal(err)
		}
		if got.ExportIssue != want.ExportIssue || got.ExportDetail != want.ExportDetail || got.FolderIssue != want.FolderIssue {
			t.Errorf("%s: import status %+v; want issue %q, detail %q, folder issue %q",
				owner.ID, got, want.ExportIssue, want.ExportDetail, want.FolderIssue)
		}
	}
}

func TestPhoneContactsSyncRecovery(t *testing.T) {
	c, events := newBareCore(t)
	const network = "androidcontacts"
	accountID := devicecontacts.AccountID(network)
	check := func(state string, attention *Attention) {
		t.Helper()
		var views []AccountView
		if err := json.Unmarshal(call(t, c, "accounts.list", nil), &views); err != nil {
			t.Fatal(err)
		}
		assert := func(source string, account AccountView) {
			t.Helper()
			if account.State != state || (account.Attention == nil) != (attention == nil) ||
				(attention != nil && *account.Attention != *attention) {
				t.Errorf("%s: state %q, attention %+v; want %q, %+v", source, account.State, account.Attention, state, attention)
			}
		}
		found := false
		for _, a := range views {
			if a.ID == accountID {
				assert("accounts.list", a)
				found = true
			}
		}
		if !found {
			t.Fatalf("accounts.list is missing %s", accountID)
		}
		published := events()
		for i := len(published) - 1; i >= 0; i-- {
			evt := published[i]
			account, ok := evt["account"].(map[string]any)
			if evt["type"] != "account.changed" || !ok || account["id"] != accountID {
				continue
			}
			data, _ := json.Marshal(account)
			var view AccountView
			if err := json.Unmarshal(data, &view); err != nil {
				t.Fatal(err)
			}
			assert("account.changed", view)
			return
		}
		t.Fatalf("no account.changed for %s", accountID)
	}

	call(t, c, "contacts.device_state", map[string]any{"network": network, "state": "off"})
	check(devicecontacts.StateAccessOff, &Attention{Reason: "contacts_off", Text: "Contacts access off", Fix: "contacts"})
	call(t, c, "contacts.device_state", map[string]any{"network": network, "state": "error", "message": "Couldn't read the Android address book"})
	check(devicecontacts.StateError, &Attention{Reason: "contacts_sync_error", Text: "Contact sync failed", Fix: "contacts_sync"})
	call(t, c, "contacts.device_sync", map[string]any{"network": network, "region": "CA", "contacts": []devicecontacts.Contact{{Key: "fixture", Name: "Fixture Contact"}}})
	check(devicecontacts.StateSynced, nil)
}

func TestStateWatchRestartsOnChange(t *testing.T) {
	var w stateWatch
	t0 := time.Date(2026, 11, 25, 9, 0, 0, 0, time.UTC)
	if got := w.since("a", "CONNECTING", t0); !got.Equal(t0) {
		t.Fatalf("first sight: %v", got)
	}
	if got := w.since("a", "CONNECTING", t0.Add(time.Hour)); !got.Equal(t0) {
		t.Errorf("same state keeps its time: %v", got)
	}
	if got := w.since("a", "TRANSIENT_DISCONNECT", t0.Add(2*time.Hour)); !got.Equal(t0.Add(2 * time.Hour)) {
		t.Errorf("a new state starts now: %v", got)
	}
}
