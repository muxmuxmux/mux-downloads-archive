package store

import (
	"bytes"
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

func TestPersonMultiPayloadPersistsAndHidesSubjectWithoutVisibleEmail(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	for _, a := range []*Account{
		{ID: "gmessages:fixture", Kind: "chat", Network: "gmessages"},
		{ID: "imap:fixture", Kind: "email", Network: "imap"},
	} {
		if err := s.UpsertAccount(ctx, a); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.DB.ExecContext(ctx, `INSERT INTO most_person (id, display_name) VALUES (7, 'Fixture')`); err != nil {
		t.Fatal(err)
	}
	identity, _, err := s.EnsureIdentity(ctx, "androidcontacts", "device/fixture", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.ExecContext(ctx, `INSERT INTO most_person_identity (person_id, identity_id, source) VALUES (7, ?, 'auto')`, identity); err != nil {
		t.Fatal(err)
	}
	for _, key := range [][2]string{{"email", "recipient@example.com"}, {"phone", "+16135550101"}} {
		if err := s.AddIdentityKey(ctx, identity, key[0], key[1]); err != nil {
			t.Fatal(err)
		}
	}
	person := int64(7)
	owner := PersonMultiSendOwner{PersonID: person, ProfileID: EverythingProfile, Payload: &PersonMultiSendPayload{
		RequestHash: "fixture-hash", Subject: "Email subject", Attachment: &PersonMultiSendAttachment{
			Kind: "file", Mime: "application/pdf", Name: "fixture.pdf", Size: 4,
		}, Bytes: []byte("pdf!"),
	}}
	lanes := []*BroadcastRecipient{
		{AddressRoute: "phone:fixture", Network: "gmessages", FrozenAccountID: "gmessages:fixture", Name: "+16135550101", ProfileID: EverythingProfile, PersonID: &person},
		{AddressRoute: "email:fixture", Network: "imap", FrozenAccountID: "imap:fixture", Name: "recipient@example.com", EmailAddress: "recipient@example.com", ProfileID: EverythingProfile, PersonID: &person},
	}
	owner.ID, err = s.CreatePersonMultiSend(ctx, owner, "send:fixture", "Shared text", lanes)
	if err != nil {
		t.Fatal(err)
	}
	payload, err := s.PersonMultiSendPayload(ctx, owner.ID, true)
	if err != nil || payload == nil || !bytes.Equal(payload.Bytes, []byte("pdf!")) {
		t.Fatalf("frozen body was not durably stored: %+v %v", payload, err)
	}
	all, err := s.ScopedPersonTimeline(ctx, owner.PersonID, owner.ProfileID, TimelineQuery{})
	if err != nil || len(all) != 1 || all[0].MultiSend == nil || all[0].MultiSend.Subject != "Email subject" ||
		all[0].MultiSend.Attachment == nil || len(all[0].MultiSend.Routes) != 2 {
		t.Fatalf("unbound payload: %+v %v", all, err)
	}
	filtered, err := s.GetPersonMultiSend(ctx, owner, TimelineQuery{Networks: []string{"gmessages"}})
	if err != nil || filtered == nil || filtered.Subject != "" || filtered.Text != "Shared text" ||
		len(filtered.Routes) != 1 || filtered.Routes[0].Email {
		t.Fatalf("phone-only view exposed the subject: %+v %v", filtered, err)
	}

	email, err := s.GetBroadcast(ctx, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	emailLane := email.Recipients[1]
	claimed, err := s.MarkRecipientSending(ctx, emailLane.ID)
	if err != nil || !claimed {
		t.Fatalf("claim: %t, %v", claimed, err)
	}
	conv, _, err := s.EnsureConversation(ctx, "fixture-email", "imap:fixture", "email_thread")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.BindPersonMultiSendConversation(ctx, conv, 7, "imap:fixture", "email_thread"); err != nil {
		t.Fatal(err)
	}
	item := &Item{Kind: "email", ConversationID: conv, AccountID: "imap:fixture", NativeID: "fixture-out", FromMe: true,
		TS: now(), SendStatus: "pending", Summary: "Shared text"}
	if _, err := s.InsertItem(WithBlastRecipient(ctx, emailLane.ID), item, false); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishSavedRecipient(ctx, emailLane.ID, nil); err != nil {
		t.Fatal(err)
	}
	bound, err := s.GetPersonMultiSend(ctx, owner, TimelineQuery{})
	if err != nil || bound == nil || len(bound.Routes) != 2 || bound.Routes[1].ConversationID != conv ||
		bound.Routes[1].RouteID != "email:fixture" || len(bound.Routes[1].SourceItemIDs) != 1 {
		t.Fatalf("binding changed the exact deferred route: %+v %v", bound, err)
	}
	phoneConv, _, err := s.EnsureConversation(ctx, "fixture-phone", "gmessages:fixture", "dm")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.BindPersonMultiSendConversation(ctx, phoneConv, 7, "gmessages:fixture", "dm"); err != nil {
		t.Fatal(err)
	}
	phoneLane := email.Recipients[0]
	claimed, err = s.MarkRecipientSending(ctx, phoneLane.ID)
	if err != nil || !claimed {
		t.Fatalf("phone claim: %t, %v", claimed, err)
	}
	phone := &Item{Kind: "message", ConversationID: phoneConv, AccountID: "gmessages:fixture", NativeID: "fixture-phone-item",
		FromMe: true, TS: now(), SendStatus: "pending", Summary: "Shared text"}
	if _, err := s.InsertItem(WithBlastRecipient(ctx, phoneLane.ID), phone, false); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishSavedRecipient(ctx, phoneLane.ID, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetItemSendStatus(ctx, item.NativeID, "sent", ""); err != nil {
		t.Fatal(err)
	}
	stillNeeded, err := s.PersonMultiSendPayload(ctx, owner.ID, true)
	if err != nil || stillNeeded == nil || len(stillNeeded.Bytes) != 4 {
		t.Fatalf("bytes were released while a route was pending: %+v %v", stillNeeded, err)
	}
	if _, err := s.SetItemSendStatus(ctx, phone.NativeID, "sent", ""); err != nil {
		t.Fatal(err)
	}
	released, err := s.PersonMultiSendPayload(ctx, owner.ID, true)
	if err != nil || released == nil || len(released.Bytes) != 0 || released.Attachment == nil {
		t.Fatalf("last acknowledgement did not release the queued copy: %+v %v", released, err)
	}

	if err := s.DeleteItemForMe(ctx, item.NativeID); err != nil {
		t.Fatal(err)
	}
	after, err := s.GetPersonMultiSend(ctx, owner, TimelineQuery{})
	if err != nil || after == nil || after.Subject != "" || len(after.Routes) != 1 {
		t.Fatalf("deleted email leaked subject: %+v %v", after, err)
	}
}

func TestDeferredPersonMultiSendUsesOneSnapshotAcrossBinding(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite3", "file:"+filepath.Join(t.TempDir(), "snapshot.db")+"?_foreign_keys=on&_journal_mode=WAL&_busy_timeout=5000")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := New(db)
	if err = s.Upgrade(ctx); err != nil {
		t.Fatal(err)
	}
	const account = "googlechat:fixture"
	for _, a := range []*Account{
		{ID: account, Network: "googlechat", Kind: "chat"},
		{ID: "imap:fixture", Network: "imap", Kind: "email"},
	} {
		if err = s.UpsertAccount(ctx, a); err != nil {
			t.Fatal(err)
		}
	}
	person := int64(7)
	const address = "alice@example.com"
	if _, err = db.ExecContext(ctx, `INSERT INTO most_person (id, display_name) VALUES (?, 'Alice Fixture')`, person); err != nil {
		t.Fatal(err)
	}
	identity, _, err := s.EnsureIdentity(ctx, "androidcontacts", "local/alice", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(ctx, `INSERT INTO most_person_identity (person_id, identity_id, source) VALUES (?, ?, 'auto')`, person, identity); err != nil {
		t.Fatal(err)
	}
	if err = s.AddIdentityKey(ctx, identity, "email", address); err != nil {
		t.Fatal(err)
	}
	owner := PersonMultiSendOwner{PersonID: person, ProfileID: GlobalProfile}
	owner.ID, err = s.CreatePersonMultiSend(ctx, owner, "snapshot:fixture", "A shared fixture",
		[]*BroadcastRecipient{
			{AddressRoute: "address:gchat-fixture", Network: "googlechat", FrozenAccountID: account, Name: address, ThreadKey: "email", ProfileID: owner.ProfileID, PersonID: &person},
			{AddressRoute: "address:email-fixture", Network: "imap", FrozenAccountID: "imap:fixture", Name: address, ThreadKey: "email", EmailAddress: address, ProfileID: owner.ProfileID, PersonID: &person},
		})
	if err != nil {
		t.Fatal(err)
	}
	blast, err := s.GetBroadcast(ctx, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	lane := blast.Recipients[0]
	snapshot, done, err := s.readSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	if scope, err := snapshot.PersonMultiSendScope(ctx, person, owner.ProfileID); err != nil || len(scope) != 0 {
		t.Fatalf("initial scope: %v, %v", scope, err)
	}
	conv, _, err := s.EnsureConversation(ctx, "!snapshot:most.local", account, "dm")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.BindPersonMultiSendConversation(ctx, conv, person, account, "dm"); err != nil {
		t.Fatal(err)
	}
	if claimed, err := s.MarkRecipientSending(ctx, lane.ID); err != nil || !claimed {
		t.Fatalf("claim: %t, %v", claimed, err)
	}
	item := &Item{Kind: "message", ConversationID: conv, AccountID: account, NativeID: "snapshot-attempt", FromMe: true,
		TS: now(), SendStatus: "pending", Summary: "A shared fixture"}
	if _, err = db.ExecContext(ctx, `INSERT INTO most_person (id, display_name) VALUES (8, 'Bob Fixture')`); err != nil {
		t.Fatal(err)
	}
	if err = s.SetConversationThreadPerson(ctx, conv, 8); err != nil {
		t.Fatal(err)
	}
	if _, err = s.InsertItem(WithBlastRecipient(ctx, lane.ID), item, false); err == nil {
		t.Fatal("the reviewed person changed after pre-check but the attempt was recorded")
	}
	if stored, err := s.ItemByNativeID(ctx, item.NativeID); err != nil || stored != nil {
		t.Fatalf("rejected attempt left an item: %+v, %v", stored, err)
	}
	if err = s.SetConversationThreadPerson(ctx, conv, person); err != nil {
		t.Fatal(err)
	}
	if _, err = s.InsertItem(WithBlastRecipient(ctx, lane.ID), item, false); err != nil {
		t.Fatal(err)
	}
	stale, err := snapshot.scopedPersonTimeline(ctx, person, owner.ProfileID, TimelineQuery{})
	if err != nil || len(stale) != 1 || stale[0].MultiSend == nil || len(stale[0].MultiSend.Routes) != 2 ||
		stale[0].MultiSend.Routes[0].ConversationID != 0 {
		t.Fatalf("reader saw a partial binding: %+v, %v", stale, err)
	}
	fresh, err := s.ScopedPersonTimeline(ctx, person, owner.ProfileID, TimelineQuery{})
	if err != nil || len(fresh) != 1 || fresh[0].MultiSend == nil || len(fresh[0].MultiSend.Routes) != 2 ||
		fresh[0].MultiSend.Routes[0].ConversationID != conv || len(fresh[0].MultiSend.Routes[0].SourceItemIDs) != 1 {
		t.Fatalf("new snapshot did not show one bubble with both routes: %+v, %v", fresh, err)
	}
	located, err := s.LocatePersonMultiSend(ctx, person, owner.ProfileID, item.ID, TimelineQuery{})
	if err != nil || located == nil || located.ID != owner.ID {
		t.Fatalf("bound source could not be located: %+v, %v", located, err)
	}
	if err = s.FinishSavedRecipient(ctx, lane.ID, nil); err != nil {
		t.Fatal(err)
	}
	if _, err = s.SetItemSendStatus(ctx, item.NativeID, "failed", "fixture provider failure"); err != nil {
		t.Fatal(err)
	}
	if err = s.RetryPersonMultiSendRecipient(ctx, owner.ID, lane.ID, 0); err != nil {
		t.Fatal(err)
	}
	if claimed, err := s.MarkRecipientSending(ctx, lane.ID); err != nil || !claimed {
		t.Fatalf("retry claim: %t, %v", claimed, err)
	}
	alternate, _, err := s.EnsureConversation(ctx, "!alternate:most.local", account, "dm")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.BindPersonMultiSendConversation(ctx, alternate, person, account, "dm"); err != nil {
		t.Fatal(err)
	}
	retry := *item
	retry.ID, retry.ConversationID, retry.NativeID = 0, alternate, "alternate-attempt"
	if _, err := s.InsertItem(WithBlastRecipient(ctx, lane.ID), &retry, false); err == nil {
		t.Fatal("the already bound chat was silently replaced with another same-account chat")
	}
}
