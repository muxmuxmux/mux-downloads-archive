package store

import (
	"context"
	"testing"
)

func TestCalendarAvatarsUseSavedParticipantsAndExactScopedContacts(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	const calendar, visible, hidden = "androidcalendar:fixture", "gmail:work", "gmail:private"
	for _, account := range []*Account{
		{ID: calendar, Network: "androidcalendar", Kind: "calendar"},
		{ID: visible, Network: "gmail", Kind: "email"},
		{ID: hidden, Network: "gmail", Kind: "email"},
	} {
		if err := s.UpsertAccount(ctx, account); err != nil {
			t.Fatal(err)
		}
	}
	work, err := s.CreateProfile(ctx, "Work fixture", "", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, account := range []string{calendar, visible} {
		if err := s.SetAccountMember(ctx, work.ID, account, true); err != nil {
			t.Fatal(err)
		}
	}
	addPerson := func(id int64, name, email, account, origin string) {
		t.Helper()
		avatar := "mxc://most.local/fixture"
		if _, err := s.DB.ExecContext(ctx, `INSERT INTO most_person (id, display_name, avatar) VALUES (?, ?, ?)`, id, name, avatar); err != nil {
			t.Fatal(err)
		}
		ident, _, err := s.EnsureIdentity(ctx, "gmail", name, "")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.DB.ExecContext(ctx, `INSERT INTO most_person_identity (person_id, identity_id, source) VALUES (?, ?, 'auto')`, id, ident); err != nil {
			t.Fatal(err)
		}
		if err := s.AddIdentityKey(ctx, ident, "email", email); err != nil {
			t.Fatal(err)
		}
		if err := s.AddIdentitySource(ctx, ident, account, origin, "", 0); err != nil {
			t.Fatal(err)
		}
	}
	addPerson(1, "Alice Contact", "alice@example.com", visible, OriginEmail)
	addPerson(2, "Hidden Bob", "bob@example.com", hidden, OriginEmail)
	addPerson(3, "Cam One", "cam@example.com", visible, OriginEmail)
	addPerson(4, "Cam Two", "cam@example.com", visible, OriginEmail)
	addPerson(5, "Directory Dana", "dana@example.com", visible, OriginSearch)
	conv, _, err := s.EnsureConversation(ctx, "fixture-calendar-id", calendar, ConversationKindEvent)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.ExecContext(ctx, "UPDATE most_conversation SET thread_kind = 'standalone' WHERE id = ?", conv); err != nil {
		t.Fatal(err)
	}
	it := &Item{AccountID: calendar, ConversationID: conv, Kind: "event", NativeID: "fixture-event", TS: now() - 60000,
		Summary: "A title with no role in the picture", Payload: []byte(`{
			"organizer":{"name":"Alice Provider","email":"Alice@example.com"},
			"attendees":[{"email":"alice@example.com"},{"name":"Bob from the event","email":"bob@example.com"},
			{"name":"Cam from the event","email":"cam@example.com"},{"name":"Dana from the event","email":"dana@example.com"},
			{"name":"Visible Late Guest","email":"guest@example.com"}]}`)}
	if _, err := s.InsertItem(ctx, it, false); err != nil {
		t.Fatal(err)
	}
	avatars, err := s.CalendarEventAvatarMembers(ctx, it.ID, work.ID)
	if err != nil || len(avatars) != 4 {
		t.Fatalf("event avatars: %+v, %v", avatars, err)
	}
	if avatars[0].PersonID != 1 || avatars[0].Name != "Alice Contact" || avatars[0].Avatar == "" {
		t.Fatalf("exact organizer did not get her saved contact picture: %+v", avatars[0])
	}
	for i, label := range []string{"Bob from the event", "Cam from the event", "Dana from the event"} {
		if member := avatars[i+1]; member.PersonID >= 0 || member.Avatar != "" || member.Name != label {
			t.Fatalf("hidden, ambiguous or search-only contact replaced the saved participant: %+v", member)
		}
	}
	if outside, err := s.CalendarEventAvatarMembers(ctx, it.ID, GlobalProfile); err != nil || len(outside) != 0 {
		t.Fatalf("outside profile exposed event avatars: %+v, %v", outside, err)
	}
	if _, err := s.RefreshEventActivity(ctx, now()); err != nil {
		t.Fatal(err)
	}
	rows, err := s.ListThreads(ctx, HubFilter{ProfileID: work.ID, Networks: []string{"androidcalendar"}})
	if err != nil || len(rows) != 1 || len(rows[0].AvatarMembers) != len(avatars) ||
		rows[0].AvatarMembers[0] != avatars[0] {
		t.Fatalf("standalone Inbox event did not reuse the event picture: %+v, %v", rows, err)
	}
}

func TestCalendarParticipantChatsRequireUniqueExactEmailAndScopedExistingChat(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	const workAccount, privateAccount = "gmail:work", "gmail:private"
	for _, id := range []string{workAccount, privateAccount} {
		must(s.UpsertAccount(ctx, &Account{ID: id, Network: "gmail", Kind: "email"}))
	}
	work, err := s.CreateProfile(ctx, "Work fixture", "", "")
	must(err)
	must(s.SetAccountMember(ctx, work.ID, workAccount, true))
	addPerson := func(id int64, name, email string, self bool) {
		t.Helper()
		_, err := s.DB.ExecContext(ctx, `INSERT INTO most_person (id, display_name, is_self) VALUES (?, ?, ?)`, id, name, self)
		must(err)
		identity, _, err := s.EnsureIdentity(ctx, "androidcontacts", name, "")
		must(err)
		_, err = s.DB.ExecContext(ctx, `INSERT INTO most_person_identity (person_id, identity_id, source) VALUES (?, ?, 'auto')`, id, identity)
		must(err)
		must(s.AddIdentityKey(ctx, identity, "email", email))
	}
	addChat := func(person int64, native, account, kind string) int64 {
		t.Helper()
		id, _, err := s.EnsureConversation(ctx, native, account, kind)
		must(err)
		must(s.SetConversationThread(ctx, id, "person", &person))
		_, err = s.DB.ExecContext(ctx, `UPDATE most_conversation SET last_activity_ts = ? WHERE id = ?`, now(), id)
		must(err)
		return id
	}
	addPerson(1, "Alice fixture", "alice@example.com", false)
	addPerson(2, "No chat fixture", "nochat@example.com", false)
	addPerson(3, "Ambiguous fixture", "other@example.com", false)
	addPerson(4, "Ambiguous with chat fixture", "other@example.com", false)
	addPerson(5, "Self fixture", "self@example.com", true)
	addPerson(6, "Excluded fixture", "excluded@example.com", false)
	addPerson(7, "Private fixture", "private@example.com", false)
	addPerson(8, "Request fixture", "request@example.com", false)
	_, err = s.DB.ExecContext(ctx, `INSERT INTO most_person (id, display_name) VALUES (9, 'Private address fixture')`)
	must(err)
	privateIdentity, _, err := s.EnsureIdentity(ctx, "gmail", "private-address-fixture", "")
	must(err)
	_, err = s.DB.ExecContext(ctx, `INSERT INTO most_person_identity (person_id, identity_id, source) VALUES (9, ?, 'auto')`, privateIdentity)
	must(err)
	must(s.AddIdentityKey(ctx, privateIdentity, "email", "private-address@example.com"))
	must(s.AddIdentitySource(ctx, privateIdentity, privateAccount, OriginEmail, "", 0))
	addChat(9, "fixture-chat-with-private-address", workAccount, "dm")
	addChat(1, "fixture-visible", workAccount, "dm")
	addChat(1, "fixture-second-chat", workAccount, "email_thread")
	addChat(4, "fixture-ambiguous", workAccount, "dm")
	addChat(5, "fixture-self", workAccount, "dm")
	addChat(6, "fixture-excluded", workAccount, "dm")
	must(s.ExcludeThread(ctx, PersonThreadID(6), work.ID, true))
	addChat(7, "fixture-private", privateAccount, "dm")
	request := addChat(8, "fixture-request", workAccount, "dm")
	_, err = s.DB.ExecContext(ctx, `INSERT INTO most_request_chat (conversation_id) VALUES (?)`, request)
	must(err)

	chats, err := s.CalendarParticipantChats(ctx, work.ID, []string{
		"alice@example.com", "alic@example.com", "nochat@example.com", "other@example.com", "self@example.com",
		"excluded@example.com", "private@example.com", "request@example.com", "private-address@example.com",
	})
	must(err)
	if len(chats) != 1 || chats["alice@example.com"].PersonID != 1 {
		t.Fatalf("wanted exactly the visible canonical chat, got %+v", chats)
	}
}
