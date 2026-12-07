package api

import (
	"encoding/json"
	"slices"
	"testing"

	"most/core/store"
)

func TestHubSearchFindsExactMailboxContactWithoutDirectConversation(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := c.ctx
	home := &store.Account{ID: "gmail:home", Kind: "email", Network: "gmail"}
	work := &store.Account{ID: "outlook:work", Kind: "email", Network: "outlook"}
	for _, account := range []*store.Account{home, work} {
		if err := c.Store.UpsertAccount(ctx, account); err != nil {
			t.Fatal(err)
		}
	}
	profile, err := c.Store.CreateProfile(ctx, "Work", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Store.SetAccountMember(ctx, profile.ID, work.ID, true); err != nil {
		t.Fatal(err)
	}

	const address = "alice+news@example.com"
	addPerson := func(account *store.Account, name string) (int64, int64, int64) {
		t.Helper()
		identity, _, err := c.Store.EnsureIdentity(ctx, account.Network, address, "")
		if err != nil {
			t.Fatal(err)
		}
		if err := c.Store.SetIdentityName(ctx, identity, name); err != nil {
			t.Fatal(err)
		}
		if err := c.Store.AddIdentityKey(ctx, identity, "email", address); err != nil {
			t.Fatal(err)
		}
		row, err := c.Store.DB.ExecContext(ctx, "INSERT INTO most_person (display_name) VALUES (?)", name)
		if err != nil {
			t.Fatal(err)
		}
		person, err := row.LastInsertId()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.Store.DB.ExecContext(ctx, "INSERT INTO most_person_identity (person_id, identity_id, source) VALUES (?, ?, 'manual')", person, identity); err != nil {
			t.Fatal(err)
		}
		conv, _, err := c.Store.EnsureConversation(ctx, "mail-"+account.ID, account.ID, "email_thread")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.Store.InsertItem(ctx, &store.Item{AccountID: account.ID, ConversationID: conv, Kind: "email",
			NativeID: "message-" + account.ID, SenderIdentityID: &identity, TS: 10}, false); err != nil {
			t.Fatal(err)
		}
		return person, identity, conv
	}
	alice, identity, conv := addPerson(work, "Alice Work")
	other, _, _ := addPerson(home, "Alice Home")
	image, err := c.blobs.Put([]byte("cached-avatar-fixture"))
	if err != nil {
		t.Fatal(err)
	}
	avatar := string(c.blobs.URI(image))
	if err := c.Store.SetIdentityAvatar(ctx, identity, avatar); err != nil {
		t.Fatal(err)
	}
	scoped := hubSearch(t, c, map[string]any{"query": address, "profile_id": profile.ID})
	if len(scoped) != 1 || scoped[0].Person == nil || scoped[0].Person.DisplayName != "Alice Work" || scoped[0].Person.Avatar != avatar {
		t.Fatalf("local mailbox contact metadata missing: %+v", scoped)
	}

	for _, tc := range []struct {
		profile, account string
		want             []int64
	}{
		{profile.ID, "", []int64{alice}},
		{profile.ID, work.ID, []int64{alice}},
		{profile.ID, home.ID, nil},
		{store.GlobalProfile, "", []int64{other}},
		{store.EverythingProfile, "", []int64{alice, other}},
	} {
		params := map[string]any{"query": "Alice+News@Example.com", "profile_id": tc.profile}
		if tc.account != "" {
			params["rail"] = map[string]any{"account_ids": []string{tc.account}}
		}
		got := personIDs(hubSearch(t, c, params))
		slices.Sort(got)
		if !slices.Equal(got, tc.want) {
			t.Fatalf("scope %q/%q: people=%v, want %v", tc.profile, tc.account, got, tc.want)
		}
	}

	t.Run("same exact address uses stored history in the active profile", func(t *testing.T) {
		bob, _, err := c.Store.EnsureIdentity(ctx, "outlook", "bob@example.com", "")
		if err != nil {
			t.Fatal(err)
		}
		if err := c.Store.AddIdentityKey(ctx, bob, "email", "bob@example.com"); err != nil {
			t.Fatal(err)
		}
		add := func(nativeID string, ts int64, fromMe bool, sender, recipient int64, role string) int64 {
			t.Helper()
			item := &store.Item{AccountID: work.ID, ConversationID: conv, Kind: "email", NativeID: nativeID,
				TS: ts, Summary: "Fictional " + nativeID, FromMe: fromMe, SenderIdentityID: &sender}
			if _, err := c.Store.InsertItem(ctx, item, false); err != nil {
				t.Fatal(err)
			}
			if err := c.Store.AddItemIdentity(ctx, item.ID, recipient, role); err != nil {
				t.Fatal(err)
			}
			return item.ID
		}
		// Being copied on another sender's incoming mail is not a conversation
		// with that person. An outgoing To/Cc on the allowed account is.
		add("unrelated", 12, false, bob, identity, "cc")
		sent := add("sent", 12, true, bob, identity, "to")
		add("sent-other", 13, true, identity, bob, "to")

		load := func(method, profileID, addr string, more map[string]any, into any) {
			t.Helper()
			params := map[string]any{"profile_id": profileID, "address": addr}
			for k, v := range more {
				params[k] = v
			}
			if err := json.Unmarshal(call(t, c, method, params), into); err != nil {
				t.Fatal(err)
			}
		}
		var entries []*store.TimelineEntry
		load("email.address_timeline", profile.ID, "Alice+News@Example.com", map[string]any{"limit": 1}, &entries)
		if len(entries) != 1 || entries[0].Item.ID != sent || entries[0].Network != work.Network {
			t.Fatalf("exact most recent row = %+v", entries)
		}
		load("email.address_timeline", profile.ID, address, map[string]any{"before_ts": 12, "before_id": sent}, &entries)
		if len(entries) != 1 || entries[0].Item.NativeID != "message-"+work.ID {
			t.Fatalf("exact older rows = %+v", entries)
		}
		load("email.address_timeline", store.GlobalProfile, address, nil, &entries)
		if len(entries) != 1 || entries[0].Item.AccountID != home.ID {
			t.Fatalf("Global leaked work history: %+v", entries)
		}
		for _, profileID := range []string{profile.ID, "missing"} {
			load("email.address_timeline", profileID, "unknown@example.com", nil, &entries)
			if len(entries) != 0 {
				t.Fatalf("unknown address has a timeline: %+v", entries)
			}
		}

		var details emailAddressDetails
		load("email.address_details", profile.ID, "Alice+News@Example.com", nil, &details)
		if details.Contact == nil || details.Contact.PersonID != alice || details.Contact.Name != "Alice Work" || details.Contact.Avatar != avatar ||
			details.Compose.Address != "Alice+News@Example.com" || len(details.Compose.Accounts) != 0 {
			t.Fatalf("known exact address with no sender = %+v", details)
		}
		for _, tc := range []struct{ profile, address string }{
			{store.EverythingProfile, address}, {profile.ID, "unknown@example.com"},
		} {
			details = emailAddressDetails{}
			load("email.address_details", tc.profile, tc.address, nil, &details)
			if details.Contact != nil || details.Compose.Address != tc.address {
				t.Fatalf("unknown or ambiguous contact = %+v", details)
			}
		}
		var peopleCount int
		if err := c.Store.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM most_person").Scan(&peopleCount); err != nil || peopleCount != 2 {
			t.Fatalf("read created a contact: %d %v", peopleCount, err)
		}
	})
}
