package api

import (
	"encoding/json"
	"slices"
	"testing"

	"most/core/mailparticipants"
	"most/core/sources/gmail"
	"most/core/store"
)

func TestEmailThreadParticipantsBaselineChangesAndSelf(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := c.ctx
	const account = "gmail:participants-fixture"
	if err := c.Store.UpsertAccount(ctx, &store.Account{ID: account, Kind: "email", Network: gmail.Network,
		RemoteName: "me@example.com", LoginID: "me@example.com"}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Store.DB.ExecContext(ctx, `INSERT INTO most_self_identity (network, native_id, state, ts) VALUES ('gmail', 'me.alias@example.com', 'mine', 1)`); err != nil {
		t.Fatal(err)
	}
	conv, _, err := c.Store.EnsureConversation(ctx, "participants-thread", account, "email_thread")
	if err != nil {
		t.Fatal(err)
	}
	carolIdentity, _, err := c.Store.EnsureIdentity(ctx, "maccontacts", "Carol", "")
	if err != nil {
		t.Fatal(err)
	}
	if err = c.Store.AddIdentityKey(ctx, carolIdentity, "email", "carol@example.org"); err != nil {
		t.Fatal(err)
	}
	var carol int64
	if err = c.Store.DB.QueryRowContext(ctx, "INSERT INTO most_person (display_name) VALUES ('Carol') RETURNING id").Scan(&carol); err != nil {
		t.Fatal(err)
	}
	if _, err = c.Store.DB.ExecContext(ctx, "INSERT INTO most_person_identity (person_id, identity_id, source) VALUES (?, ?, 'manual')", carol, carolIdentity); err != nil {
		t.Fatal(err)
	}
	alice := gmail.Address{Name: "Alice", Addr: "alice@example.com"}
	bob := gmail.Address{Name: "Bob", Addr: "bob@example.com"}
	me := gmail.Address{Name: "Me", Addr: "me@example.com"}
	insert := func(native string, ts int64, own bool, p gmail.Payload) int64 {
		t.Helper()
		raw, _ := json.Marshal(p)
		item := &store.Item{AccountID: account, ConversationID: conv, NativeID: native, Kind: "email", TS: ts, FromMe: own, Payload: raw}
		if _, err := c.Store.InsertItem(ctx, item, false); err != nil {
			t.Fatal(err)
		}
		return item.ID
	}
	// Inserted out of order: the baseline is the first by time.
	second := insert("p-2", 20, true, gmail.Payload{From: gmail.Address{Addr: "ME.alias@example.com"}, To: []gmail.Address{alice, bob}})
	first := insert("p-1", 10, false, gmail.Payload{From: alice, To: []gmail.Address{me, bob}})
	third := insert("p-3", 30, false, gmail.Payload{From: alice, To: []gmail.Address{bob}, Cc: []gmail.Address{me, {Name: "Carol", Addr: "carol@example.org"}}})

	got, err := c.emailThreadParticipants(ctx, conv, "")
	if err != nil {
		t.Fatal(err)
	}
	if got.FirstItemID != first {
		t.Fatalf("baseline item = %d, want %d", got.FirstItemID, first)
	}
	if _, ok := got.Points[second]; ok {
		t.Fatalf("a reply from the user's alias is not a change: %+v", got.Points)
	}
	want := []mailparticipants.Change{
		{Kind: mailparticipants.Moved, Addr: "me@example.com", Name: "Me", Self: true, Role: mailparticipants.RoleCc, From: mailparticipants.RoleTo},
		{Kind: mailparticipants.Added, Addr: "carol@example.org", Name: "Carol", Role: mailparticipants.RoleCc},
	}
	if p := got.Points[third]; !slices.Equal(p.Changes, want) {
		t.Fatalf("change point:\n got %+v\nwant %+v", p.Changes, want)
	}
	var carolEntry *threadParticipant
	for i, e := range got.Roster {
		if e.Addr == "carol@example.org" {
			carolEntry = &got.Roster[i]
		}
		if e.Self && slices.Contains(e.Roles, mailparticipants.RoleFrom) {
			t.Fatalf("the user is listed as From: %+v", e)
		}
	}
	if carolEntry == nil || carolEntry.Contact == nil || carolEntry.Contact.PersonID != carol || carolEntry.Baseline {
		t.Fatalf("Carol must be a later participant linked to her contact: %+v", got.Roster)
	}

	display, err := c.emailDisplayFor(third, "")
	if err != nil || !slices.Equal(display.Self, []string{"me@example.com"}) {
		t.Fatalf("display self = %v, %v", display.Self, err)
	}
	display, err = c.emailDisplayFor(second, "")
	if err != nil || !slices.Equal(display.Self, []string{"me.alias@example.com"}) {
		t.Fatalf("a marked own address is the user's: %v, %v", display.Self, err)
	}

	profile, err := c.Store.CreateProfile(ctx, "Other fixture", "", "")
	if err != nil {
		t.Fatal(err)
	}
	scoped, err := c.emailThreadParticipants(ctx, conv, profile.ID)
	if err != nil || len(scoped.Roster) != 0 || len(scoped.Points) != 0 || scoped.FirstItemID != 0 {
		t.Fatalf("a thread outside the profile must reveal nothing: %+v, %v", scoped, err)
	}
}
