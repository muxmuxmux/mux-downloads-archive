package gmail

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"most/core/sources/gmail/gmailtest"
	"most/core/store"
)

// syncPass runs one sync pass of an account's main mailbox over a fresh connection.
func syncPass(t *testing.T, a *Account) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	c, err := dialAccountIMAP(ctx, a.opts)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Logout()
	if err = a.opts.Auth.LoginIMAP(c); err != nil {
		t.Fatal(err)
	}
	boxes, err := a.listMailboxes(c)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = c.Select(boxes.all, false); err != nil {
		t.Fatal(err)
	}
	return a.sync(ctx, c, false)
}

// failInserts makes storing an email whose native ID contains marker fail, as a database error
// would; quarantine placeholders are let through when allowPlaceholder is set.
func failInserts(t *testing.T, st *store.Store, marker string, allowPlaceholder bool) func() {
	t.Helper()
	cond := fmt.Sprintf("NEW.native_id LIKE '%%%s%%'", marker)
	if allowPlaceholder {
		cond += " AND json_extract(NEW.payload, '$.unreadable') IS NULL"
	}
	if _, err := st.DB.Exec(`CREATE TRIGGER fail_email_insert BEFORE INSERT ON most_item WHEN ` + cond +
		` BEGIN SELECT RAISE(ABORT, 'injected failure'); END`); err != nil {
		t.Fatal(err)
	}
	return func() {
		if _, err := st.DB.Exec(`DROP TRIGGER fail_email_insert`); err != nil {
			t.Fatal(err)
		}
	}
}

func setRetryBackoff(t *testing.T, d time.Duration) {
	old := retryBackoff
	retryBackoff = d
	t.Cleanup(func() { retryBackoff = old })
}

func retryList(t *testing.T, a *Account, key string) map[uint32]*retryEntry {
	t.Helper()
	r := &mailRetry{}
	if _, err := a.opts.Store.SourceStateJSON(context.Background(), a.opts.AccountID, key, r); err != nil {
		t.Fatal(err)
	}
	return r.UIDs
}

func storedPayload(t *testing.T, st *store.Store, nativeID string) *Payload {
	t.Helper()
	it, err := st.ItemByNativeID(context.Background(), nativeID)
	if err != nil {
		t.Fatal(err)
	}
	if it == nil {
		return nil
	}
	p, err := DecodePayload(it.Payload)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestGmailStoreFailureIsRetriedNotSkipped(t *testing.T) {
	setRetryBackoff(t, time.Hour)
	h := newHarness(t, "")
	h.f.Add(&gmailtest.Msg{ThrID: 1, Labels: []string{`\Inbox`}, Raw: mkMail("alice@example.com", me, "", "One", "one@example.com", "", "First")})
	failed := h.f.Add(&gmailtest.Msg{ThrID: 2, Labels: []string{`\Inbox`}, Raw: mkMail("bob@example.com", me, "", "Two", "fail-me@example.com", "", "Second")})
	h.f.Add(&gmailtest.Msg{ThrID: 3, Labels: []string{`\Inbox`}, Raw: mkMail("alice@example.com", me, "", "Three", "three@example.com", "", "Third")})
	restore := failInserts(t, h.st, "fail-me", false)
	if err := syncPass(t, h.acc); err != nil {
		t.Fatalf("a store failure failed the pass: %v", err)
	}
	if storedPayload(t, h.st, h.acc.itemNativeID("one@example.com", "")) == nil ||
		storedPayload(t, h.st, h.acc.itemNativeID("three@example.com", "")) == nil {
		t.Fatal("messages around the failed one were not stored")
	}
	if storedPayload(t, h.st, h.acc.itemNativeID("fail-me@example.com", "")) != nil {
		t.Fatal("the failing message was stored")
	}
	list := retryList(t, h.acc, "mail_retry")
	if e := list[failed]; e == nil || e.Attempts != 1 || e.Class != failStore || len(list) != 1 {
		t.Fatalf("the failed UID is not kept for a retry: %+v", list)
	}
	restore()

	// The backoff has not passed: the message waits, and later mail still arrives.
	h.f.Add(&gmailtest.Msg{ThrID: 4, Labels: []string{`\Inbox`}, Raw: mkMail("alice@example.com", me, "", "Four", "four@example.com", "", "Fourth")})
	if err := syncPass(t, h.acc); err != nil {
		t.Fatal(err)
	}
	if storedPayload(t, h.st, h.acc.itemNativeID("four@example.com", "")) == nil {
		t.Fatal("new mail did not arrive while a retry waited")
	}
	if storedPayload(t, h.st, h.acc.itemNativeID("fail-me@example.com", "")) != nil || len(retryList(t, h.acc, "mail_retry")) != 1 {
		t.Fatal("the retry ignored its backoff")
	}

	// Once due, the retry stores the message and leaves the list.
	r, err := h.acc.loadRetry(context.Background(), "mail_retry", h.acc.uidValidity)
	if err != nil {
		t.Fatal(err)
	}
	r.UIDs[failed].Next = 0
	r.changed = true
	if err = h.acc.saveRetry(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	if err = syncPass(t, h.acc); err != nil {
		t.Fatal(err)
	}
	p := storedPayload(t, h.st, h.acc.itemNativeID("fail-me@example.com", ""))
	if p == nil || p.Unreadable || p.Subject != "Two" || p.UID != failed {
		t.Fatalf("the retry did not store the message: %+v", p)
	}
	if list := retryList(t, h.acc, "mail_retry"); len(list) != 0 {
		t.Fatalf("a stored message stayed on the retry list: %+v", list)
	}
}

func TestGmailMissingBodyIsFetchedAgain(t *testing.T) {
	setRetryBackoff(t, 0)
	h := newHarness(t, "")
	const body = "Lunch on Friday?"
	plain := func(subject, id string) *gmailtest.Msg {
		raw := mkMail("alice@example.com", me, "", subject, id, "", body)
		_, text := splitAt(raw)
		return &gmailtest.Msg{ThrID: 7, Labels: []string{`\Inbox`}, Raw: raw,
			BodyStructure: fmt.Sprintf(`("TEXT" "PLAIN" ("CHARSET" "utf-8") NIL NIL "7BIT" %d 1 NIL NIL NIL)`, len(text))}
	}
	// The batch fetch leaves the body out: the message is fetched again on its own.
	once := h.f.Add(plain("Lunch", "lunch@example.com"))
	h.f.OmitBody(once, 1)
	// The batch and the single fetch both leave it out: a later pass fetches it again.
	twice := h.f.Add(plain("Dinner", "dinner@example.com"))
	h.f.OmitBody(twice, 2)
	if err := syncPass(t, h.acc); err != nil {
		t.Fatal(err)
	}
	if p := storedPayload(t, h.st, h.acc.itemNativeID("lunch@example.com", "")); p == nil || !strings.Contains(p.Text, body) {
		t.Fatalf("a missing body was not fetched again: %+v", p)
	}
	if storedPayload(t, h.st, h.acc.itemNativeID("dinner@example.com", "")) != nil {
		t.Fatal("a message without any body was stored")
	}
	if e := retryList(t, h.acc, "mail_retry")[twice]; e == nil || e.Class != failMissing {
		t.Fatalf("a message without any body was skipped: %+v", e)
	}
	if err := syncPass(t, h.acc); err != nil {
		t.Fatal(err)
	}
	if p := storedPayload(t, h.st, h.acc.itemNativeID("dinner@example.com", "")); p == nil || p.Unreadable || !strings.Contains(p.Text, body) {
		t.Fatalf("the later pass did not fetch the body again: %+v", p)
	}
	if list := retryList(t, h.acc, "mail_retry"); len(list) != 0 {
		t.Fatalf("retry list not cleared: %+v", list)
	}
}

func splitAt(raw []byte) (header, body []byte) {
	if i := strings.Index(string(raw), "\r\n\r\n"); i >= 0 {
		return raw[:i+4], raw[i+4:]
	}
	return raw, nil
}

func newIMAPFixture(t *testing.T) (*Account, *gmailtest.IMAP, *store.Store) {
	t.Helper()
	tlsServer, tlsClient := testMailTLS(t)
	fake := gmailtest.NewTLS(t, exampleLogin, examplePassword, tlsServer)
	st := openStore(t)
	opts := Options{AccountID: "imap:fixture", Address: exampleLogin, Provider: IMAPProvider, IMAPAddr: fake.Addr(),
		Auth: AppPassword{Username: exampleLogin, Password: examplePassword}, Store: st, Blobs: &memBlobs{}, Sink: &testSink{},
		Log: zerolog.Nop(), TLSConfig: tlsClient}
	if err := st.UpsertAccount(context.Background(), &store.Account{ID: opts.AccountID, Kind: "email", Network: IMAPNetwork}); err != nil {
		t.Fatal(err)
	}
	return New(opts), fake, st
}

func TestUnreadableIMAPMessageIsQuarantined(t *testing.T) {
	ctx := context.Background()
	a, fake, st := newIMAPFixture(t)
	fake.Add(&gmailtest.Msg{Raw: mkMail("alice@example.com", exampleLogin, "", "Before", "before@example.com", "", "First")})
	bad := []byte("This line is not a header\r\nFrom: bob@example.com\r\nSubject: Broken\r\n\r\nBody\r\n")
	badUID := fake.Add(&gmailtest.Msg{Raw: bad})
	fake.Add(&gmailtest.Msg{Raw: mkMail("alice@example.com", exampleLogin, "", "After", "after@example.com", "", "Third")})
	if err := syncPass(t, a); err != nil {
		t.Fatalf("an unparseable message failed the pass: %v", err)
	}
	fake.Add(&gmailtest.Msg{Raw: mkMail("alice@example.com", exampleLogin, "", "Later", "later@example.com", "", "Fourth")})
	if err := syncPass(t, a); err != nil {
		t.Fatalf("an unparseable message blocked a later pass: %v", err)
	}
	for _, id := range []string{"before@example.com", "after@example.com", "later@example.com"} {
		if storedPayload(t, st, a.itemNativeID(id, "")) == nil {
			t.Fatalf("%s was not stored past the unreadable message", id)
		}
	}
	nativeID := fmt.Sprintf("imap:fixture/msg/imap-inbox-%d-%d", a.uidValidity, badUID)
	it, err := st.ItemByNativeID(ctx, nativeID)
	if err != nil || it == nil {
		t.Fatalf("no placeholder for the unreadable message: %v", err)
	}
	p, err := DecodePayload(it.Payload)
	if err != nil || !p.Unreadable || p.RawSize != int64(len(bad)) || p.Subject != unreadableTitle ||
		p.UID != badUID || !strings.Contains(p.Text, unreadableTitle) || strings.Contains(p.Text, "Broken") || it.Kind != "email" {
		t.Fatalf("wrong placeholder: %+v, %v", p, err)
	}
	convID, _, err := st.ConversationIDByNativeID(ctx, "imap:fixture/thread/unreadable/INBOX")
	if err != nil || convID != it.ConversationID {
		t.Fatalf("placeholder is not in the mailbox's unreadable conversation: %v", err)
	}
	if conv, err := st.GetConversation(ctx, convID); err != nil || conv.Title != unreadableConv {
		t.Fatalf("wrong unreadable conversation: %+v, %v", conv, err)
	}
	if items, _ := st.ConversationItems(ctx, convID); len(items) != 1 {
		t.Fatalf("the placeholder was stored %d times", len(items))
	}
	if list := retryList(t, a, "mail_retry"); len(list) != 0 {
		t.Fatalf("a permanent failure was put on the retry list: %+v", list)
	}
}

func TestTransientIMAPStoreErrorRetriesWithoutQuarantine(t *testing.T) {
	setRetryBackoff(t, 0)
	a, fake, st := newIMAPFixture(t)
	failed := fake.Add(&gmailtest.Msg{Raw: mkMail("alice@example.com", exampleLogin, "", "Plans", "fail-me@example.com", "", "First")})
	fake.Add(&gmailtest.Msg{Raw: mkMail("bob@example.com", exampleLogin, "", "Other", "other@example.com", "", "Second")})
	restore := failInserts(t, st, "fail-me", true)
	for pass := 1; pass <= 2; pass++ {
		if err := syncPass(t, a); err != nil {
			t.Fatalf("pass %d: a transient store error failed the pass: %v", pass, err)
		}
		if storedPayload(t, st, a.itemNativeID("fail-me@example.com", "")) != nil {
			t.Fatalf("pass %d: the failing message was quarantined or stored", pass)
		}
		if e := retryList(t, a, "mail_retry")[failed]; e == nil || e.Attempts != pass || e.Class != failStore {
			t.Fatalf("pass %d: wrong retry entry: %+v", pass, e)
		}
	}
	if storedPayload(t, st, a.itemNativeID("other@example.com", "")) == nil {
		t.Fatal("a later message was blocked by a transient failure")
	}
	restore()
	if err := syncPass(t, a); err != nil {
		t.Fatal(err)
	}
	if p := storedPayload(t, st, a.itemNativeID("fail-me@example.com", "")); p == nil || p.Unreadable || p.Subject != "Plans" {
		t.Fatalf("the retry did not store the message itself: %+v", p)
	}
}

func TestPersistentStoreFailureIsQuarantinedAfterBoundedAttempts(t *testing.T) {
	setRetryBackoff(t, 0)
	a, fake, st := newIMAPFixture(t)
	failed := fake.Add(&gmailtest.Msg{Raw: mkMail("alice@example.com", exampleLogin, "", "Plans", "fail-me@example.com", "", "First")})
	failInserts(t, st, "fail-me", true)
	for pass := 1; pass < maxStoreAttempts; pass++ {
		if err := syncPass(t, a); err != nil {
			t.Fatal(err)
		}
		if storedPayload(t, st, a.itemNativeID("fail-me@example.com", "")) != nil {
			t.Fatalf("quarantined after %d attempts", pass)
		}
	}
	if err := syncPass(t, a); err != nil {
		t.Fatal(err)
	}
	p := storedPayload(t, st, a.itemNativeID("fail-me@example.com", ""))
	if p == nil || !p.Unreadable || p.UID != failed {
		t.Fatalf("not quarantined after %d attempts: %+v", maxStoreAttempts, p)
	}
	if list := retryList(t, a, "mail_retry"); len(list) != 0 {
		t.Fatalf("a quarantined message stayed on the retry list: %+v", list)
	}
}

func TestRetryDelayIsBounded(t *testing.T) {
	setRetryBackoff(t, time.Minute)
	for attempts, want := range map[int]time.Duration{1: time.Minute, 2: 4 * time.Minute, 3: 16 * time.Minute, 4: time.Hour, 9: time.Hour} {
		if got := retryDelay(attempts); got != want {
			t.Fatalf("retryDelay(%d) = %v, want %v", attempts, got, want)
		}
	}
}
