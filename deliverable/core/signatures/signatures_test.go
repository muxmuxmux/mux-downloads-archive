package signatures

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"

	_ "github.com/mattn/go-sqlite3"

	"most/core/mailtext"
	"most/core/people"
	"most/core/sources/gmail"
	"most/core/store"
)

// Every fixture is fictional (Alice, Bob, Carol, example.com, +1 613 555 01xx).

const acct = "gmail:alice@example.com"

type fixture struct {
	t    *testing.T
	ctx  context.Context
	st   *store.Store
	conv int64
	n    int
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	people.SetDefaultRegion("CA")
	db, err := sql.Open("sqlite3", "file:"+filepath.Join(t.TempDir(), "most.db")+"?_foreign_keys=on&_txlock=immediate&_busy_timeout=5000")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	st := store.New(db)
	ctx := context.Background()
	if err = st.Upgrade(ctx); err != nil {
		t.Fatal(err)
	}
	if err = st.UpsertAccount(ctx, &store.Account{ID: acct, Kind: "email", Network: "gmail", LoginID: "alice@example.com"}); err != nil {
		t.Fatal(err)
	}
	conv, _, err := st.EnsureConversation(ctx, "thread1", acct, "email_thread")
	if err != nil {
		t.Fatal(err)
	}
	return &fixture{t: t, ctx: ctx, st: st, conv: conv}
}

func (f *fixture) identity(network, native string, keys ...[2]string) int64 {
	f.t.Helper()
	id, _, err := f.st.EnsureIdentity(f.ctx, network, native, "")
	if err != nil {
		f.t.Fatal(err)
	}
	for _, k := range keys {
		if err = f.st.AddIdentityKey(f.ctx, id, k[0], k[1]); err != nil {
			f.t.Fatal(err)
		}
	}
	return id
}

// email stores one email; fromMe emails go to "to".
func (f *fixture) email(from gmail.Address, to string, fromMe bool, text string) {
	f.t.Helper()
	f.n++
	p := gmail.Payload{MessageID: fmt.Sprintf("<m%d@example.com>", f.n), Subject: "Plans", From: from, Text: text}
	payload, _ := json.Marshal(p)
	it := &store.Item{AccountID: acct, ConversationID: f.conv, Kind: "email", NativeID: p.MessageID, FromMe: fromMe,
		TS: int64(1000 + f.n), Summary: "Plans", Payload: payload}
	sender := f.identity("gmail", people.NormalizeEmail(from.Addr), [2]string{"email", people.NormalizeEmail(from.Addr)})
	it.SenderIdentityID = &sender
	if _, err := f.st.InsertItem(f.ctx, it, false); err != nil {
		f.t.Fatal(err)
	}
	if to != "" {
		rcpt := f.identity("gmail", to, [2]string{"email", to})
		if err := f.st.AddItemIdentity(f.ctx, it.ID, rcpt, "to"); err != nil {
			f.t.Fatal(err)
		}
	}
}

var (
	alice = gmail.Address{Name: "Alice Example", Addr: "alice@example.com"}
	bob   = gmail.Address{Name: "Bob Builder", Addr: "bob@example.com"}
	carol = gmail.Address{Name: "Carol Example", Addr: "carol@example.net"}
)

const bobSig = "\n\nBest regards,\nBob Builder\nSite Manager | Example Builders Inc.\nM: +1 613 555 0142\nwww.examplebuilders.com\n123 Main Street, Ottawa, ON K1A 0B1\n"

func (f *fixture) pass(e *Engine) *Result {
	f.t.Helper()
	res, err := e.Pass(f.ctx, true, 100)
	if err != nil {
		f.t.Fatal(err)
	}
	return res
}

func (f *fixture) suggestions(e *Engine, addr string) map[string]*Suggestion {
	f.t.Helper()
	list, err := e.ForAddresses(f.ctx, []string{addr})
	if err != nil {
		f.t.Fatal(err)
	}
	out := map[string]*Suggestion{}
	for _, s := range list {
		out[s.Type+"|"+s.Value] = s
	}
	return out
}

func (f *fixture) person(identity int64) int64 {
	f.t.Helper()
	pid, _, _, err := f.st.PersonOfIdentity(f.ctx, identity)
	if err != nil {
		f.t.Fatal(err)
	}
	return pid
}

// TestSignatureFeedsPeople: repeated signatures become suggestions with evidence, and a mobile
// number seen in three of them links the sender to the WhatsApp identity with that number.
func TestSignatureFeedsPeople(t *testing.T) {
	f := newFixture(t)
	e := &Engine{St: f.st}
	f.email(alice, "bob@example.com", true, "Hi Bob, can you come Monday?")
	wa := f.identity("whatsapp", "16135550142@s.whatsapp.net", [2]string{"phone", "+16135550142"})
	f.email(bob, "", false, "Monday works for the delivery."+bobSig)
	f.pass(e)
	s := f.suggestions(e, "bob@example.com")
	if s["title|Site Manager"] == nil || s["company|Example Builders Inc."] == nil || s["phone|+16135550142"] == nil ||
		s["website|examplebuilders.com"] == nil || s["location|123 Main Street, Ottawa, ON K1A 0B1"] == nil {
		t.Fatalf("suggestions after one email: %v", keys(s))
	}
	if s["phone|+16135550142"].Linked || s["phone|+16135550142"].Evidence != "From their email signature, seen in 1 email" {
		t.Errorf("one email: %+v", s["phone|+16135550142"])
	}
	first := s["phone|+16135550142"].Confidence
	f.email(bob, "", false, "The crane is booked."+bobSig)
	f.email(bob, "", false, "Invoice attached, thanks again."+bobSig)
	res := f.pass(e)
	if !res.Identities {
		t.Fatal("three signatures made no identity")
	}
	s = f.suggestions(e, "bob@example.com")
	ph := s["phone|+16135550142"]
	if ph == nil || !ph.Linked || ph.Emails != 3 || ph.Confidence <= first || ph.Evidence != "From their email signature, seen in 3 emails" {
		t.Fatalf("after three: %+v", ph)
	}
	if _, err := people.NewEngine(f.st).Recompute(f.ctx); err != nil {
		t.Fatal(err)
	}
	bobID := f.identity("gmail", "bob@example.com")
	if f.person(bobID) == 0 || f.person(bobID) != f.person(wa) {
		t.Errorf("bob's email and the WhatsApp number are not one person")
	}

	// Not right removes the link.
	changed, err := e.Decide(f.ctx, "bob@example.com", mailtext.FieldPhone, "+16135550142", "rejected")
	if err != nil || !changed {
		t.Fatalf("reject: %v %v", changed, err)
	}
	if s = f.suggestions(e, "bob@example.com"); s["phone|+16135550142"] != nil {
		t.Error("rejected phone still suggested")
	}
	if _, err = people.NewEngine(f.st).Recompute(f.ctx); err != nil {
		t.Fatal(err)
	}
	if f.person(bobID) == f.person(wa) {
		t.Error("rejected phone still links")
	}

	// Turning it off deletes what was read; the decision stays.
	if _, err = e.SetOn(f.ctx, false); err != nil {
		t.Fatal(err)
	}
	var n int
	_ = f.st.DB.QueryRow(`SELECT COUNT(*) FROM most_signature_field`).Scan(&n)
	if n != 0 {
		t.Errorf("%d fields kept after off", n)
	}
	_ = f.st.DB.QueryRow(`SELECT COUNT(*) FROM most_signature_decision`).Scan(&n)
	if n != 1 {
		t.Errorf("%d decisions after off", n)
	}
}

// TestQuotedSignatureIsNotTheSenders: Carol quotes Bob's email; Bob's signature never becomes
// Carol's.
func TestQuotedSignatureIsNotTheSenders(t *testing.T) {
	f := newFixture(t)
	e := &Engine{St: f.st}
	f.email(alice, "carol@example.net", true, "Hi Carol")
	for i := 0; i < 3; i++ {
		f.email(carol, "", false, "Forwarding Bob's note, see below.\n\nCarol\n\nOn Mon, 2 Mar 2026 at 09:00, Bob Builder <bob@example.com> wrote:\n> Monday works."+
			"\n> Best regards,\n> Bob Builder\n> M: +1 613 555 0142\n")
	}
	f.pass(e)
	for k := range f.suggestions(e, "carol@example.net") {
		if k == "phone|+16135550142" {
			t.Error("Bob's quoted number given to Carol")
		}
	}
}

// TestSharedNumberNeverLinks: a switchboard number in two senders' signatures is only suggested.
func TestSharedNumberNeverLinks(t *testing.T) {
	f := newFixture(t)
	e := &Engine{St: f.st}
	f.email(alice, "bob@example.com", true, "Hi")
	f.email(alice, "carol@example.net", true, "Hi")
	for i := 0; i < 3; i++ {
		f.email(bob, "", false, fmt.Sprintf("Note %d about the site.", i)+bobSig)
		f.email(carol, "", false, fmt.Sprintf("Update %d from the office.", i)+"\n\nKind regards,\nCarol Example\nM: +1 613 555 0142\n")
	}
	f.pass(e)
	var n int
	_ = f.st.DB.QueryRow(`SELECT COUNT(*) FROM most_identity WHERE network = ?`, Network).Scan(&n)
	if n != 0 {
		t.Errorf("%d identities from a shared number", n)
	}
}

// TestNoIdentityWithoutCorrespondence: someone the user never wrote to gets suggestions only.
func TestNoIdentityWithoutCorrespondence(t *testing.T) {
	f := newFixture(t)
	e := &Engine{St: f.st}
	for i := 0; i < 4; i++ {
		f.email(bob, "", false, fmt.Sprintf("Note %d about the site.", i)+bobSig)
	}
	f.pass(e)
	if s := f.suggestions(e, "bob@example.com"); s["phone|+16135550142"] == nil || s["phone|+16135550142"].Linked {
		t.Errorf("suggestion %+v", s["phone|+16135550142"])
	}
	// Link by the user makes it a key.
	if changed, err := e.Decide(f.ctx, "bob@example.com", mailtext.FieldPhone, "+16135550142", "accepted"); err != nil || !changed {
		t.Fatalf("accept: %v %v", changed, err)
	}
	if s := f.suggestions(e, "bob@example.com"); !s["phone|+16135550142"].Linked {
		t.Error("accepted phone not linked")
	}
}

// TestPassIsIncrementalAndBackfills: the first pass starts at the newest email and reads history
// only when backfill is allowed; later emails are read without it.
func TestPassIsIncrementalAndBackfills(t *testing.T) {
	f := newFixture(t)
	e := &Engine{St: f.st}
	f.email(bob, "", false, "Old one."+bobSig)
	f.email(bob, "", false, "Older one."+bobSig)
	res, err := e.Pass(f.ctx, false, 10)
	if err != nil || res.Read != 0 || !res.More {
		t.Fatalf("no backfill: %+v %v", res, err)
	}
	f.email(bob, "", false, "New one."+bobSig)
	if res, _ = e.Pass(f.ctx, false, 10); res.Read != 1 {
		t.Errorf("new mail read %d", res.Read)
	}
	if res, _ = e.Pass(f.ctx, true, 10); res.Read != 2 || res.More {
		t.Errorf("backfill %+v", res)
	}
	if e.BackfillLeft(f.ctx) {
		t.Error("backfill left after it finished")
	}
	if res, _ = e.Pass(f.ctx, true, 10); res.Read != 0 {
		t.Errorf("read again %+v", res)
	}
	var messages int
	_ = f.st.DB.QueryRow(`SELECT messages FROM most_signature_sender WHERE address = 'bob@example.com'`).Scan(&messages)
	if messages != 3 {
		t.Errorf("messages %d, want 3", messages)
	}
}

func keys(m map[string]*Suggestion) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}
