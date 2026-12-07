package store

import (
	"context"
	"testing"
)

// TestEmailThreadShowsSenderPicture (views.md "Hub rows"): a standalone or several-people email
// thread without a picture of its own shows its newest other sender's person picture (here a sender
// logo) on the hub row and in the chat header; the user's own reply does not count, and a sender
// without a picture leaves letters.
func TestEmailThreadShowsSenderPicture(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	_ = s.UpsertAccount(ctx, &Account{ID: "gmail:1", Kind: "email", Network: "gmail"})
	person := func(addr, avatar string) int64 {
		t.Helper()
		idn, _, err := s.EnsureIdentity(ctx, "gmail", addr, "")
		if err != nil {
			t.Fatal(err)
		}
		res, err := s.DB.Exec(`INSERT INTO most_person (display_name, avatar) VALUES (?, ?)`, addr, avatar)
		if err != nil {
			t.Fatal(err)
		}
		pid, _ := res.LastInsertId()
		if _, err = s.DB.Exec(`INSERT INTO most_person_identity (person_id, identity_id, source) VALUES (?, ?, 'auto')`, pid, idn); err != nil {
			t.Fatal(err)
		}
		return idn
	}
	brand := person("noreply@brand.example", "mxc://most.local/brand-icon")
	alice := person("alice@mail.example", "mxc://most.local/alice")
	plain := person("bob@mail.example", "")

	thread := func(native, kind string, items ...*Item) int64 {
		t.Helper()
		conv, _, err := s.EnsureConversation(ctx, native, "gmail:1", "email_thread")
		if err != nil {
			t.Fatal(err)
		}
		if err = s.SetConversationThread(ctx, conv, kind, nil); err != nil {
			t.Fatal(err)
		}
		for i, it := range items {
			it.AccountID, it.ConversationID, it.Kind, it.NativeID = "gmail:1", conv, "email", native+string(rune('a'+i))
			if _, err = s.InsertItem(ctx, it, false); err != nil {
				t.Fatal(err)
			}
		}
		return conv
	}
	notice := thread("<n@brand.example>", "standalone", &Item{TS: 1000, Summary: "Security alert", SenderIdentityID: &brand},
		&Item{TS: 2000, Summary: "thanks", FromMe: true})
	several := thread("<g@mail.example>", "group", &Item{TS: 1000, Summary: "hi", SenderIdentityID: &plain},
		&Item{TS: 3000, Summary: "re: hi", SenderIdentityID: &alice})
	none := thread("<b@mail.example>", "standalone", &Item{TS: 4000, Summary: "hello", SenderIdentityID: &plain})

	threads, err := s.ListThreads(ctx, HubFilter{})
	if err != nil {
		t.Fatal(err)
	}
	got := map[int64]string{}
	for _, th := range threads {
		got[th.ConversationID] = th.Avatar
	}
	want := map[int64]string{notice: "mxc://most.local/brand-icon", several: "mxc://most.local/alice", none: ""}
	for conv, w := range want {
		if got[conv] != w {
			t.Errorf("hub row of conversation %d: avatar %q, want %q", conv, got[conv], w)
		}
		c, err := s.GetConversation(ctx, conv)
		if err != nil {
			t.Fatal(err)
		}
		if p := s.ChatPicture(ctx, c); p != w {
			t.Errorf("chat header of conversation %d: %q, want %q", conv, p, w)
		}
	}
}

func TestEmailAvatarMembersUseVisibleParticipantsInExactConversation(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	if err := s.UpsertAccount(ctx, &Account{ID: "gmail:work", Kind: "email", Network: "gmail", RemoteName: "owner@example.com"}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertAccount(ctx, &Account{ID: "gmail:other", Kind: "email", Network: "gmail"}); err != nil {
		t.Fatal(err)
	}
	ident := func(name, address string) int64 {
		t.Helper()
		id, _, err := s.EnsureIdentity(ctx, "gmail", address, "")
		if err != nil {
			t.Fatal(err)
		}
		if err := s.SetIdentityName(ctx, id, name); err != nil {
			t.Fatal(err)
		}
		return id
	}
	alice := ident("Alice", "alice@example.com")
	bob := ident("Bob", "bob@example.com")
	carol := ident("Carol", "carol@example.com")
	bobAlias := ident("Bob", "bob.alias@example.com")
	owner := ident("Owner", "owner@example.com")
	blind := ident("Blind", "blind@example.com")
	removed := ident("Removed", "removed@example.com")
	unrelated := ident("Unrelated", "unrelated@example.com")
	res, err := s.DB.Exec(`INSERT INTO most_person (display_name, avatar) VALUES ('Bob', 'mxc://most.local/other-profile-photo')`)
	if err != nil {
		t.Fatal(err)
	}
	bobPerson, err := res.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.DB.Exec(`INSERT INTO most_person_identity (person_id, identity_id, source) VALUES (?, ?, 'auto'), (?, ?, 'auto')`,
		bobPerson, bob, bobPerson, bobAlias); err != nil {
		t.Fatal(err)
	}
	conv, _, err := s.EnsureConversation(ctx, "mail-group@example.com", "gmail:work", "email_thread")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.SetConversationTitle(ctx, conv, "Zebra subject"); err != nil {
		t.Fatal(err)
	}
	item := func(account, native string, ts int64, sender int64) int64 {
		t.Helper()
		it := &Item{AccountID: account, ConversationID: conv, Kind: "email", NativeID: native, TS: ts,
			SenderIdentityID: &sender}
		if _, err := s.InsertItem(ctx, it, false); err != nil {
			t.Fatal(err)
		}
		return it.ID
	}
	mail := item("gmail:work", "visible", 10, alice)
	for id, role := range map[int64]string{owner: "to", bob: "to", bobAlias: "cc", carol: "cc", blind: "bcc"} {
		if err := s.AddItemIdentity(ctx, mail, id, role); err != nil {
			t.Fatal(err)
		}
	}
	item("gmail:work", "deleted", 11, removed)
	if _, err := s.InsertItem(ctx, &Item{AccountID: "gmail:work", ConversationID: conv, Kind: "email", NativeID: "delete",
		RelationType: "redaction", RelatesTo: "deleted", TS: 12}, false); err != nil {
		t.Fatal(err)
	}
	item("gmail:other", "wrong-account", 13, unrelated)

	for _, profileID := range []string{EverythingProfile, GlobalProfile} {
		threads, err := s.ListThreads(ctx, HubFilter{ProfileID: profileID})
		if err != nil {
			t.Fatal(err)
		}
		if len(threads) != 1 || threads[0].Title != "Zebra subject" || len(threads[0].AvatarMembers) != 3 {
			t.Fatal("expected the email subject and three other visible participants")
		}
		members := threads[0].AvatarMembers
		if members[0].Name != "Alice" || members[1].Name != "Bob" || members[2].Name != "Carol" || members[1].PersonID != bobPerson {
			t.Fatal("expected exact From/To/Cc, with Bob's aliases represented once")
		}
		if (members[1].Avatar != "") != (profileID == EverythingProfile) {
			t.Fatal("scope did not control use of canonical account-crossing avatar")
		}
	}
}
