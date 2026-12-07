package store

import (
	"context"
	"testing"
)

// A person's hub row lists the other networks the person can be reached on in the profile, without
// a conversation there yet (views.md "Avatar badges"); a search result or an account outside the
// profile adds none.
func TestPersonThreadListsReachableNetworks(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	for _, a := range []Account{
		{ID: "whatsapp:1", Network: "whatsapp", Kind: "chat"},
		{ID: "messenger:1", Network: "messenger", Kind: "chat"},
		{ID: "telegram:1", Network: "telegram", Kind: "chat"},
		{ID: "signal:work", Network: "signal", Kind: "chat"},
	} {
		if err := s.UpsertAccount(ctx, &a); err != nil {
			t.Fatal(err)
		}
	}
	res, err := s.DB.ExecContext(ctx, `INSERT INTO most_person (display_name) VALUES ('Erin Example')`)
	if err != nil {
		t.Fatal(err)
	}
	person, _ := res.LastInsertId()
	ident := func(network, native, account, origin string) int64 {
		t.Helper()
		id, _, err := s.EnsureIdentity(ctx, network, native, "")
		if err != nil {
			t.Fatal(err)
		}
		if err = s.AddIdentitySource(ctx, id, account, origin, "", 0); err != nil {
			t.Fatal(err)
		}
		if _, err = s.DB.ExecContext(ctx, `INSERT INTO most_person_identity (person_id, identity_id, source) VALUES (?, ?, 'auto')`, person, id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	wa := ident("whatsapp", "16135550111", "whatsapp:1", OriginChat)
	ident("messenger", "100001", "messenger:1", OriginDirectory)
	ident("telegram", "5001", "telegram:1", OriginSearch)
	ident("signal", "erin-signal", "signal:work", OriginDirectory)
	conv, _, err := s.EnsureConversation(ctx, "!erin-wa:example.com", "whatsapp:1", "dm")
	if err != nil {
		t.Fatal(err)
	}
	_ = s.AddConversationIdentity(ctx, conv, wa)
	if _, err = s.InsertItem(ctx, &Item{AccountID: "whatsapp:1", ConversationID: conv, NativeID: "m1", Kind: "message", TS: 100, Summary: "Hi"}, true); err != nil {
		t.Fatal(err)
	}
	if _, err = s.DB.ExecContext(ctx, `UPDATE most_conversation SET thread_kind = 'person', thread_person_id = ? WHERE id = ?`, person, conv); err != nil {
		t.Fatal(err)
	}
	p, err := s.CreateProfile(ctx, "Personal", "", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range []string{"whatsapp:1", "messenger:1", "telegram:1"} {
		if err = s.SetAccountMember(ctx, p.ID, a, true); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		profile string
		want    []string
	}{{EverythingProfile, []string{"messenger", "signal"}}, {p.ID, []string{"messenger"}}} {
		threads, err := s.ListThreads(ctx, HubFilter{ProfileID: tc.profile})
		if err != nil {
			t.Fatal(err)
		}
		if len(threads) != 1 || threads[0].PersonID == nil {
			t.Fatalf("threads = %d", len(threads))
		}
		got := threads[0].ReachableNetworks
		if len(got) != len(tc.want) || (len(got) > 0 && (got[0] != tc.want[0] || got[len(got)-1] != tc.want[len(tc.want)-1])) {
			t.Errorf("profile %q: reachable = %v, want %v (conversation networks %v)", tc.profile, got, tc.want, threads[0].Networks)
		}
	}
}
