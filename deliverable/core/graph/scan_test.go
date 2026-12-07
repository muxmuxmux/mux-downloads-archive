package graph

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"most/core/store"
)

// msg adds a message in a conversation with members; from is the sender's identity anchor, or ""
// for the user.
func (f *fixture) msg(conv string, members []string, from, body string, ts time.Time) {
	f.t.Helper()
	_ = f.st.UpsertAccount(f.ctx, &store.Account{ID: "whatsapp:1", Kind: "chat", Network: "whatsapp"})
	kind := "dm"
	if len(members) > 1 {
		kind = "group"
	}
	cid, _, err := f.st.EnsureConversation(f.ctx, conv, "whatsapp:1", kind)
	if err != nil {
		f.t.Fatal(err)
	}
	for _, a := range members {
		network, native, _ := strings.Cut(a, "/")
		id, _, _ := f.st.EnsureIdentity(f.ctx, network, native, "")
		_ = f.st.AddConversationIdentity(f.ctx, cid, id)
	}
	f.conv++
	it := &store.Item{AccountID: "whatsapp:1", ConversationID: cid, Kind: "message", NativeID: fmt.Sprintf("m%d", f.conv),
		TS: ts.UnixMilli(), Summary: body, FromMe: from == ""}
	b, _ := json.Marshal(map[string]string{"body": body, "msgtype": "m.text"})
	it.Payload = b
	if from != "" {
		network, native, _ := strings.Cut(from, "/")
		id, _, _ := f.st.EnsureIdentity(f.ctx, network, native, "")
		it.SenderIdentityID = &id
	}
	if _, err = f.st.InsertItem(f.ctx, it, false); err != nil {
		f.t.Fatal(err)
	}
}

// mail adds an email from an address with a subject.
func (f *fixture) mail(fromAddr, subject, text string, ts time.Time) {
	f.t.Helper()
	_ = f.st.UpsertAccount(f.ctx, &store.Account{ID: "gmail:1", Kind: "email", Network: "gmail"})
	f.conv++
	cid, _, _ := f.st.EnsureConversation(f.ctx, fmt.Sprintf("t%d", f.conv), "gmail:1", "email_thread")
	b, _ := json.Marshal(map[string]any{"subject": subject, "text": text, "from": map[string]string{"addr": fromAddr}})
	sender, _, _ := f.st.EnsureIdentity(f.ctx, "email", fromAddr, "")
	it := &store.Item{AccountID: "gmail:1", ConversationID: cid, Kind: "email", NativeID: fmt.Sprintf("e%d", f.conv),
		TS: ts.UnixMilli(), Summary: subject, Payload: b, SenderIdentityID: &sender}
	if _, err := f.st.InsertItem(f.ctx, it, false); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) scan() {
	f.t.Helper()
	for i := 0; i < 5; i++ {
		if _, err := f.g.ScanPass(f.ctx); err != nil {
			f.t.Fatal(err)
		}
	}
}

func (f *fixture) recent() []Card {
	for _, s := range f.today().Sections {
		if s.ID == "recently" {
			return s.Cards
		}
	}
	return nil
}

func TestScanPassContinuesAfterOneSourceFails(t *testing.T) {
	f := newFixture(t)
	f.person("Alice Example", "engaged", "whatsapp/alice", "email/alice@example.com")
	day := f.now.Add(-48 * time.Hour)
	f.msg("dm-alice", []string{"whatsapp/alice"}, "whatsapp/alice", "I moved to Lisbon", day)
	f.mail("alice@example.com", "News", "I moved to Vienna", day)
	f.on()
	for _, source := range []string{SourceTextMessages, SourceTextEmail} {
		if err := f.g.SetSourceOn(f.ctx, source, true); err != nil {
			t.Fatal(err)
		}
	}
	db, err := f.g.conn(true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`CREATE TRIGGER test_failed_message_scan BEFORE INSERT ON g_observation
		WHEN NEW.source = 'text.messages' BEGIN SELECT RAISE(ABORT, 'synthetic scan failure'); END`); err != nil {
		t.Fatal(err)
	}
	learned, err := f.g.ScanPass(f.ctx)
	if !learned || err == nil || !strings.Contains(err.Error(), SourceTextMessages) {
		t.Fatalf("expected a successful email scan and the message scan failure: learned=%t, err=%v", learned, err)
	}
	if cursor, err := metaGet(f.ctx, db, "scan/"+SourceTextMessages); err != nil || cursor != "" {
		t.Fatalf("failed source advanced its cursor: %q, %v", cursor, err)
	}
	if cursor, err := metaGet(f.ctx, db, "scan/"+SourceTextEmail); err != nil || cursor == "" {
		t.Fatalf("independent source did not advance: %q, %v", cursor, err)
	}
}

// TestFactsFromText: off by default; on, a move, a new job and a wedding are found in the other
// person's messages, not in a big group; Not right removes one and it is never found again.
func TestFactsFromText(t *testing.T) {
	f := newFixture(t)
	ana := f.person("Ana Novak", "engaged", "whatsapp/ana")
	var big []string
	for i := 0; i < 15; i++ {
		big = append(big, fmt.Sprintf("whatsapp/g%d", i))
	}
	day := f.now.Add(-48 * time.Hour)
	f.msg("dm-ana", []string{"whatsapp/ana"}, "whatsapp/ana", "Big news: I just moved to Lisbon last month!", day)
	f.msg("dm-ana", []string{"whatsapp/ana"}, "whatsapp/ana", "and I started at Stripe on Monday", day.Add(time.Minute))
	f.msg("dm-ana", []string{"whatsapp/ana"}, "whatsapp/ana", "Also... we got married!", day.Add(2*time.Minute))
	f.msg("dm-ana", []string{"whatsapp/ana"}, "", "I moved to Paris", day.Add(3*time.Minute)) // the user's own: ignored
	f.msg("big", append(big, "whatsapp/ana"), "whatsapp/ana", "I moved to Vienna", day.Add(4*time.Minute))
	f.on()
	_ = f.g.SetSourceOn(f.ctx, SourceTextMessages, false)
	f.scan()
	if n := len(f.recent()); n != 0 {
		t.Fatalf("read text while the source is off: %d", n)
	}
	if err := f.g.SetSourceOn(f.ctx, SourceTextMessages, true); err != nil {
		t.Fatal(err)
	}
	f.scan()
	got := map[string]Card{}
	for _, c := range f.recent() {
		got[c.Line] = c
	}
	if len(got) != 3 {
		t.Fatalf("recent %+v", f.recent())
	}
	moved, ok := got["Moved to Lisbon"]
	if !ok || moved.Person.ID != ana || moved.Source != "From their message" || !strings.Contains(moved.Why[0].Note, "moved to Lisbon") {
		t.Fatalf("moved %+v", moved)
	}
	if _, ok = got["Started at Stripe"]; !ok {
		t.Fatalf("job %+v", got)
	}
	if _, ok = got["Got married"]; !ok {
		t.Fatalf("married %+v", got)
	}
	// It is a moment in the thread and a line on the row, never a lift.
	dec, _ := f.g.Decorate(f.ctx)
	if len(dec) != 1 || dec[0].Lift {
		t.Fatalf("decorate %+v", dec)
	}
	if err := f.g.Act(f.ctx, moved.Key, "reject", 0); err != nil {
		t.Fatal(err)
	}
	if _, ok := lines(f.recent())["Moved to Lisbon"]; ok {
		t.Fatal("rejected fact still shows")
	}
	// Reading everything again never finds it again.
	if err := f.g.Forget(f.ctx, SourceTextMessages); err != nil {
		t.Fatal(err)
	}
	f.scan()
	if _, ok := lines(f.recent())["Moved to Lisbon"]; ok {
		t.Fatal("rejected fact found again")
	}
	if len(f.recent()) != 2 {
		t.Fatalf("after re-read %+v", f.recent())
	}
}

func lines(cs []Card) map[string]Card {
	out := map[string]Card{}
	for _, c := range cs {
		out[c.Line] = c
	}
	return out
}

// TestBirthdayFromWishes: wishing someone happy birthday on the same day two years running gives
// a birthday card.
func TestBirthdayFromWishes(t *testing.T) {
	f := newFixture(t)
	f.person("Ben Kral", "engaged", "whatsapp/ben")
	for _, y := range []int{2024, 2025} {
		f.msg("dm-ben", []string{"whatsapp/ben"}, "", "Happy birthday Ben!", time.Date(y, 11, 25, 10, 0, 0, 0, f.loc))
	}
	f.on()
	_ = f.g.SetSourceOn(f.ctx, SourceTextMessages, true)
	f.scan()
	cards := f.cards(KindBirthday)
	if len(cards) != 1 || cards[0].Day != "2026-11-25" || cards[0].Source != "From their message" {
		t.Fatalf("birthday %+v", cards)
	}
}

// TestNetworkEmailsAndStatuses: LinkedIn and Instagram emails become pointers on an exact unique
// name; an unknown name is skipped; a WhatsApp status is a pointer to WhatsApp.
func TestNetworkEmailsAndStatuses(t *testing.T) {
	f := newFixture(t)
	dave := f.person("Dave Smith", "engaged", "whatsapp/dave")
	f.person("Eva Green", "engaged", "whatsapp/eva")
	f.person("Eva Green", "engaged", "whatsapp/eva2") // two Eva Greens: ambiguous
	day := f.now.Add(-24 * time.Hour)
	f.mail("notifications-noreply@linkedin.com", "Congratulate Dave Smith on starting a new position as CTO at Acme", "", day)
	f.mail("no-reply@mail.instagram.com", "Eva Green added to their story", "", day)
	f.mail("no-reply@mail.instagram.com", "Nobody Known posted", "", day)
	if err := f.st.UpsertAccount(f.ctx, &store.Account{ID: "whatsapp:1", Kind: "chat", Network: "whatsapp"}); err != nil {
		t.Fatal(err)
	}
	feed, _, err := f.st.EnsureConversation(f.ctx, "fixture-story-feed", "whatsapp:1", store.KindStoryFeed)
	if err != nil {
		t.Fatal(err)
	}
	sender, _, err := f.st.EnsureIdentity(f.ctx, "whatsapp", "dave", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.st.InsertItem(f.ctx, &store.Item{AccountID: "whatsapp:1", ConversationID: feed, Kind: store.KindStory,
		NativeID: "fixture-status", SenderIdentityID: &sender, TS: f.now.Add(-time.Hour).UnixMilli(),
		Payload: json.RawMessage(`{"msgtype":"m.text","body":"My holiday photo"}`)}, false); err != nil {
		t.Fatal(err)
	}
	f.msg("ordinary-status@broadcast", []string{"whatsapp/dave"}, "whatsapp/dave", "Ordinary chat", day)
	f.on()
	_ = f.g.SetSourceOn(f.ctx, SourceNetworkMail, true)
	_ = f.g.SetSourceOn(f.ctx, SourceStatus, true)
	f.scan()
	got := lines(f.recent())
	job, ok := got["New position: CTO at Acme"]
	if !ok || job.Person.ID != dave || job.PointerURL != "https://www.linkedin.com/notifications/" || job.Source != "From LinkedIn's email" {
		t.Fatalf("job %+v / %+v", job, got)
	}
	st, ok := got["Posted a status"]
	if !ok || st.PointerURL != "whatsapp://" || strings.Contains(fmt.Sprint(st.Why), "holiday") {
		t.Fatalf("status %+v", st)
	}
	if len(got) != 2 {
		t.Fatalf("recent %+v", got)
	}
}

// TestEventEmails: a Luma registration is the user's; Facebook's "is going to" names a person.
func TestEventEmails(t *testing.T) {
	f := newFixture(t)
	adam := f.person("Adam Roe", "engaged", "whatsapp/adam")
	day := f.now.Add(-24 * time.Hour)
	f.mail("hello@lu.ma", "You're registered for Web Summit Afterparty", "", day)
	f.mail("notification@facebookmail.com", "Adam Roe is going to Web Summit Afterparty", "", day)
	f.on()
	_ = f.g.SetSourceOn(f.ctx, SourceEventMail, true)
	f.scan()
	got := lines(f.recent())
	if c, ok := got["Going to Web Summit Afterparty"]; !ok || c.Person.ID != adam {
		t.Fatalf("recent %+v", got)
	}
	db, _ := f.g.conn(true)
	var n int
	_ = db.QueryRow(`SELECT COUNT(*) FROM g_claim c JOIN g_entity e ON e.id = c.subject WHERE e.key = ? AND c.predicate = 'attends'`, SelfAnchor).Scan(&n)
	if n != 1 {
		t.Fatalf("own registration claims %d", n)
	}
}
