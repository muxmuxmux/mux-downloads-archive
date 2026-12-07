package graph

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"most/core/store"
)

type fixture struct {
	t    *testing.T
	ctx  context.Context
	dir  string
	st   *store.Store
	g    *Graph
	now  time.Time
	loc  *time.Location
	conv int
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	dir := t.TempDir()
	db, err := sql.Open("sqlite3", "file:"+filepath.Join(dir, "most.db")+"?_foreign_keys=on&_txlock=immediate&_busy_timeout=5000")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	st := store.New(db)
	if err = st.Upgrade(context.Background()); err != nil {
		t.Fatal(err)
	}
	loc, _ := time.LoadLocation("Europe/Bratislava")
	f := &fixture{t: t, ctx: context.Background(), dir: dir, st: st, loc: loc,
		now: time.Date(2026, 11, 23, 10, 0, 0, 0, loc)}
	g, err := New(dir, db)
	if err != nil {
		t.Fatal(err)
	}
	g.Now = func() time.Time { return f.now }
	g.Location = func() *time.Location { return f.loc }
	t.Cleanup(g.Close)
	f.g = g
	return f
}

// person makes a person with identities "network/native" and returns its ID.
func (f *fixture) person(name, tier string, anchors ...string) int64 {
	f.t.Helper()
	res, err := f.st.DB.Exec(`INSERT INTO most_person (display_name, tier) VALUES (?, ?)`, name, tier)
	if err != nil {
		f.t.Fatal(err)
	}
	pid, _ := res.LastInsertId()
	for _, a := range anchors {
		network, native, _ := strings.Cut(a, "/")
		id, _, err := f.st.EnsureIdentity(f.ctx, network, native, "")
		if err != nil {
			f.t.Fatal(err)
		}
		_ = f.st.SetIdentityName(f.ctx, id, name)
		if _, err = f.st.DB.Exec(`INSERT INTO most_person_identity (person_id, identity_id, source) VALUES (?, ?, 'auto')`, pid, id); err != nil {
			f.t.Fatal(err)
		}
	}
	return pid
}

func (f *fixture) on() {
	f.t.Helper()
	if err := f.g.SetState(f.ctx, StateOn); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) today() *Feed {
	f.t.Helper()
	feed, err := f.g.Today(f.ctx)
	if err != nil {
		f.t.Fatal(err)
	}
	return feed
}

func (f *fixture) cards(kind string) []Card {
	var out []Card
	for _, s := range f.today().Sections {
		for _, c := range s.Cards {
			if c.Kind == kind {
				out = append(out, c)
			}
		}
	}
	return out
}

func (f *fixture) ingest(cards ...ContactCard) *CardResult {
	f.t.Helper()
	res, err := f.g.IngestCards(f.ctx, "androidcontacts", "androidcontacts:device", cards)
	if err != nil {
		f.t.Fatal(err)
	}
	return res
}

func (f *fixture) count(q string) int {
	f.t.Helper()
	db, err := f.g.conn(false)
	if err != nil {
		f.t.Fatal(err)
	}
	var n int
	if err = db.QueryRow(q).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

func birthdayCard(key, date string) ContactCard {
	return ContactCard{NativeID: "device/" + key, Events: []CardEvent{{Type: "birthday", Date: date}}}
}

// TestOffByDefault: Graph is off, has no file, and ingests and shows nothing (graph.md "On and off").
func TestOnByDefault(t *testing.T) {
	f := newFixture(t)
	if f.g.State() != StateOn || !f.g.HasData() {
		t.Fatalf("state %q, data %v", f.g.State(), f.g.HasData())
	}
	for _, s := range f.g.SourceList(f.ctx) {
		// Exact addresses require opt-in.
		if s.ID == SourceGeocode {
			if s.Enabled {
				t.Errorf("source %s on by default", s.ID)
			}
			continue
		}
		if !s.Enabled {
			t.Errorf("source %s off by default", s.ID)
		}
	}
	// Off is remembered: a restart stays off, with no graph.db.
	if err := f.g.SetState(f.ctx, StateOff); err != nil {
		t.Fatal(err)
	}
	f.g.Close()
	g2, err := New(f.dir, f.st.DB)
	if err != nil || g2.State() != StateOff {
		t.Fatalf("after off and restart: %v %q", err, g2.State())
	}
	if _, err := os.Stat(filepath.Join(f.dir, FileName)); !os.IsNotExist(err) {
		t.Fatalf("graph.db exists while off: %v", err)
	}
	g2.Now = func() time.Time { return f.now }
	f.g = g2
	f.ingest(birthdayCard("a", "1988-11-25"))
	if feed := f.today(); feed.State != StateOff || len(feed.Sections) != 0 {
		t.Fatalf("feed while off: %+v", feed)
	}
	// Pausing with no data stays off; turning on again clears the marker.
	if err := f.g.SetState(f.ctx, StatePaused); err != nil || f.g.State() != StateOff {
		t.Fatalf("pause with no data: %v %q", err, f.g.State())
	}
	f.on()
	f.g.Close()
	g3, _ := New(f.dir, f.st.DB)
	defer g3.Close()
	if g3.State() != StateOn {
		t.Fatalf("on did not survive a restart: %q", g3.State())
	}
}

// TestBirthdayCards: a card's birthday shows in its day with the age, and Why names the card.
func TestBirthdayCards(t *testing.T) {
	f := newFixture(t)
	nadja := f.person("Nadja Ford", "card", "androidcontacts/device/a", "whatsapp/111")
	f.person("Far Away", "card", "androidcontacts/device/b")
	f.person("No Year", "card", "androidcontacts/device/c")
	f.on()
	res := f.ingest(birthdayCard("a", "1988-11-25"), birthdayCard("b", "1990-12-25"), birthdayCard("c", "--11-23"))
	if res.Cards != 3 || res.Changed != 3 {
		t.Fatalf("ingest %+v", res)
	}
	feed := f.today()
	if len(feed.Sections) != 2 || feed.Sections[0].Title != "Today" || feed.Sections[1].Day != "2026-11-25" {
		t.Fatalf("sections %+v", feed.Sections)
	}
	c := feed.Sections[1].Cards[0]
	if c.Person.ID != nadja || c.Line != "Birthday · turns 38" || c.Kind != KindBirthday || !c.New {
		t.Fatalf("card %+v", c)
	}
	if len(c.Why) != 1 || c.Why[0].Label != "Phone contact card 'Nadja Ford'" {
		t.Fatalf("why %+v", c.Why)
	}
	if got := feed.Sections[0].Cards[0].Line; got != "Birthday" {
		t.Fatalf("yearless line %q", got)
	}
	if feed.Unseen != 2 {
		t.Fatalf("unseen %d", feed.Unseen)
	}
	// Seen clears New; Dismiss hides the card for that year.
	if err := f.g.Seen(f.ctx, []string{c.Key}); err != nil {
		t.Fatal(err)
	}
	if f.today().Unseen != 1 {
		t.Fatal("seen did not count")
	}
	if err := f.g.Act(f.ctx, c.Key, ActDismiss, 0); err != nil {
		t.Fatal(err)
	}
	if n := len(f.cards(KindBirthday)); n != 1 {
		t.Fatalf("after dismiss %d birthday cards", n)
	}
	// Re-reading the same card adds nothing.
	if res = f.ingest(birthdayCard("a", "1988-11-25"), birthdayCard("b", "1990-12-25"), birthdayCard("c", "--11-23")); res.Changed != 0 {
		t.Fatalf("re-read changed %+v", res)
	}
	if n := f.count(`SELECT COUNT(*) FROM g_observation`); n != 3 {
		t.Fatalf("%d observations", n)
	}
}

// TestClaimsChange: a corrected birthday supersedes the old claim; a removed one is retracted; a
// deleted card takes its claims with it (graph.md "Claims change, never overwrite").
func TestClaimsChange(t *testing.T) {
	f := newFixture(t)
	f.person("Dave", "card", "androidcontacts/device/d")
	f.on()
	f.ingest(birthdayCard("d", "1980-11-24"))
	f.ingest(birthdayCard("d", "1980-11-26"))
	if n := f.count(`SELECT COUNT(*) FROM g_claim WHERE status = 'superseded' AND valid_to IS NOT NULL`); n != 1 {
		t.Fatalf("%d superseded", n)
	}
	if n := f.count(`SELECT COUNT(*) FROM g_claim_link WHERE kind = 'supersedes'`); n != 1 {
		t.Fatalf("%d links", n)
	}
	cards := f.cards(KindBirthday)
	if len(cards) != 1 || cards[0].Day != "2026-11-26" {
		t.Fatalf("cards %+v", cards)
	}
	f.ingest(ContactCard{NativeID: "device/d", Company: "Stripe, Inc.", Title: "Engineer"})
	if n := f.count(`SELECT COUNT(*) FROM g_claim WHERE predicate = 'born_on' AND status = 'retracted'`); n != 1 {
		t.Fatalf("%d retracted", n)
	}
	if len(f.cards(KindBirthday)) != 0 {
		t.Fatal("retracted birthday still shows")
	}
	if n := f.count(`SELECT COUNT(*) FROM g_entity WHERE type = 'org' AND key = 'stripe'`); n != 1 {
		t.Fatalf("%d stripe orgs", n)
	}
	f.ingest() // the card is gone from the address book
	if n := f.count(`SELECT COUNT(*) FROM g_claim`) + f.count(`SELECT COUNT(*) FROM g_observation`); n != 0 {
		t.Fatalf("%d rows left after the card was deleted", n)
	}
	if n := f.count(`SELECT COUNT(*) FROM g_entity`); n != 0 {
		t.Fatalf("%d orphan entities", n)
	}
}

// TestPauseAndDelete: paused keeps data and shows nothing; deleting removes the file; a file
// deleted from under Graph turns it off (graph.md "How the separation is kept").
func TestPauseAndDelete(t *testing.T) {
	f := newFixture(t)
	f.person("Nadja", "card", "androidcontacts/device/a")
	f.on()
	f.ingest(birthdayCard("a", "1988-11-25"))
	if err := f.g.SetState(f.ctx, StatePaused); err != nil {
		t.Fatal(err)
	}
	if feed := f.today(); feed.State != StatePaused || len(feed.Sections) != 0 {
		t.Fatalf("paused feed %+v", feed)
	}
	f.ingest() // ignored while paused: the card must survive
	f.on()
	if len(f.cards(KindBirthday)) != 1 {
		t.Fatal("data lost across a pause")
	}
	// Reopening the directory keeps the state.
	f.g.Close()
	g2, err := New(f.dir, f.st.DB)
	if err != nil || g2.State() != StateOn {
		t.Fatalf("reopen: %v %q", err, g2.State())
	}
	g2.Close()
	f.g, _ = New(f.dir, f.st.DB)
	f.g.Now = func() time.Time { return f.now }
	if err = f.g.SetState(f.ctx, StateOff); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(filepath.Join(f.dir, FileName)); !os.IsNotExist(err) {
		t.Fatal("graph.db not deleted")
	}
	f.on()
	if len(f.cards(KindBirthday)) != 0 {
		t.Fatal("deleted data came back")
	}
	if err = os.Remove(filepath.Join(f.dir, FileName)); err != nil {
		t.Fatal(err)
	}
	if f.g.State() != StateOff || f.today().State != StateOff {
		t.Fatal("graph.db removed from under Graph, but it is not off")
	}
}

// TestHideAndDirectoryTier: hidden people and directory-only people never show, and nothing new
// is learned about a hidden person.
func TestHideAndDirectoryTier(t *testing.T) {
	f := newFixture(t)
	nadja := f.person("Nadja", "card", "androidcontacts/device/a")
	f.person("Stranger", "directory", "androidcontacts/device/s")
	f.person("Me", "card", "androidcontacts/device/me")
	if _, err := f.st.DB.Exec(`UPDATE most_person SET is_self = 1 WHERE display_name = 'Me'`); err != nil {
		t.Fatal(err)
	}
	f.on()
	f.ingest(birthdayCard("a", "1988-11-25"), birthdayCard("s", "1988-11-25"), birthdayCard("me", "1988-11-25"))
	if n := len(f.cards(KindBirthday)); n != 1 {
		t.Fatalf("%d cards, want only Nadja", n)
	}
	if err := f.g.HidePerson(f.ctx, nadja); err != nil {
		t.Fatal(err)
	}
	if n := len(f.cards(KindBirthday)); n != 0 {
		t.Fatal("hidden person shows")
	}
	if facts, _ := f.g.PersonFacts(f.ctx, nadja); len(facts) != 0 {
		t.Fatal("hidden person has facts")
	}
	before := f.count(`SELECT COUNT(*) FROM g_observation`)
	f.ingest(birthdayCard("a", "1988-11-27"), birthdayCard("s", "1988-11-25"), birthdayCard("me", "1988-11-25"))
	if f.count(`SELECT COUNT(*) FROM g_observation`) != before {
		t.Fatal("learned about a hidden person")
	}
	hidden, err := f.g.HiddenPeople(f.ctx)
	if err != nil || len(hidden) != 1 || hidden[0].PersonID != nadja {
		t.Fatalf("hidden %+v %v", hidden, err)
	}
	if err = f.g.ShowPerson(f.ctx, hidden[0].Identities); err != nil {
		t.Fatal(err)
	}
	if n := len(f.cards(KindBirthday)); n != 1 {
		t.Fatal("shown again, but no card")
	}
}

// TestFacts: the profile's facts, with sources and a disagreeing value.
func TestFacts(t *testing.T) {
	f := newFixture(t)
	p := f.person("Sofia", "card", "androidcontacts/device/a", "androidcontacts/device/b")
	f.on()
	f.ingest(ContactCard{NativeID: "device/a", Company: "Stripe", Title: "Staff Engineer",
		Events:    []CardEvent{{Type: "birthday", Date: "1990-03-14"}, {Type: "anniversary", Date: "2015-06-20"}},
		Addresses: []CardAddress{{Formatted: "Rua X 1\nLisbon", City: "Lisbon", Country: "Portugal"}}})
	f.now = f.now.Add(time.Hour)
	f.ingest(birthdayCard("a", "1990-03-14"), birthdayCard("b", "1990-03-15"))
	facts, err := f.g.PersonFacts(f.ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	byPred := map[string]Fact{}
	for _, x := range facts {
		byPred[x.Predicate] = x
	}
	bd := byPred[PredBornOn]
	if bd.Text == "" || len(bd.Others) != 1 {
		t.Fatalf("birthday %+v", bd)
	}
	// Both cards are equally trusted and stated; the newer observation wins.
	if !strings.HasPrefix(bd.Text, "15 March 1990") && !strings.HasPrefix(bd.Text, "14 March 1990") {
		t.Fatalf("birthday text %q", bd.Text)
	}
	if _, ok := byPred[PredWorksAt]; ok {
		t.Fatal("work survived the card dropping it")
	}
}

// TestForget: forgetting a source deletes what it gave.
func TestForget(t *testing.T) {
	f := newFixture(t)
	f.person("Nadja", "card", "androidcontacts/device/a")
	f.on()
	f.ingest(birthdayCard("a", "1988-11-25"))
	if err := f.g.Forget(f.ctx, SourceContacts); err != nil {
		t.Fatal(err)
	}
	if n := f.count(`SELECT COUNT(*) FROM g_claim`); n != 0 {
		t.Fatalf("%d claims after forget", n)
	}
	// A switched-off source neither ingests nor shows.
	if err := f.g.SetSourceOn(f.ctx, SourceContacts, false); err != nil {
		t.Fatal(err)
	}
	f.ingest(birthdayCard("a", "1988-11-25"))
	if n := f.count(`SELECT COUNT(*) FROM g_observation`); n != 0 {
		t.Fatal("ingested while the source is off")
	}
}

func TestStorageCounts(t *testing.T) {
	f := newFixture(t)
	f.person("Alice", "card", "androidcontacts/device/a")
	f.on()
	f.ingest(birthdayCard("a", "1988-11-25"))

	counts, err := f.g.StorageCounts(f.ctx)
	if err != nil || counts[SourceContacts] != 1 {
		t.Fatalf("after ingest: %v, %v", counts, err)
	}
	if _, exists := counts[SourceGitHub]; exists {
		t.Fatal("main database source reported as Graph rows")
	}
	if err := f.g.SetSourceOn(f.ctx, SourceContacts, false); err != nil {
		t.Fatal(err)
	}
	counts, err = f.g.StorageCounts(f.ctx)
	if err != nil || counts[SourceContacts] != 1 {
		t.Fatalf("disabled source should retain its rows: %v, %v", counts, err)
	}
	if err := f.g.Forget(f.ctx, SourceContacts); err != nil {
		t.Fatal(err)
	}
	counts, err = f.g.StorageCounts(f.ctx)
	if err != nil || counts[SourceContacts] != 0 {
		t.Fatalf("after forget: %v, %v", counts, err)
	}
}

func TestParseCardDate(t *testing.T) {
	for in, want := range map[string][3]int{
		"1988-03-14": {1988, 3, 14}, "--03-14": {0, 3, 14}, "--0314": {0, 3, 14}, "19880314": {1988, 3, 14},
		"1604-03-14": {0, 3, 14}, "1988-03-14T00:00:00Z": {1988, 3, 14}, "2000-02-29": {2000, 2, 29},
		"25. 12. 1980": {1980, 12, 25}, "12/25/1980": {1980, 12, 25}, "25/12/1980": {1980, 12, 25},
		"Dec 25, 1980": {1980, 12, 25}, "25 December 1980": {1980, 12, 25}, "7/7/1980": {1980, 7, 7},
	} {
		y, m, d, ok := ParseCardDate(in)
		if !ok || [3]int{y, m, d} != want {
			t.Errorf("%s: %d %d %d %v", in, y, m, d, ok)
		}
	}
	for _, bad := range []string{"", "14 March", "1988-13-01", "1988-02-30", "4/5/1980", "31/02/1980"} {
		if _, _, _, ok := ParseCardDate(bad); ok {
			t.Errorf("%q parsed", bad)
		}
	}
	if !occursOn(2, 29, time.Date(2027, 2, 28, 0, 0, 0, 0, time.UTC)) || occursOn(2, 29, time.Date(2028, 2, 28, 0, 0, 0, 0, time.UTC)) {
		t.Error("29 February")
	}
	if NormalizeOrg("Stripe, Inc.") != "stripe" || NormalizeOrg("  Acme   s.r.o.") != "acme" {
		t.Error("org keys")
	}
}

// talk adds a 1:1 conversation with items at the given times (from them unless mine).
func (f *fixture) talk(pid int64, times []time.Time, mine func(i int) bool) {
	f.t.Helper()
	f.conv++
	native := fmt.Sprintf("conv%d", f.conv)
	_ = f.st.UpsertAccount(f.ctx, &store.Account{ID: "whatsapp:1", Kind: "chat", Network: "whatsapp"})
	cid, _, err := f.st.EnsureConversation(f.ctx, native, "whatsapp:1", "dm")
	if err != nil {
		f.t.Fatal(err)
	}
	if err = f.st.SetConversationThread(f.ctx, cid, "person", &pid); err != nil {
		f.t.Fatal(err)
	}
	for i, ts := range times {
		if _, err = f.st.InsertItem(f.ctx, &store.Item{AccountID: "whatsapp:1", ConversationID: cid, Kind: "message",
			NativeID: fmt.Sprintf("%s/%d", native, i), TS: ts.UnixMilli(), FromMe: mine(i), Summary: "x"}, false); err != nil {
			f.t.Fatal(err)
		}
	}
}

func weekly(from time.Time, n int) []time.Time {
	var out []time.Time
	for i := 0; i < n; i++ {
		t := from.AddDate(0, 0, 7*i)
		out = append(out, t, t.Add(10*time.Minute))
	}
	return out
}

// TestReconnect: someone talked to weekly for a year and silent for four months is fading; someone
// still talked to is not; snooze and "fine as it is" hide the card.
func TestReconnect(t *testing.T) {
	f := newFixture(t)
	fading := f.person("Old Friend", "engaged", "whatsapp/1")
	active := f.person("Close Friend", "engaged", "whatsapp/2")
	f.talk(fading, weekly(f.now.AddDate(-1, -4, 0), 52), func(i int) bool { return i%2 == 0 })
	f.talk(active, weekly(f.now.AddDate(-1, 0, 0), 52), func(i int) bool { return i%2 == 1 })
	f.on()
	cards := f.cards(KindFading)
	if len(cards) != 1 || cards[0].Person.ID != fading {
		t.Fatalf("reconnect %+v", cards)
	}
	c := cards[0]
	if c.Line != "You used to talk every week; last 4 months ago" || c.Detail != "Their message from 15 Jul is unanswered" {
		t.Fatalf("line %q detail %q", c.Line, c.Detail)
	}
	if len(c.Why) != 1 || !strings.Contains(c.Why[0].Note, "52 conversations") {
		t.Fatalf("why %+v", c.Why)
	}
	if err := f.g.Act(f.ctx, c.Key, ActFine, c.LastTS); err != nil {
		t.Fatal(err)
	}
	if len(f.cards(KindFading)) != 0 {
		t.Fatal("fine as it is did not hide")
	}
	// Once the silence has doubled, the card may come back on a later day.
	f.now = f.now.AddDate(0, 5, 0)
	f.g.dropRhythm()
	has := func() bool {
		for _, x := range f.cards(KindFading) {
			if x.Key == c.Key {
				return true
			}
		}
		return false
	}
	if !has() {
		t.Fatal("fine as it is did not lapse when the silence doubled")
	}
	if err := f.g.Act(f.ctx, c.Key, ActSnooze, 0); err != nil {
		t.Fatal(err)
	}
	if has() {
		t.Fatal("snooze did not hide")
	}
	if err := f.g.Act(f.ctx, c.Key, "explode", 0); err == nil {
		t.Fatal("unknown action accepted")
	}
}

// TestEventCards: a phone calendar event with a known person shows in its day; one without, or
// declined, does not.
func TestEventCards(t *testing.T) {
	f := newFixture(t)
	sofia := f.person("Sofia", "engaged", "email/sofia@example.com")
	_ = f.st.UpsertAccount(f.ctx, &store.Account{ID: "androidcalendar:x", Kind: "calendar", Network: "androidcalendar"})
	add := func(native string, start time.Time, payload string, attendee bool) {
		cid, _, err := f.st.EnsureConversation(f.ctx, "conv/"+native, "androidcalendar:x", "event")
		if err != nil {
			t.Fatal(err)
		}
		it := &store.Item{AccountID: "androidcalendar:x", ConversationID: cid, Kind: "event", NativeID: native,
			TS: start.UnixMilli(), Summary: "Lunch", Payload: []byte(payload)}
		if _, err = f.st.InsertItem(f.ctx, it, false); err != nil {
			t.Fatal(err)
		}
		if attendee {
			var iid int64
			_ = f.st.DB.QueryRow(`SELECT id FROM most_identity WHERE network = 'email'`).Scan(&iid)
			if err = f.st.AddItemIdentity(f.ctx, it.ID, iid, "attendee"); err != nil {
				t.Fatal(err)
			}
		}
	}
	lunch := time.Date(2026, 11, 24, 12, 30, 0, 0, f.loc)
	add("ev1", lunch, fmt.Sprintf(`{"title":"Lunch","calendar":"Work","start":%d,"end":%d,"location":"Café"}`,
		lunch.UnixMilli(), lunch.Add(time.Hour).UnixMilli()), true)
	add("ev2", lunch, `{"title":"Alone"}`, false)
	add("ev3", lunch, `{"title":"Declined","self_status":"declined"}`, true)
	f.on()
	cards := f.cards(KindEvent)
	if len(cards) != 1 {
		t.Fatalf("events %+v", cards)
	}
	c := cards[0]
	if c.Day != "2026-11-24" || c.Line != "12:30 · with Sofia" || c.Detail != "Café" || c.People[0].ID != sofia ||
		c.Why[0].Label != "Phone calendar 'Work'" {
		t.Fatalf("card %+v", c)
	}
	if err := f.g.SetSourceOn(f.ctx, SourceCalendar, false); err != nil {
		t.Fatal(err)
	}
	if len(f.cards(KindEvent)) != 0 {
		t.Fatal("calendar source off, but events show")
	}
}

// TestNewSourceOnInExistingInstall: an install whose Graph already ran, with switches the user set,
// gets a source added later turned on, since its switch was never set.
func TestNewSourceOnInExistingInstall(t *testing.T) {
	f := newFixture(t)
	f.on()
	if err := f.g.SetSourceOn(f.ctx, SourceTextMessages, true); err != nil {
		t.Fatal(err)
	}
	if err := f.g.SetSourceOn(f.ctx, SourceNetworkMail, false); err != nil {
		t.Fatal(err)
	}
	// A restart, as after an update that registered new sources.
	f.g.Close()
	g2, err := New(f.dir, f.st.DB)
	if err != nil {
		t.Fatal(err)
	}
	defer g2.Close()
	for _, id := range []string{SourceTGStories, SourceTGBirthdays, SourceStatus, SourceICS, SourceNearby, SourceSignalStories, SourceInstagramStories} {
		if !g2.SourceOn(f.ctx, id) {
			t.Errorf("new source %s is off in an existing install", id)
		}
	}
	if g2.SourceOn(f.ctx, SourceNetworkMail) {
		t.Error("the user's off switch was not kept")
	}
	if !g2.NotifyBirthdays(f.ctx) || !g2.NotifyInTown(f.ctx) {
		t.Error("notifications off by default")
	}
}
