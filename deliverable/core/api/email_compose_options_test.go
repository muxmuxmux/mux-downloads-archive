package api

import (
	"encoding/json"
	"testing"

	"most/core/sources"
	"most/core/sources/gmail"
	"most/core/store"
)

func TestTypedEmailComposeValidatesOneBareAddress(t *testing.T) {
	for _, invalid := range []string{"", "alice@", "@example.com", "alice..work@example.com", "Alice <alice@example.com>",
		"alice@example.com, bob@example.com", "alice@example.com;bob@example.com", "alice@example.com\nbob@example.com",
		"alice@example.com (Alice)", "mailto:alice@example.com"} {
		if got := composeAddress(invalid); got != "" {
			t.Errorf("composeAddress(%q) = %q", invalid, got)
		}
	}
	if got := composeAddress("  Alice+News@Example.com  "); got != "Alice+News@Example.com" {
		t.Errorf("exact address = %q", got)
	}
}

func TestTypedEmailComposeUsesExactLocalContactsAndEligibleSendingAccounts(t *testing.T) {
	c, _ := newBareCore(t)
	c.deviceState(deviceParams{Network: "none"})
	ctx := c.ctx
	const home = "gmail:home"
	const work = "outlook:work"
	for _, row := range []struct {
		id, state string
		provider  gmail.Provider
		native    bool
	}{
		{home, sources.StateConnected, gmail.GmailProvider, true},
		{work, sources.StateBackfilling, gmail.OutlookProvider, true},
		{"gmail:unstarted", sources.StateConnected, gmail.GmailProvider, false},
		{"outlook:disconnected", sources.StateNeedsReauth, gmail.OutlookProvider, true},
		{"imap:read-only", sources.StateConnected, gmail.IMAPProvider, true},
	} {
		address := row.id[len(row.provider.Network)+1:] + "@example.com"
		if err := c.Store.UpsertAccount(ctx, &store.Account{
			ID: row.id, Kind: "email", Network: row.provider.Network, LoginID: address, State: row.state,
		}); err != nil {
			t.Fatal(err)
		}
		if row.native {
			provider := row.provider
			provider.SyncsDrafts = false
			c.mu.Lock()
			c.gmail[row.id] = &gmailHandle{acc: gmail.New(gmail.Options{
				AccountID: row.id, Address: address, Provider: provider, Store: c.Store,
				IMAPAddr: "127.0.0.1:1", SMTPAddr: "127.0.0.1:1", POP3Addr: "127.0.0.1:1",
			})}
			c.mu.Unlock()
		}
	}
	profile, err := c.Store.CreateProfile(ctx, "Work", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err = c.Store.SetAccountMember(ctx, profile.ID, work, true); err != nil {
		t.Fatal(err)
	}
	alice, _ := netPerson(t, c, "signal", "Alice", "example-alice", "Hello")
	addEmailToPerson := func(personID int64, network, email string) int64 {
		t.Helper()
		id, _, err := c.Store.EnsureIdentity(ctx, network, email, "")
		if err != nil {
			t.Fatal(err)
		}
		if err := c.Store.AddIdentityKey(ctx, id, "email", email); err != nil {
			t.Fatal(err)
		}
		if _, err := c.Store.DB.ExecContext(ctx, `INSERT INTO most_person_identity (person_id, identity_id, source)
			VALUES (?, ?, 'manual')`, personID, id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	aliceAddress := "alice+news@example.com"
	aliceIdentity := addEmailToPerson(alice, "outlook", aliceAddress)

	options := func(address, profileID string) emailComposeOption {
		t.Helper()
		var out emailComposeOption
		if err := json.Unmarshal(call(t, c, "email.compose_options", map[string]string{
			"address": address, "profile_id": profileID,
		}), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	global := options(" Alice+News@Example.com ", store.GlobalProfile)
	if global.Address != "Alice+News@Example.com" || global.ContactName != "Alice" ||
		len(global.Accounts) != 1 || global.DefaultAccountID != home {
		t.Fatalf("global options = %+v", global)
	}
	scoped := options(aliceAddress, profile.ID)
	if scoped.ContactName != "" || len(scoped.Accounts) != 1 || scoped.DefaultAccountID != work {
		t.Fatalf("work options = %+v", scoped)
	}
	unknown := options("new@example.com", store.EverythingProfile)
	if unknown.Address != "new@example.com" || unknown.ContactName != "" ||
		len(unknown.Accounts) != 2 || unknown.DefaultAccountID != home {
		t.Fatalf("new recipient options = %+v", unknown)
	}
	if got := string(call(t, c, "email.compose_options", map[string]string{"address": "alice@"})); got != "null" {
		t.Fatalf("invalid address returned %s", got)
	}
	if got := options(aliceAddress, "missing-profile"); len(got.Accounts) != 0 || got.DefaultAccountID != "" {
		t.Fatalf("missing profile offered an account: %+v", got)
	}

	conv, _, err := c.Store.EnsureConversation(ctx, "mail-fixture", work, "email_thread")
	if err != nil {
		t.Fatal(err)
	}
	item := &store.Item{AccountID: work, ConversationID: conv, Kind: "email", NativeID: "item-fixture", TS: 1, FromMe: true}
	if _, err := c.Store.InsertItem(ctx, item, false); err != nil {
		t.Fatal(err)
	}
	if err := c.Store.AddItemIdentity(ctx, item.ID, aliceIdentity, "to"); err != nil {
		t.Fatal(err)
	}
	if got := options(aliceAddress, store.EverythingProfile); got.DefaultAccountID != work || got.ContactName != "Alice" {
		t.Fatalf("last account used options = %+v", got)
	}
	if got := options(aliceAddress, store.GlobalProfile); got.DefaultAccountID != home {
		t.Fatalf("recent sender from another profile selected: %+v", got)
	}
	bob, _ := netPerson(t, c, "telegram", "Bob", "example-bob", "Hello")
	addEmailToPerson(bob, "gmail", aliceAddress)
	if got := options(aliceAddress, store.EverythingProfile); got.ContactName != "" {
		t.Fatalf("ambiguous address offered one contact: %+v", got)
	}

	for _, method := range []string{"email.compose", "email.draft.set"} {
		params, err := json.Marshal(map[string]any{
			"profile_id": profile.ID, "account_id": home,
			"to": []string{aliceAddress}, "subject": "Example", "body": "Hello",
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, handled, err := c.handleEmail(method, params); !handled || err == nil ||
			err.Error() != "the selected email account is no longer available in this profile" {
			t.Fatalf("%s did not reject the ineligible account before any write: %v", method, err)
		}
	}
	if drafts, err := c.standaloneDrafts(home); err != nil || len(drafts) != 0 {
		t.Fatalf("read-only lookup or rejected operation created a draft: %d %v", len(drafts), err)
	}
	if err := c.putStandalone(&StandaloneDraft{ID: "example-draft", AccountID: home, Subject: "Example"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.handleEmail("email.draft.set", json.RawMessage(`{
		"id":"example-draft", "account_id":"outlook:work", "profile_id":"everything", "subject":"Example"
	}`)); err == nil || err.Error() != "the draft belongs to another email account" {
		t.Fatalf("saving into another account using an existing draft id: %v", err)
	}

	if err := c.putStandalone(&StandaloneDraft{ID: "work-draft", AccountID: work, To: []string{aliceAddress}, Subject: "Work example"}); err != nil {
		t.Fatal(err)
	}
	var drafts []*StandaloneDraft
	if err := json.Unmarshal(call(t, c, "email.drafts", map[string]any{"profile_id": profile.ID}), &drafts); err != nil {
		t.Fatal(err)
	}
	if len(drafts) != 1 || drafts[0].ID != "work-draft" {
		t.Fatalf("drafts across profile boundary: %+v", drafts)
	}
	if err := callErr(c, "email.draft.delete", map[string]any{"id": "example-draft", "profile_id": profile.ID}); err != "the selected email account is no longer available in this profile" {
		t.Fatalf("out-of-scope draft delete: %q", err)
	}
	if err := callErr(c, "email.compose", map[string]any{"reply_to_item_id": item.ID, "profile_id": store.GlobalProfile, "body": "Example"}); err != "the selected email account is no longer available in this profile" {
		t.Fatalf("out-of-scope reply: %q", err)
	}
}
