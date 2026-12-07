package gmail

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"most/core/sources/gmail/gmailtest"
	"most/core/store"
)

// gmailThreads stores two Gmail threads from Bob: thread 1 with two Inbox messages and thread 2 with
// one, and returns the first email of thread 1.
func gmailThreads(t *testing.T) (h *harness, first *store.Item, uids [3]uint32) {
	t.Helper()
	h = newHarness(t, "127.0.0.1:1")
	uids[0] = h.f.Add(&gmailtest.Msg{ThrID: 1, Labels: []string{`\Inbox`}, Raw: mkMail("bob@example.com", me, "", "Offer", "offer-1@example.com", "", "One")})
	uids[1] = h.f.Add(&gmailtest.Msg{ThrID: 1, Labels: []string{`\Inbox`}, Raw: mkMail("bob@example.com", me, "", "Re: Offer", "offer-2@example.com", "offer-1@example.com", "Two")})
	uids[2] = h.f.Add(&gmailtest.Msg{ThrID: 2, Labels: []string{`\Inbox`}, Raw: mkMail("bob@example.com", me, "", "Lunch", "lunch-1@example.com", "", "Three")})
	h.run()
	h.waitSync()
	items := h.items(h.conv(1).ID)
	if len(items) != 2 {
		t.Fatalf("thread 1 has %d messages", len(items))
	}
	return h, items[0], uids
}

func TestReportGmailArchiveCoversTheProviderThreadOnly(t *testing.T) {
	ctx := context.Background()
	h, first, uids := gmailThreads(t)
	p, err := DecodePayload(first.Payload)
	if err != nil {
		t.Fatal(err)
	}
	opts := h.acc.ReportMailActions(ctx, first, p)
	if !opts.Archive || !opts.Spam || !opts.SpamIncludesArchive || opts.ThreadSize != 2 || opts.Archived || opts.Hide {
		t.Fatalf("thread options: %+v", opts)
	}
	applied, _, err := h.acc.ApplyReportMailAction(ctx, first, ActionArchive)
	if err != nil || !applied {
		t.Fatalf("archive: %v", err)
	}
	for _, uid := range uids[:2] {
		if slices.Contains(h.f.LabelsOf(uid), `\Inbox`) {
			t.Fatalf("message %d of the thread kept the Inbox label", uid)
		}
	}
	if !slices.Contains(h.f.LabelsOf(uids[2]), `\Inbox`) {
		t.Fatal("archive changed another thread")
	}
	if !h.conv(1).Archived || h.conv(2).Archived {
		t.Fatal("only the archived thread should leave the Inbox")
	}
	for _, it := range h.items(h.conv(1).ID) {
		if p, _ := DecodePayload(it.Payload); slices.Contains(p.Labels, `\Inbox`) {
			t.Fatal("a local thread message kept the Inbox label")
		}
	}
	current, _ := h.st.GetItem(ctx, first.ID)
	p, _ = DecodePayload(current.Payload)
	if opts := h.acc.ReportMailActions(ctx, current, p); opts.Archive || !opts.Archived {
		t.Fatalf("an archived thread still offers Archive: %+v", opts)
	}
}

func TestReportGmailSpamMovesTheThreadAndRemembersIt(t *testing.T) {
	ctx := context.Background()
	h, first, uids := gmailThreads(t)
	convID := first.ConversationID
	applied, _, err := h.acc.ApplyReportMailAction(ctx, first, ActionSpam)
	if err != nil || !applied {
		t.Fatalf("spam: %v", err)
	}
	moved := h.f.Moved()
	if len(moved) != 2 || !slices.Contains(moved, itoa(uids[0])+" [Gmail]/Spam") || !slices.Contains(moved, itoa(uids[1])+" [Gmail]/Spam") {
		t.Fatalf("expected the thread's two messages in Spam, got %v", moved)
	}
	if len(h.items(convID)) != 0 || !slices.Contains(h.f.LabelsOf(uids[2]), `\Inbox`) || h.conv(2).Archived {
		t.Fatal("spam should remove exactly the reported thread")
	}
	mark, err := ReportedState(ctx, h.st, AccountID(me), first.ID, convID)
	if err != nil || mark == nil || mark.State != "spam" || mark.Sender != "bob@example.com" {
		t.Fatalf("the Spam move was not remembered: %+v %v", mark, err)
	}
	if other, _ := ReportedState(ctx, h.st, AccountID(me), first.ID, convID+100); other != nil {
		t.Fatal("a record matched another conversation")
	}
	if applied, _, err = h.acc.ApplyReportMailAction(ctx, first, ActionSpam); applied || err == nil || len(h.f.Moved()) != 2 {
		t.Fatal("a replay moved mail again")
	}
}

func TestReportGmailFailureRestoresTheInboxView(t *testing.T) {
	ctx := context.Background()
	h, first, uids := gmailThreads(t)
	// The message left All Mail on the server: nothing is changed and the thread stays in the Inbox.
	h.f.Expunge(uids[0])
	h.f.Expunge(uids[1])
	applied, _, err := h.acc.ApplyReportMailAction(ctx, first, ActionArchive)
	if applied || err == nil {
		t.Fatal("archive of a vanished thread was reported as applied")
	}
	if c, err := h.st.GetConversation(ctx, first.ConversationID); err == nil && c != nil && c.Archived {
		t.Fatal("a failed archive kept the thread out of the Inbox")
	}
}

func TestTrashAndSpamActionsAreRemembered(t *testing.T) {
	ctx := context.Background()
	h, first, _ := gmailThreads(t)
	lunch := h.items(h.conv(2).ID)[0]
	if err := h.acc.Action(ctx, first.ConversationID, 0, ActionDelete, ""); err != nil {
		t.Fatal(err)
	}
	if err := h.acc.Action(ctx, lunch.ConversationID, 0, ActionSpam, ""); err != nil {
		t.Fatal(err)
	}
	if m, _ := ReportedState(ctx, h.st, AccountID(me), first.ID, first.ConversationID); m == nil || m.State != "trash" {
		t.Fatalf("Delete was not remembered: %+v", m)
	}
	if m, _ := ReportedState(ctx, h.st, AccountID(me), lunch.ID, lunch.ConversationID); m == nil || m.State != "spam" {
		t.Fatalf("Report spam was not remembered: %+v", m)
	}
}

func TestGmailArchiveElsewhereSyncsBack(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	h := newHarness(t, "127.0.0.1:1")
	a := h.f.Add(&gmailtest.Msg{ThrID: 5, Labels: []string{`\Inbox`}, Raw: mkMail("bob@example.com", me, "", "Notes", "notes-1@example.com", "", "One")})
	b := h.f.Add(&gmailtest.Msg{ThrID: 5, Labels: []string{`\Inbox`}, Raw: mkMail("bob@example.com", me, "", "Re: Notes", "notes-2@example.com", "notes-1@example.com", "Two")})
	sync := func() {
		t.Helper()
		c, err := dialAccountIMAP(ctx, h.acc.opts)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Logout()
		if err = h.acc.opts.Auth.LoginIMAP(c); err != nil {
			t.Fatal(err)
		}
		if _, err = c.Select("[Gmail]/All Mail", false); err != nil {
			t.Fatal(err)
		}
		if err = h.acc.sync(ctx, c, true); err != nil {
			t.Fatal(err)
		}
	}
	sync()
	if h.conv(5).Archived {
		t.Fatal("an Inbox thread started archived")
	}
	h.f.SetLabels(a)
	h.f.SetLabels(b, `\Important`)
	sync()
	if !h.conv(5).Archived {
		t.Fatal("a thread archived in another client stayed in the mux Inbox")
	}
}

func TestReportOutlookArchiveMovesTheThreadsInboxMessages(t *testing.T) {
	ctx := context.Background()
	h := newOutlookHarness(t, "127.0.0.1:1", nil)
	root := h.f.Add(&gmailtest.Msg{Raw: mkMail("alice@example.com", outlookMe, "", "Picnic", "picnic-1@example.com", "", "Saturday?")})
	reply := h.f.Add(&gmailtest.Msg{Raw: mkReply("alice@example.com", outlookMe, "Re: Picnic", "picnic-2@example.com", []string{"picnic-1@example.com"}, "Or Sunday")})
	other := h.f.Add(&gmailtest.Msg{Raw: mkMail("alice@example.com", outlookMe, "", "Books", "books-1@example.com", "", "Hello")})
	h.run()
	h.waitSync()
	conv := h.convOf("picnic-1@example.com")
	items := h.items(conv.ID)
	if len(items) != 2 || h.convOf("books-1@example.com").ID == conv.ID {
		t.Fatal("the reply chain did not form one thread")
	}
	p, _ := DecodePayload(items[1].Payload)
	if opts := h.acc.ReportMailActions(ctx, items[1], p); !opts.Archive || opts.Spam || opts.ThreadSize != 2 {
		t.Fatalf("Outlook thread options: %+v", opts)
	}
	if applied, _, err := h.acc.ApplyReportMailAction(ctx, items[1], ActionArchive); err != nil || !applied {
		t.Fatalf("archive: %v", err)
	}
	moved := h.f.Moved()
	if len(moved) != 2 || !slices.Contains(moved, itoa(root)+" Archive") || !slices.Contains(moved, itoa(reply)+" Archive") ||
		slices.Contains(moved, itoa(other)+" Archive") {
		t.Fatalf("expected exactly the thread's Inbox messages archived, got %v", moved)
	}
	if len(h.items(conv.ID)) != 2 {
		t.Fatal("Outlook archive deleted local messages")
	}
	if !h.convOf("picnic-1@example.com").Archived || h.convOf("books-1@example.com").Archived {
		t.Fatal("only the archived thread should leave the Inbox")
	}
}

// genericIMAP syncs a generic IMAP account once and returns it with its store and sink.
func genericIMAP(t *testing.T, msgs ...[]byte) (*Account, *store.Store, *testSink) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	tlsServer, tlsClient := testMailTLS(t)
	fake := gmailtest.NewTLS(t, exampleLogin, examplePassword, tlsServer)
	st := openStore(t)
	sink := &testSink{}
	opts := Options{AccountID: "imap:fixture", Address: exampleLogin, Provider: IMAPProvider, IMAPAddr: fake.Addr(),
		Auth: AppPassword{Username: exampleLogin, Password: examplePassword}, Store: st, Blobs: &memBlobs{}, Sink: sink,
		Log: zerolog.Nop(), TLSConfig: tlsClient}
	if err := st.UpsertAccount(ctx, &store.Account{ID: opts.AccountID, Kind: "email", Network: IMAPNetwork}); err != nil {
		t.Fatal(err)
	}
	for _, raw := range msgs {
		fake.Add(&gmailtest.Msg{Raw: raw})
	}
	a := New(opts)
	c, err := dialGenericIMAP(ctx, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Logout()
	if err = opts.Auth.LoginIMAP(c); err != nil {
		t.Fatal(err)
	}
	if _, err = c.Select("INBOX", false); err != nil {
		t.Fatal(err)
	}
	if err = a.sync(ctx, c, true); err != nil {
		t.Fatal(err)
	}
	return a, st, sink
}

func addedBy(t *testing.T, sink *testSink, messageID string) *store.Item {
	t.Helper()
	for _, it := range sink.added {
		if p, err := DecodePayload(it.Payload); err == nil && p.MessageID == messageID {
			return it
		}
	}
	t.Fatalf("no stored message %s", messageID)
	return nil
}

func TestGenericIMAPThreadsFollowTheReplyChainThenSubjectAndParticipants(t *testing.T) {
	a, _, sink := genericIMAP(t,
		mkMail("alice@example.com", exampleLogin, "", "Plans", "plans-1@example.com", "", "Root"),
		mkMail("alice@example.com", exampleLogin, "", "Re: Plans", "plans-2@example.com", "plans-1@example.com", "Linked reply"),
		// No linking headers, same subject and participants: the subject fallback joins it.
		mkMail("alice@example.com", exampleLogin, "", "Plans", "plans-3@example.com", "", "Unlinked, same people"),
		// Same subject, other participants: never joined by subject.
		mkMail("bob@example.com", exampleLogin, "", "Plans", "plans-4@example.com", "", "Other people"),
		// Same subject and people, but References name an unknown message: headers win.
		mkMail("alice@example.com", exampleLogin, "", "Plans", "plans-5@example.com", "unknown-root@example.com", "Linked elsewhere"),
	)
	conv := addedBy(t, sink, "plans-1@example.com").ConversationID
	if addedBy(t, sink, "plans-2@example.com").ConversationID != conv {
		t.Fatal("a reply did not join its thread")
	}
	if addedBy(t, sink, "plans-3@example.com").ConversationID != conv {
		t.Fatal("the subject and participants fallback did not join an unlinked message")
	}
	if addedBy(t, sink, "plans-4@example.com").ConversationID == conv {
		t.Fatal("the subject alone joined a message from other participants")
	}
	if addedBy(t, sink, "plans-5@example.com").ConversationID == conv {
		t.Fatal("the subject fallback overrode linking headers")
	}
	first := addedBy(t, sink, "plans-1@example.com")
	p, _ := DecodePayload(first.Payload)
	// Not connected: no server route is known yet, and IMAP has no POP3-style Hide choice.
	if opts := a.ReportMailActions(context.Background(), first, p); opts.Hide || opts.Archive || opts.Spam || opts.ThreadSize != 3 {
		t.Fatalf("generic IMAP report options: %+v", opts)
	}
}

func TestPOP3ReportHidesTheThreadInMuxOnly(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)
	sink := &testSink{}
	opts := Options{AccountID: "pop3:fixture", Address: exampleLogin, Provider: POP3Provider, POP3Addr: "127.0.0.1:1",
		Auth: AppPassword{Username: exampleLogin, Password: examplePassword}, Store: st, Blobs: &memBlobs{}, Sink: sink, Log: zerolog.Nop()}
	if err := st.UpsertAccount(ctx, &store.Account{ID: opts.AccountID, Kind: "email", Network: POP3Network}); err != nil {
		t.Fatal(err)
	}
	a := New(opts)
	store1 := func(key string, raw []byte) int64 {
		convID, err := a.storeMessage(ctx, &meta{msgid: key, labels: []string{inboxLabel}}, raw, false, true, 0)
		if err != nil {
			t.Fatal(err)
		}
		return convID
	}
	plans := store1("pop-1", mkMail("alice@example.com", exampleLogin, "", "Plans", "pop-1@example.com", "", "Root"))
	store1("pop-2", mkMail("alice@example.com", exampleLogin, "", "Re: Plans", "pop-2@example.com", "pop-1@example.com", "Reply"))
	other := store1("pop-3", mkMail("bob@example.com", exampleLogin, "", "Books", "pop-3@example.com", "", "Other"))
	if err := a.finishConversations(ctx, map[int64]bool{plans: true, other: true}); err != nil {
		t.Fatal(err)
	}
	first := addedBy(t, sink, "pop-1@example.com")
	p, _ := DecodePayload(first.Payload)
	got := a.ReportMailActions(ctx, first, p)
	if !got.Hide || got.Archive || got.Spam || got.ThreadSize != 2 {
		t.Fatalf("POP3 report options: %+v", got)
	}
	if applied, _, err := a.ApplyReportMailAction(ctx, first, ActionArchive); applied || err == nil {
		t.Fatal("POP3 claimed a server archive")
	}
	if applied, _, err := a.ApplyReportMailAction(ctx, first, ActionHide); !applied || err != nil {
		t.Fatalf("hide: %v", err)
	}
	conv, _ := st.GetConversation(ctx, plans)
	otherConv, _ := st.GetConversation(ctx, other)
	if conv == nil || !conv.Archived || otherConv == nil || otherConv.Archived {
		t.Fatal("hide should take exactly the thread out of the mux Inbox")
	}
	if len(sink.added) != 3 {
		t.Fatal("hide removed local messages")
	}
	if got := a.ReportMailActions(ctx, first, p); got.Hide || !got.Archived {
		t.Fatalf("a hidden thread still offers Hide: %+v", got)
	}
	// A new message in the thread brings it back.
	store1("pop-4", mkMail("alice@example.com", exampleLogin, "", "Re: Plans", "pop-4@example.com", "pop-2@example.com", "Again"))
	if err := a.finishConversations(ctx, map[int64]bool{plans: true}); err != nil {
		t.Fatal(err)
	}
	if conv, _ = st.GetConversation(ctx, plans); conv.Archived {
		t.Fatal("a new message did not bring the hidden thread back")
	}
}
