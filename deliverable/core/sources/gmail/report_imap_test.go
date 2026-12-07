package gmail

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/emersion/go-imap"
	"github.com/rs/zerolog"

	"most/core/sources/gmail/gmailtest"
	"most/core/store"
)

const genericID = "imap:fixture"

// newGenericHarness runs a generic IMAP account against a plain IMAP fake set up by configure.
func newGenericHarness(t *testing.T, configure func(*gmailtest.IMAP)) *harness {
	t.Helper()
	tlsServer, tlsClient := testMailTLS(t)
	h := &harness{t: t, st: openStore(t), f: gmailtest.NewGeneric(t, exampleLogin, examplePassword, tlsServer), sink: &testSink{}, syncs: make(chan struct{}, 64)}
	configure(h.f)
	if err := h.st.UpsertAccount(context.Background(), &store.Account{ID: genericID, Kind: "email", Network: IMAPNetwork}); err != nil {
		t.Fatal(err)
	}
	h.acc = New(Options{AccountID: genericID, Address: exampleLogin, Provider: IMAPProvider, IMAPAddr: h.f.Addr(),
		Auth: AppPassword{Username: exampleLogin, Password: examplePassword}, Store: h.st, Blobs: &memBlobs{}, Sink: h.sink,
		Log: zerolog.Nop(), TLSConfig: tlsClient})
	h.acc.synced = func() { h.syncs <- struct{}{} }
	return h
}

// plansThread adds Alice's two-message reply chain and Bob's unrelated email, syncs, and returns the
// chain's first stored email.
func plansThread(t *testing.T, h *harness) (uids [3]uint32, first *store.Item) {
	t.Helper()
	uids[0] = h.f.Add(&gmailtest.Msg{Raw: mkMail("alice@example.com", exampleLogin, "", "Plans", "plans-1@example.com", "", "Root")})
	uids[1] = h.f.Add(&gmailtest.Msg{Raw: mkMail("alice@example.com", exampleLogin, "", "Re: Plans", "plans-2@example.com", "plans-1@example.com", "Reply")})
	uids[2] = h.f.Add(&gmailtest.Msg{Raw: mkMail("bob@example.com", exampleLogin, "", "Books", "books-1@example.com", "", "Other")})
	h.run()
	h.waitSync()
	return uids, addedBy(t, h.sink, "plans-1@example.com")
}

func inboxUIDs(f *gmailtest.IMAP) []uint32 {
	var out []uint32
	for _, m := range f.Inbox() {
		out = append(out, m.UID)
	}
	return out
}

func folderSubjects(f *gmailtest.IMAP, name string) []string {
	var out []string
	for _, m := range f.Folder(name) {
		out = append(out, headerValueOf(m.Raw, "Message-ID"))
	}
	return out
}

func headerValueOf(raw []byte, key string) string {
	for _, line := range strings.Split(string(raw), "\r\n") {
		if k, v, ok := strings.Cut(line, ":"); ok && strings.EqualFold(k, key) {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func TestGenericIMAPSpamMovesTheThreadToSpecialUseJunkAndNotSpamRestoresIt(t *testing.T) {
	ctx := context.Background()
	h := newGenericHarness(t, func(f *gmailtest.IMAP) { f.SpecialUse = true })
	uids, first := plansThread(t, h)
	p, _ := DecodePayload(first.Payload)
	opts := h.acc.ReportMailActions(ctx, first, p)
	if !opts.Spam || opts.SpamRoute != RouteServer || opts.ArchiveRoute != RouteServer || opts.Hide || opts.ThreadSize != 2 {
		t.Fatalf("SPECIAL-USE server options: %+v", opts)
	}
	applied, detail, err := h.acc.ApplyReportMailAction(ctx, first, ActionSpam)
	if err != nil || !applied || detail != "Moved to Junk on the server" {
		t.Fatalf("spam: %v %q", err, detail)
	}
	if got := folderSubjects(h.f, "Junk"); len(got) != 2 {
		t.Fatalf("Junk holds %v", got)
	}
	if got := inboxUIDs(h.f); !slices.Equal(got, []uint32{uids[2]}) {
		t.Fatalf("Inbox after spam: %v", got)
	}
	if len(h.items(first.ConversationID)) != 0 {
		t.Fatal("the thread moved to Junk is still stored")
	}
	mark, _ := ReportedState(ctx, h.st, genericID, first.ID, first.ConversationID)
	if mark == nil || mark.State != "spam" || mark.MessageID != "plans-1@example.com" {
		t.Fatalf("the move was not remembered: %+v", mark)
	}
	if !h.acc.JunkHolds(ctx, mark.MessageID) || h.acc.JunkHolds(ctx, "books-1@example.com") {
		t.Fatal("the Junk check did not find exactly the reported email")
	}
	if applied, err := h.acc.RestoreFromJunk(ctx, first.ID, mark.MessageID); !applied || err != nil {
		t.Fatalf("not spam: %v", err)
	}
	if got := folderSubjects(h.f, "Junk"); len(got) != 1 {
		t.Fatalf("Junk after Not spam: %v", got)
	}
	back := false
	for _, m := range h.f.Inbox() {
		back = back || headerValueOf(m.Raw, "Message-ID") == "<plans-1@example.com>"
	}
	if !back {
		t.Fatal("Not spam did not move the email back to the Inbox")
	}
	if m, _ := ReportedState(ctx, h.st, genericID, first.ID, first.ConversationID); m != nil {
		t.Fatal("the Spam record outlived Not spam")
	}
}

func TestGenericIMAPArchiveWithoutMoveUsesUIDExpunge(t *testing.T) {
	ctx := context.Background()
	h := newGenericHarness(t, func(f *gmailtest.IMAP) { f.SpecialUse, f.NoMove, f.UIDPlus = true, true, true })
	uids, first := plansThread(t, h)
	applied, detail, err := h.acc.ApplyReportMailAction(ctx, first, ActionArchive)
	if err != nil || !applied || detail != "Moved to Archive on the server" {
		t.Fatalf("archive: %v %q", err, detail)
	}
	if got := folderSubjects(h.f, "Archive"); len(got) != 2 {
		t.Fatalf("Archive holds %v", got)
	}
	if got := inboxUIDs(h.f); !slices.Equal(got, []uint32{uids[2]}) {
		t.Fatalf("Inbox after archive: %v", got)
	}
	if ex := h.f.Expunges(); len(ex) != 1 || !strings.HasPrefix(ex[0], "UID EXPUNGE ") {
		t.Fatalf("expected one UID EXPUNGE, got %v", ex)
	}
	conv, _ := h.st.GetConversation(ctx, first.ConversationID)
	if conv == nil || !conv.Archived || len(h.items(first.ConversationID)) != 2 {
		t.Fatal("archive should keep the local thread, out of the Inbox")
	}
	books := addedBy(t, h.sink, "books-1@example.com")
	if other, _ := h.st.GetConversation(ctx, books.ConversationID); other == nil || other.Archived {
		t.Fatal("archive changed another thread")
	}
}

func TestGenericIMAPWithoutMoveOrUIDPlusExpungesOnlyWhenSafe(t *testing.T) {
	ctx := context.Background()
	h := newGenericHarness(t, func(f *gmailtest.IMAP) { f.SpecialUse, f.NoMove = true, true })
	uids, first := plansThread(t, h)
	// Another client marked Bob's email deleted: a plain EXPUNGE would remove it too.
	h.f.SetFlagsQuietly(uids[2], imap.DeletedFlag)
	applied, _, err := h.acc.ApplyReportMailAction(ctx, first, ActionSpam)
	if applied || !errors.Is(err, errOtherDeleted) || len(h.f.Folder("Junk")) != 0 || len(h.f.Expunges()) != 0 {
		t.Fatalf("an unsafe EXPUNGE was not refused before copying: %v", err)
	}
	if conv, _ := h.st.GetConversation(ctx, first.ConversationID); conv == nil || conv.Archived {
		t.Fatal("a refused move kept the thread out of the Inbox")
	}
	h.f.SetFlagsQuietly(uids[2])
	applied, detail, err := h.acc.ApplyReportMailAction(ctx, first, ActionSpam)
	if err != nil || !applied || detail != "Moved to Junk on the server" {
		t.Fatalf("spam: %v", err)
	}
	if ex := h.f.Expunges(); !slices.Equal(ex, []string{"EXPUNGE"}) || len(h.f.Folder("Junk")) != 2 ||
		!slices.Equal(inboxUIDs(h.f), []uint32{uids[2]}) {
		t.Fatalf("COPY and EXPUNGE fallback: expunges %v, inbox %v", ex, inboxUIDs(h.f))
	}
}

func TestGenericIMAPWithoutSpecialUseHidesInMuxOnly(t *testing.T) {
	ctx := context.Background()
	h := newGenericHarness(t, func(f *gmailtest.IMAP) {})
	uids, first := plansThread(t, h)
	p, _ := DecodePayload(first.Payload)
	opts := h.acc.ReportMailActions(ctx, first, p)
	if !opts.Spam || opts.SpamRoute != RouteLocal || opts.ArchiveRoute != RouteLocal {
		t.Fatalf("a server without SPECIAL-USE must not guess folders by name: %+v", opts)
	}
	applied, detail, err := h.acc.ApplyReportMailAction(ctx, first, ActionSpam)
	if err != nil || !applied || detail != "Hidden in mux: this server has no Junk folder" {
		t.Fatalf("local fallback: %v %q", err, detail)
	}
	if len(h.f.Folder("Junk")) != 0 || len(h.f.Inbox()) != 3 || len(h.f.Moved()) != 0 {
		t.Fatal("the local fallback changed the server")
	}
	conv, _ := h.st.GetConversation(ctx, first.ConversationID)
	if conv == nil || !conv.Archived || len(h.items(first.ConversationID)) != 2 {
		t.Fatal("the thread should leave the mux Inbox and stay stored")
	}
	_ = uids
}

func TestGmailNotSpamMovesTheEmailBackFromSpam(t *testing.T) {
	ctx := context.Background()
	h, first, _ := gmailThreads(t)
	if applied, _, err := h.acc.ApplyReportMailAction(ctx, first, ActionSpam); !applied || err != nil {
		t.Fatalf("spam: %v", err)
	}
	if len(h.f.Folder("[Gmail]/Spam")) != 2 {
		t.Fatal("the thread is not in Spam")
	}
	if !h.acc.JunkHolds(ctx, "offer-1@example.com") {
		t.Fatal("Spam does not show the reported email")
	}
	if applied, err := h.acc.RestoreFromJunk(ctx, first.ID, "offer-1@example.com"); !applied || err != nil {
		t.Fatalf("not spam: %v", err)
	}
	restored := false
	for _, m := range h.f.Inbox() {
		if headerValueOf(m.Raw, "Message-ID") == "<offer-1@example.com>" && slices.Contains(m.Labels, `\Inbox`) {
			restored = true
		}
	}
	if !restored || len(h.f.Folder("[Gmail]/Spam")) != 1 || h.acc.JunkHolds(ctx, "offer-1@example.com") {
		t.Fatal("Not spam did not move exactly the email back to the Inbox")
	}
}
