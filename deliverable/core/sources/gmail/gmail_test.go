package gmail

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emersion/go-sasl"
	"github.com/emersion/go-smtp"
	_ "github.com/mattn/go-sqlite3"
	"github.com/rs/zerolog"

	"most/core/sources/gmail/gmailtest"
	"most/core/store"
)

const (
	me      = "me.test@gmail.com"
	appPass = "abcdefghijklmnop"
)

func openStore(t *testing.T) *store.Store {
	t.Helper()
	db, err := sql.Open("sqlite3", "file:"+filepath.Join(t.TempDir(), "most.db")+"?_foreign_keys=on&_txlock=immediate&_busy_timeout=5000")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	s := store.New(db)
	if err = s.Upgrade(context.Background()); err != nil {
		t.Fatal(err)
	}
	return s
}

type testSink struct {
	mu       sync.Mutex
	added    []*store.Item
	notified map[string]bool
	states   []string
}

func (s *testSink) ItemAdded(_ context.Context, it *store.Item, notify bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.added = append(s.added, it)
	if s.notified == nil {
		s.notified = map[string]bool{}
	}
	s.notified[it.NativeID] = notify
}
func (s *testSink) ItemChanged(context.Context, int64, string) {}
func (s *testSink) ConversationChanged(context.Context, int64) {}
func (s *testSink) ConversationRemoved(context.Context, int64) {}
func (s *testSink) AccountState(_ context.Context, _ string, state, _ string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.states = append(s.states, state)
}

type memBlobs struct {
	mu sync.Mutex
	m  map[string][]byte
}

func (b *memBlobs) Put(data []byte) (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.m == nil {
		b.m = map[string][]byte{}
	}
	k := fmt.Sprintf("blob%d", len(b.m))
	b.m[k] = data
	return k, nil
}

func mkMail(from, to, cc, subject, msgID, inReplyTo, body string) []byte {
	var b strings.Builder
	fmt.Fprintf(&b, "From: %s\r\nTo: %s\r\n", from, to)
	if cc != "" {
		fmt.Fprintf(&b, "Cc: %s\r\n", cc)
	}
	fmt.Fprintf(&b, "Subject: %s\r\nMessage-ID: <%s>\r\nDate: Mon, 16 Nov 2026 10:00:00 +0000\r\n", subject, msgID)
	if inReplyTo != "" {
		fmt.Fprintf(&b, "In-Reply-To: <%s>\r\nReferences: <%s>\r\n", inReplyTo, inReplyTo)
	}
	b.WriteString("MIME-Version: 1.0\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n")
	b.WriteString(strings.ReplaceAll(body, "\n", "\r\n"))
	return []byte(b.String())
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

type harness struct {
	t     *testing.T
	st    *store.Store
	f     *gmailtest.IMAP
	sink  *testSink
	acc   *Account
	syncs chan struct{}
}

func newHarness(t *testing.T, smtpAddr string) *harness {
	h := &harness{t: t, st: openStore(t), f: gmailtest.New(t, me, appPass), sink: &testSink{}, syncs: make(chan struct{}, 64)}
	if err := h.st.UpsertAccount(context.Background(), &store.Account{ID: AccountID(me), Kind: "email", Network: Network, LoginID: me, RemoteName: me}); err != nil {
		t.Fatal(err)
	}
	h.acc = New(Options{
		Address: me, Auth: AppPassword{Username: me, Password: appPass}, Store: h.st, Blobs: &memBlobs{},
		Sink: h.sink, Log: zerolog.Nop(), IMAPAddr: h.f.Addr(), SMTPAddr: smtpAddr, Plain: true,
	})
	h.acc.synced = func() { h.syncs <- struct{}{} }
	return h
}

func (h *harness) run() {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { h.acc.Run(ctx); close(done) }()
	h.t.Cleanup(func() { cancel(); <-done })
}

func (h *harness) waitSync() {
	h.t.Helper()
	select {
	case <-h.syncs:
	case <-time.After(10 * time.Second):
		h.t.Fatal("no sync")
	}
}

func (h *harness) conv(thrid uint64) *store.Conversation {
	h.t.Helper()
	id, _, err := h.st.ConversationIDByNativeID(context.Background(), AccountID(me)+fmt.Sprintf("/thread/%d", thrid))
	if err != nil || id == 0 {
		h.t.Fatalf("no conversation for thread %d: %v", thrid, err)
	}
	c, err := h.st.GetConversation(context.Background(), id)
	if err != nil {
		h.t.Fatal(err)
	}
	return c
}

func (h *harness) items(convID int64) []*store.Item {
	items, err := h.st.ConversationItems(context.Background(), convID)
	if err != nil {
		h.t.Fatal(err)
	}
	return items
}

func TestSyncThreadsPushAndSeen(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t, "")
	f := h.f
	f.Add(&gmailtest.Msg{ThrID: 1, Labels: []string{`\Inbox`}, Raw: mkMail(`"Nadja B" <nadja@example.com>`, me, "marta@example.com", "Christmas plans", "a1@example.com", "",
		"Shall we meet on the 24th?\n\n-- \nNadja")})
	mine := f.Add(&gmailtest.Msg{ThrID: 1, Labels: []string{`\Sent`}, Flags: []string{`\Seen`}, Raw: mkMail(me, "nadja@example.com", "", "Re: Christmas plans", "a2@gmail.com", "a1@example.com",
		"Yes!\n\nOn Mon, Nov 16, 2026 at 10:00 AM Nadja B <nadja@example.com> wrote:\n> Shall we meet on the 24th?")})
	f.Add(&gmailtest.Msg{ThrID: 2, Labels: []string{`\Important`}, Raw: mkMail(`News <news@shop.example>`, me, "", "Weekly deals", "n1@shop.example", "", "Deals!")})
	_ = mine
	h.run()
	h.waitSync()

	a := h.conv(1)
	if a.Kind != "email_thread" || a.Title != "Christmas plans" || a.UnreadCount != 1 || a.Archived {
		t.Fatalf("thread 1: %+v", a)
	}
	items := h.items(a.ID)
	if len(items) != 2 || items[0].FromMe || !items[1].FromMe {
		t.Fatalf("thread 1 items: %+v", items)
	}
	p, _ := DecodePayload(items[0].Payload)
	if p.Text != "Shall we meet on the 24th?" || p.From.Addr != "nadja@example.com" || len(p.Cc) != 1 || p.GmThrID != "1" || p.Seen {
		t.Fatalf("payload 1: %+v", p)
	}
	if items[0].BlobRef == "" {
		t.Fatal("raw MIME not kept")
	}
	p2, _ := DecodePayload(items[1].Payload)
	if p2.Text != "Yes!" || !strings.Contains(p2.Quoted, "24th") {
		t.Fatalf("reply not stripped: %q / %q", p2.Text, p2.Quoted)
	}
	if b := h.conv(2); !b.Archived || b.Title != "Weekly deals" {
		t.Fatalf("newsletter outside the inbox should be archived: %+v", b)
	}
	// Participants are gmail identities with email keys; the account's own address is one too.
	var nadjaID int64
	if err := h.st.DB.QueryRow(`SELECT id FROM most_identity WHERE network = 'gmail' AND native_id = 'nadja@example.com'`).Scan(&nadjaID); err != nil {
		t.Fatal(err)
	}
	if ident, _ := h.st.GetIdentity(ctx, nadjaID); ident.DisplayName != "Nadja B" {
		t.Fatalf("identity name %q", ident.DisplayName)
	}
	if keys, _ := h.st.IdentityKeys(ctx, nadjaID); len(keys) != 1 || keys[0] != [2]string{"email", "nadja@example.com"} {
		t.Fatalf("keys %v", keys)
	}
	var roles int
	_ = h.st.DB.QueryRow(`SELECT COUNT(*) FROM most_item_identity WHERE item_id = ?`, items[0].ID).Scan(&roles)
	if roles != 3 { // from, to (me), cc
		t.Fatalf("item participants: %d", roles)
	}
	h.sink.mu.Lock()
	for _, n := range h.sink.notified {
		if n {
			t.Fatal("the first sync must not notify")
		}
	}
	h.sink.mu.Unlock()

	// Push: a new message while idling arrives without polling and notifies.
	<-f.Idling
	newUID := f.Add(&gmailtest.Msg{ThrID: 1, Labels: []string{`\Inbox`}, Raw: mkMail("nadja@example.com", me, "", "Re: Christmas plans", "a3@example.com", "a2@gmail.com", "Great, see you!")})
	waitFor(t, "pushed message", func() bool { return len(h.items(a.ID)) == 3 })
	waitFor(t, "unread count", func() bool { return h.conv(1).UnreadCount == 2 })
	items = h.items(a.ID)
	if len(items) != 3 || items[2].Summary != "Re: Christmas plans — Great, see you!" {
		t.Fatalf("pushed message missing: %+v", items)
	}
	h.sink.mu.Lock()
	notified := h.sink.notified[items[2].NativeID]
	h.sink.mu.Unlock()
	if !notified {
		t.Fatal("a new unseen message notifies")
	}
	if c := h.conv(1); c.UnreadCount != 2 {
		t.Fatalf("unread %d", c.UnreadCount)
	}

	// Read elsewhere: the flag change pushed during IDLE clears it here.
	<-f.Idling
	f.SetFlags(newUID, `\Seen`)
	waitFor(t, "seen from server", func() bool { return h.conv(1).UnreadCount == 1 })

	// Read here: opening the thread sets \Seen on Gmail.
	if err := h.acc.MarkThreadSeen(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	if c := h.conv(1); c.UnreadCount != 0 {
		t.Fatalf("unread after open: %d", c.UnreadCount)
	}
	first := items[0]
	fp, _ := DecodePayload(first.Payload)
	waitFor(t, `\Seen stored on the server`, func() bool { return hasFlag(f.FlagsOf(fp.UID), `\Seen`) })
}

func TestVerifyRejectsWrongPassword(t *testing.T) {
	f := gmailtest.New(t, me, appPass)
	err := Verify(Options{Auth: AppPassword{Username: me, Password: "wrong"}, IMAPAddr: f.Addr(), Plain: true})
	if !errors.Is(err, ErrBadCredentials) {
		t.Fatalf("want bad credentials, got %v", err)
	}
	if err = Verify(Options{Auth: AppPassword{Username: me, Password: appPass}, IMAPAddr: f.Addr(), Plain: true}); err != nil {
		t.Fatal(err)
	}
}

func TestBadCredentialsStopRetrying(t *testing.T) {
	h := newHarness(t, "")
	h.acc.opts.Auth = AppPassword{Username: me, Password: "wrong"}
	h.run()
	waitFor(t, "bad credentials state", func() bool {
		h.sink.mu.Lock()
		defer h.sink.mu.Unlock()
		return len(h.sink.states) > 0 && h.sink.states[len(h.sink.states)-1] == "BAD_CREDENTIALS"
	})
	time.Sleep(300 * time.Millisecond)
	logins := h.f.Logins()
	if logins != 1 {
		t.Fatalf("a rejected login was retried %d times", logins)
	}
}

// fakeSMTP records the messages submitted to it.
type fakeSMTP struct {
	mu   sync.Mutex
	got  []smtpMsg
	addr string
	// xoauth, when set, makes it Outlook's SMTP: XOAUTH2 with this user and token, not PLAIN.
	xoauth [2]string
}

type smtpMsg struct {
	from string
	to   []string
	data string
}

type smtpSession struct {
	f    *fakeSMTP
	msg  smtpMsg
	auth bool
}

func (s *smtpSession) AuthMechanisms() []string {
	if s.f.xoauth[0] != "" {
		return []string{"XOAUTH2"}
	}
	return []string{sasl.Plain}
}

// xoauthServer checks one XOAUTH2 initial response.
type xoauthServer struct{ s *smtpSession }

func (x xoauthServer) Next(resp []byte) ([]byte, bool, error) {
	want := "user=" + x.s.f.xoauth[0] + "\x01auth=Bearer " + x.s.f.xoauth[1] + "\x01\x01"
	if string(resp) != want {
		return nil, true, errors.New("invalid token")
	}
	x.s.auth = true
	return nil, true, nil
}

func (s *smtpSession) Auth(mech string) (sasl.Server, error) {
	if mech == "XOAUTH2" && s.f.xoauth[0] != "" {
		return xoauthServer{s}, nil
	}
	return sasl.NewPlainServer(func(_, user, pass string) error {
		if user != me || pass != appPass {
			return errors.New("bad credentials")
		}
		s.auth = true
		return nil
	}), nil
}
func (s *smtpSession) Mail(from string, _ *smtp.MailOptions) error {
	if !s.auth {
		return errors.New("auth required")
	}
	s.msg.from = from
	return nil
}
func (s *smtpSession) Rcpt(to string, _ *smtp.RcptOptions) error {
	s.msg.to = append(s.msg.to, to)
	return nil
}
func (s *smtpSession) Data(r io.Reader) error {
	b, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	s.msg.data = string(b)
	s.f.mu.Lock()
	s.f.got = append(s.f.got, s.msg)
	s.f.mu.Unlock()
	return nil
}
func (s *smtpSession) Reset()        { s.msg = smtpMsg{} }
func (s *smtpSession) Logout() error { return nil }

func newFakeSMTP(t *testing.T) *fakeSMTP {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeSMTP{addr: ln.Addr().String()}
	srv := smtp.NewServer(smtp.BackendFunc(func(*smtp.Conn) (smtp.Session, error) { return &smtpSession{f: f}, nil }))
	srv.Domain = "localhost"
	srv.AllowInsecureAuth = true
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return f
}

func TestReplyThreadsOverSMTP(t *testing.T) {
	ctx := context.Background()
	s := newFakeSMTP(t)
	h := newHarness(t, s.addr)
	h.f.Add(&gmailtest.Msg{ThrID: 5, Labels: []string{`\Inbox`}, Raw: mkMail(`"Nadja B" <nadja@example.com>`, me+", marta@example.com", "", "Re: Christmas plans", "b2@example.com", "b1@example.com", "Who brings the tree?")})
	h.run()
	h.waitSync()
	conv := h.conv(5)
	it, err := h.acc.Reply(ctx, conv.ID, "I will.")
	if err != nil {
		t.Fatal(err)
	}
	if it.SendStatus != "pending" || !it.FromMe {
		t.Fatalf("reply item %+v", it)
	}
	waitFor(t, "SMTP delivery", func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return len(s.got) == 1
	})
	s.mu.Lock()
	got := s.got[0]
	s.mu.Unlock()
	if got.from != me || strings.Join(got.to, ",") != "nadja@example.com,marta@example.com" {
		t.Fatalf("envelope %s -> %v", got.from, got.to)
	}
	for _, want := range []string{"Subject: Re: Christmas plans", "In-Reply-To: <b2@example.com>", "References: <b1@example.com> <b2@example.com>", "I will."} {
		if !strings.Contains(got.data, want) {
			t.Fatalf("message lacks %q:\n%s", want, got.data)
		}
	}
	waitFor(t, "sent status", func() bool {
		cur, _ := h.st.ItemByNativeID(ctx, it.NativeID)
		return cur != nil && cur.SendStatus == "sent"
	})
	// Gmail files the sent message in All Mail: it merges into the same item.
	p, _ := DecodePayload(it.Payload)
	<-h.f.Idling
	h.f.Add(&gmailtest.Msg{ThrID: 5, Labels: []string{`\Sent`}, Flags: []string{`\Seen`}, Raw: mkMail(me, "nadja@example.com", "marta@example.com", "Re: Christmas plans", p.MessageID, "b2@example.com", "I will.")})
	waitFor(t, "sent copy merged", func() bool {
		cur, _ := h.st.ItemByNativeID(ctx, it.NativeID)
		cp, _ := DecodePayload(cur.Payload)
		return cp.UID != 0
	})
	if n := len(h.items(conv.ID)); n != 2 {
		t.Fatalf("the sent copy was stored twice: %d items", n)
	}
}

// TestTwoAccounts syncs two Gmail accounts into one store: a message both received is one item per
// account, in each account's own thread, with shared participant identities.
func TestTwoAccounts(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)
	const other = "work.test@gmail.com"
	raw := mkMail("nadja@example.com", me+", "+other, "", "Both of you", "both1@example.com", "", "Hello both")
	var accs []*Account
	for _, addr := range []string{me, other} {
		f := gmailtest.New(t, addr, appPass)
		f.Add(&gmailtest.Msg{ThrID: 77, Labels: []string{`\Inbox`}, Raw: raw})
		if err := st.UpsertAccount(ctx, &store.Account{ID: AccountID(addr), Kind: "email", Network: Network, LoginID: addr}); err != nil {
			t.Fatal(err)
		}
		acc := New(Options{Address: addr, Auth: AppPassword{Username: addr, Password: appPass}, Store: st, Sink: &testSink{},
			Log: zerolog.Nop(), IMAPAddr: f.Addr(), Plain: true})
		accs = append(accs, acc)
		runCtx, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() { acc.Run(runCtx); close(done) }()
		t.Cleanup(func() { cancel(); <-done })
	}
	waitFor(t, "both accounts synced", func() bool {
		var n int
		_ = st.DB.QueryRow(`SELECT COUNT(*) FROM most_item WHERE kind = 'email'`).Scan(&n)
		return n == 2
	})
	var convs, idents int
	_ = st.DB.QueryRow(`SELECT COUNT(DISTINCT conversation_id) FROM most_item`).Scan(&convs)
	_ = st.DB.QueryRow(`SELECT COUNT(*) FROM most_identity WHERE native_id = 'nadja@example.com'`).Scan(&idents)
	if convs != 2 || idents != 1 {
		t.Fatalf("%d conversations, %d sender identities", convs, idents)
	}
	for _, a := range accs {
		var acct string
		_ = st.DB.QueryRow(`SELECT account_id FROM most_conversation WHERE native_id = ?`, a.convNativeID("77")).Scan(&acct)
		if acct != a.ID() {
			t.Fatalf("thread of %s belongs to %q", a.ID(), acct)
		}
	}
}
