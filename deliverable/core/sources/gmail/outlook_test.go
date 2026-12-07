package gmail

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"most/core/sources/gmail/gmailtest"
	"most/core/store"
)

// Outlook over plain IMAP (email.md, Outlook), against a local fake Outlook server only.

const (
	outlookMe    = "me.test@outlook.com"
	outlookToken = "access-token-1"
)

// fakeTokens is a TokenSource: Token(false) returns the current token, Token(true) moves on to the
// next one, and err (when set) is what every call returns.
type fakeTokens struct {
	mu     sync.Mutex
	tokens []string
	i      int
	fresh  int
	err    error
}

func (f *fakeTokens) Token(fresh bool) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return "", f.err
	}
	if fresh {
		f.fresh++
		if f.i < len(f.tokens)-1 {
			f.i++
		}
	}
	return f.tokens[f.i], nil
}

func newOutlookHarness(t *testing.T, smtpAddr string, tokens *fakeTokens) *harness {
	h := &harness{t: t, st: openStore(t), f: gmailtest.NewOutlook(t, outlookMe, outlookToken), sink: &testSink{}, syncs: make(chan struct{}, 64)}
	id := "outlook:" + outlookMe
	if err := h.st.UpsertAccount(context.Background(), &store.Account{ID: id, Kind: "email", Network: "outlook", LoginID: outlookMe, RemoteName: outlookMe}); err != nil {
		t.Fatal(err)
	}
	if tokens == nil {
		tokens = &fakeTokens{tokens: []string{outlookToken}}
	}
	h.acc = New(Options{
		AccountID: id, Address: outlookMe, Auth: OAuth{Username: outlookMe, Tokens: tokens}, Store: h.st, Blobs: &memBlobs{},
		Sink: h.sink, Log: zerolog.Nop(), IMAPAddr: h.f.Addr(), SMTPAddr: smtpAddr, Plain: true, Provider: OutlookProvider,
	})
	h.acc.synced = func() { h.syncs <- struct{}{} }
	return h
}

func (h *harness) convOf(nativeID string) *store.Conversation {
	h.t.Helper()
	it, err := h.st.ItemByNativeID(context.Background(), h.acc.itemNativeID(nativeID, ""))
	if err != nil || it == nil {
		h.t.Fatalf("no item %s: %v", nativeID, err)
	}
	c, err := h.st.GetConversation(context.Background(), it.ConversationID)
	if err != nil || c == nil {
		h.t.Fatalf("no conversation of %s: %v", nativeID, err)
	}
	return c
}

func mkReply(from, to, subject, msgID string, refs []string, body string) []byte {
	var b strings.Builder
	b.WriteString("From: " + from + "\r\nTo: " + to + "\r\nSubject: " + subject + "\r\nMessage-ID: <" + msgID + ">\r\n")
	b.WriteString("Date: Mon, 16 Nov 2026 11:00:00 +0000\r\n")
	if len(refs) > 0 {
		b.WriteString("In-Reply-To: <" + refs[len(refs)-1] + ">\r\nReferences:")
		for i, r := range refs {
			if i > 0 {
				b.WriteString("\r\n")
			}
			b.WriteString(" <" + r + ">")
		}
		b.WriteString("\r\n")
	}
	b.WriteString("MIME-Version: 1.0\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n" + body + "\r\n")
	return []byte(b.String())
}

func TestOutlookThreadsFromHeadersAndSentItems(t *testing.T) {
	ctx := context.Background()
	h := newOutlookHarness(t, "", nil)
	f := h.f
	f.Add(&gmailtest.Msg{Raw: mkMail(`"Alice A" <alice@example.com>`, outlookMe, "", "Picnic", "p1@example.com", "", "Saturday?")})
	// Bob's reply carries a folded, two-entry References header.
	f.Add(&gmailtest.Msg{Raw: mkReply("bob@example.com", outlookMe, "Re: Picnic", "p3@example.com", []string{"p1@example.com", "p2@outlook.com"}, "Count me in")})
	f.Add(&gmailtest.Msg{Raw: mkMail("news@shop.example", outlookMe, "", "Deals", "n1@shop.example", "", "Deals!")})
	// The user's own answer, sent from another Outlook app, is only in Sent Items.
	f.AddSent(&gmailtest.Msg{Flags: []string{`\Seen`}, Raw: mkReply(outlookMe, "alice@example.com", "Re: Picnic", "p2@outlook.com", []string{"p1@example.com"}, "Yes, at noon")})
	h.run()
	h.waitSync()
	waitFor(t, "Sent Items read", func() bool {
		it, _ := h.st.ItemByNativeID(ctx, h.acc.itemNativeID("p2@outlook.com", ""))
		return it != nil
	})

	conv := h.convOf("p1@example.com")
	items := h.items(conv.ID)
	if len(items) != 3 || conv.Title != "Picnic" || conv.UnreadCount != 2 || conv.Archived {
		t.Fatalf("picnic thread: %+v, %d items", conv, len(items))
	}
	if c := h.convOf("n1@shop.example"); c.ID == conv.ID {
		t.Fatal("an unrelated email joined the thread")
	}
	var sent *store.Item
	for _, it := range items {
		p, _ := DecodePayload(it.Payload)
		if p.GmThrID != "" || p.GmMsgID != "" {
			t.Fatalf("Gmail fields on an Outlook email: %+v", p)
		}
		if p.MessageID == "p2@outlook.com" {
			sent = it
			if !it.FromMe || p.UID != 0 || !slices.Equal(p.Labels, []string{`\Sent`}) {
				t.Fatalf("sent copy: from_me=%v %+v", it.FromMe, p)
			}
		} else if p.UID == 0 || !slices.Equal(p.Labels, []string{`\Inbox`}) {
			t.Fatalf("inbox email: %+v", p)
		}
	}
	if sent == nil {
		t.Fatal("the sent copy is not in the thread")
	}
	var n int
	_ = h.st.DB.QueryRow(`SELECT COUNT(*) FROM most_identity WHERE network = 'outlook' AND native_id = 'alice@example.com'`).Scan(&n)
	if n != 1 {
		t.Fatalf("alice is not an outlook identity (%d)", n)
	}

	// Push: a reply that names only the root joins the same thread and notifies.
	<-f.Idling
	f.Add(&gmailtest.Msg{Raw: mkReply("alice@example.com", outlookMe, "Re: Picnic", "p4@example.com", []string{"p1@example.com"}, "Great")})
	waitFor(t, "pushed reply", func() bool { return len(h.items(conv.ID)) == 4 })
	it, _ := h.st.ItemByNativeID(ctx, h.acc.itemNativeID("p4@example.com", ""))
	// The item is in the store before the source tells the sink about it: wait for the sink's
	// record, then check what it was told.
	var notified, told bool
	waitFor(t, "the sink told of the reply", func() bool {
		h.sink.mu.Lock()
		defer h.sink.mu.Unlock()
		notified, told = h.sink.notified[it.NativeID]
		return told
	})
	if !notified {
		t.Fatal("a new Inbox email notifies")
	}
}

func TestOutlookActionsAndLeavingTheInbox(t *testing.T) {
	ctx := context.Background()
	h := newOutlookHarness(t, "", nil)
	f := h.f
	a := f.Add(&gmailtest.Msg{Raw: mkMail("alice@example.com", outlookMe, "", "Tickets", "t1@example.com", "", "Two tickets")})
	f.Add(&gmailtest.Msg{Raw: mkMail("bob@example.com", outlookMe, "", "Lunch", "l1@example.com", "", "Noon?")})
	h.run()
	h.waitSync()
	tickets := h.convOf("t1@example.com")

	if got := h.acc.Actions(); slices.Contains(got, ActionLabel) || slices.Contains(got, ActionInbox) || !slices.Contains(got, ActionArchive) {
		t.Fatalf("Outlook actions: %v", got)
	}
	if err := h.acc.Action(ctx, tickets.ID, 0, ActionLabel, "Projects"); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("labels on Outlook: %v", err)
	}
	if len(h.acc.Labels()) != 0 {
		t.Fatalf("Outlook folders offered as labels: %v", h.acc.Labels())
	}

	// Star sets Outlook's flag; Archive moves to the Archive folder.
	<-f.Idling
	if err := h.acc.Action(ctx, tickets.ID, 0, ActionStar, ""); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "flag stored", func() bool { return hasFlag(f.FlagsOf(a), `\Flagged`) })
	if err := h.acc.Action(ctx, tickets.ID, 0, ActionArchive, ""); err != nil {
		t.Fatal(err)
	}
	if c := h.convOf("t1@example.com"); !c.Archived {
		t.Fatal("archived in most at once")
	}
	waitFor(t, "moved to Archive", func() bool { return slices.Contains(f.Moved(), itoa(a)+" Archive") })

	// Moved out of the Inbox elsewhere: kept, as archived.
	lunch := h.convOf("l1@example.com")
	var lunchUID uint32
	for _, m := range f.Inbox() {
		if strings.Contains(string(m.Raw), "l1@example.com") {
			lunchUID = m.UID
		}
	}
	<-f.Idling
	f.Expunge(lunchUID)
	waitFor(t, "left the inbox", func() bool { return h.convOf("l1@example.com").Archived })
	if items := h.items(lunch.ID); len(items) != 1 {
		t.Fatalf("an email that left the Inbox was deleted: %d items", len(items))
	}
	it, _ := h.st.ItemByNativeID(ctx, h.acc.itemNativeID("l1@example.com", ""))
	if p, _ := DecodePayload(it.Payload); p.UID != 0 || slices.Contains(p.Labels, `\Inbox`) {
		t.Fatalf("left the inbox: %+v", p)
	}
}

func itoa(n uint32) string { return strconv.FormatUint(uint64(n), 10) }

func TestOutlookReplyOverSMTPWithXOAUTH2(t *testing.T) {
	ctx := context.Background()
	s := newFakeSMTP(t)
	s.xoauth = [2]string{outlookMe, outlookToken}
	h := newOutlookHarness(t, s.addr, nil)
	h.f.Add(&gmailtest.Msg{Raw: mkMail(`"Alice A" <alice@example.com>`, outlookMe, "", "Keys", "k1@example.com", "", "Who has the keys?")})
	h.run()
	h.waitSync()
	conv := h.convOf("k1@example.com")
	it, err := h.acc.Reply(ctx, conv.ID, "I do.")
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "sent", func() bool {
		cur, _ := h.st.ItemByNativeID(ctx, it.NativeID)
		return cur != nil && cur.SendStatus == "sent"
	})
	s.mu.Lock()
	got := s.got[0]
	s.mu.Unlock()
	if got.from != outlookMe || !strings.Contains(got.data, "In-Reply-To: <k1@example.com>") {
		t.Fatalf("reply %s:\n%s", got.from, got.data)
	}
	// Outlook files the sent message in Sent Items; at the next full pass it is not stored twice.
	p, _ := DecodePayload(it.Payload)
	h.f.AddSent(&gmailtest.Msg{Flags: []string{`\Seen`}, Raw: mkReply(outlookMe, "alice@example.com", "Re: Keys", p.MessageID, []string{"k1@example.com"}, "I do.")})
	h.f.Drop() // reconnect: a full pass reads Sent Items
	h.waitSync()
	time.Sleep(200 * time.Millisecond)
	if n := len(h.items(conv.ID)); n != 2 {
		t.Fatalf("the sent copy was stored twice: %d items", n)
	}

	// A new email sent from most keeps its own conversation, which replies join.
	out, err := h.acc.SendNew(ctx, []Address{{Addr: "bob@example.com"}}, nil, "Plans", "Dinner?")
	if err != nil {
		t.Fatal(err)
	}
	op, _ := DecodePayload(out.Payload)
	<-h.f.Idling
	h.f.Add(&gmailtest.Msg{Raw: mkReply("bob@example.com", outlookMe, "Re: Plans", "r1@example.com", []string{op.MessageID}, "Sure")})
	waitFor(t, "reply joins the new email", func() bool { return len(h.items(out.ConversationID)) == 2 })
}

func TestOutlookTokenRenewalAndRejection(t *testing.T) {
	// An expired access token is refused once; a fresh one gets in.
	tokens := &fakeTokens{tokens: []string{"expired-token", outlookToken}}
	h := newOutlookHarness(t, "", tokens)
	h.f.Add(&gmailtest.Msg{Raw: mkMail("alice@example.com", outlookMe, "", "Hi", "h1@example.com", "", "Hi")})
	h.run()
	h.waitSync()
	if auths := h.f.Auths(); len(auths) != 2 || auths[0] != "expired-token" || auths[1] != outlookToken {
		t.Fatalf("auths %v", auths)
	}

	// A refused refresh token turns the account red and is not retried in a loop.
	h2 := newOutlookHarness(t, "", &fakeTokens{tokens: []string{"x"}, err: errors.Join(ErrBadCredentials, errors.New("invalid_grant"))})
	h2.run()
	waitFor(t, "bad credentials", func() bool {
		h2.sink.mu.Lock()
		defer h2.sink.mu.Unlock()
		return len(h2.sink.states) > 0 && h2.sink.states[len(h2.sink.states)-1] == "BAD_CREDENTIALS"
	})

	// An unreachable token endpoint is temporary.
	h3 := newOutlookHarness(t, "", &fakeTokens{tokens: []string{"x"}, err: errors.Join(ErrAuthUnavailable, errors.New("dial tcp: timeout"))})
	h3.run()
	waitFor(t, "transient", func() bool {
		h3.sink.mu.Lock()
		defer h3.sink.mu.Unlock()
		return slices.Contains(h3.sink.states, "TRANSIENT_DISCONNECT")
	})
	h3.sink.mu.Lock()
	defer h3.sink.mu.Unlock()
	if slices.Contains(h3.sink.states, "BAD_CREDENTIALS") {
		t.Fatal("an unreachable token endpoint is not a rejected login")
	}
}

func TestOutlookVerifyAndDrafts(t *testing.T) {
	f := gmailtest.NewOutlook(t, outlookMe, outlookToken)
	opts := Options{Auth: OAuth{Username: outlookMe, Tokens: &fakeTokens{tokens: []string{"wrong"}}}, IMAPAddr: f.Addr(), Plain: true, Provider: OutlookProvider}
	if err := Verify(opts); !errors.Is(err, ErrBadCredentials) {
		t.Fatalf("want bad credentials, got %v", err)
	}
	opts.Auth = OAuth{Username: outlookMe, Tokens: &fakeTokens{tokens: []string{outlookToken}}}
	if err := Verify(opts); err != nil {
		t.Fatal(err)
	}
	acc := New(opts)
	if acc.SyncsDrafts() {
		t.Fatal("Outlook drafts stay on the device")
	}
	if _, _, err := acc.ListDrafts(context.Background()); !errors.Is(err, ErrNoDraftSync) {
		t.Fatalf("drafts: %v", err)
	}
}

func TestThreadKey(t *testing.T) {
	root := threadKey([]string{"a@x", "b@x"}, "b@x", "c@x")
	if root == "" || root != threadKey([]string{"<A@X>"}, "", "z@x") || root != threadKey(nil, "a@x", "q@x") || root != threadKey(nil, "", "a@x") {
		t.Fatal("the thread key is the root's, case-insensitively")
	}
	if threadKey(nil, "", "") != "" || threadKey(nil, "", "d@x") == root {
		t.Fatal("thread keys")
	}
}
