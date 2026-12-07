package people

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	_ "github.com/mattn/go-sqlite3"

	"most/core/store"
)

func openStore(t testing.TB) *store.Store {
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

type fixture struct {
	t   testing.TB
	ctx context.Context
	s   *store.Store
	e   *Engine
}

func newFixture(t *testing.T) *fixture { return newFixtureTB(t) }

func newFixtureTB(t testing.TB) *fixture {
	SetDefaultRegion("CA")
	s := openStore(t)
	return &fixture{t: t, ctx: context.Background(), s: s, e: NewEngine(s)}
}

// ident creates an identity with a name and keys ("phone:+1…", "email:…").
func (f *fixture) ident(network, nativeID, name string, keys ...string) int64 {
	f.t.Helper()
	id, _, err := f.s.EnsureIdentity(f.ctx, network, nativeID, "")
	if err != nil {
		f.t.Fatal(err)
	}
	if name != "" {
		if err = f.s.SetIdentityName(f.ctx, id, name); err != nil {
			f.t.Fatal(err)
		}
	}
	for _, k := range keys {
		typ, value, _ := strings.Cut(k, ":")
		if err = f.s.AddIdentityKey(f.ctx, id, typ, value); err != nil {
			f.t.Fatal(err)
		}
	}
	return id
}

func (f *fixture) recompute() *Change {
	f.t.Helper()
	c, err := f.e.Recompute(f.ctx)
	if err != nil {
		f.t.Fatal(err)
	}
	return c
}

func (f *fixture) personOf(identityID int64) int64 {
	f.t.Helper()
	p, err := f.e.personOfIdentity(f.ctx, identityID)
	if err != nil {
		f.t.Fatalf("person of %d: %v", identityID, err)
	}
	return p
}

func (f *fixture) person(id int64) *PersonDetail {
	f.t.Helper()
	d, err := f.e.Person(f.ctx, id)
	if err != nil || d == nil {
		f.t.Fatalf("person %d: %v", id, err)
	}
	return d
}

// groups returns the grouping as sorted "network/native" lists, independent of row IDs.
func (f *fixture) groups() []string {
	f.t.Helper()
	rows, err := f.s.DB.Query(`SELECT pi.person_id, i.network || '/' || i.native_id FROM most_person_identity pi JOIN most_identity i ON i.id = pi.identity_id`)
	if err != nil {
		f.t.Fatal(err)
	}
	defer rows.Close()
	by := map[int64][]string{}
	for rows.Next() {
		var p int64
		var r string
		if err = rows.Scan(&p, &r); err != nil {
			f.t.Fatal(err)
		}
		by[p] = append(by[p], r)
	}
	var out []string
	for _, refs := range by {
		sort.Strings(refs)
		out = append(out, strings.Join(refs, ","))
	}
	sort.Strings(out)
	return out
}

func TestNormalizePhone(t *testing.T) {
	cases := []struct{ raw, region, want string }{
		{"+1 (613) 555-0123", "", "+16135550123"},
		{"tel:+16135550123", "", "+16135550123"},
		{"613-555-0123", "CA", "+16135550123"},
		{"6135550123", "CA", "+16135550123"},
		{"0044 20 7946 0958", "CA", "+442079460958"},
		{"+44 20 7946 0958", "US", "+442079460958"},
		{"020 7946 0958", "GB", "+442079460958"},
		{"72727", "CA", ""},
		{"GOOGLE", "CA", ""},
		{"", "CA", ""},
		{"6135550123", "", "+16135550123"}, // default region CA
	}
	SetDefaultRegion("CA")
	for _, c := range cases {
		if got := NormalizePhone(c.raw, c.region); got != c.want {
			t.Errorf("NormalizePhone(%q, %q) = %q, want %q", c.raw, c.region, got, c.want)
		}
	}
	SetDefaultRegion("")
	if got := NormalizePhone("6135550123", ""); got != "" {
		t.Errorf("no region: got %q, want none", got)
	}
	SetDefaultRegion("CA")
}

func TestEmailKeys(t *testing.T) {
	cases := map[string]string{
		"John.Doe+news@GoogleMail.com": "johndoe@gmail.com",
		"j.o.h.n.doe@gmail.com":        "johndoe@gmail.com",
		"nadja+work@example.com":       "nadja@example.com",
		"no.min@example.com":           "no.min@example.com",
		"mailto:Nadja@Example.com":     "nadja@example.com",
	}
	for in, want := range cases {
		if got := MatchEmail(in); got != want {
			t.Errorf("MatchEmail(%q) = %q, want %q", in, got, want)
		}
	}
	if NormalizeEmail("Nadja@Example.com") != "nadja@example.com" || NormalizeEmail("not an email") != "" {
		t.Error("NormalizeEmail")
	}
}

func TestKeyExtraction(t *testing.T) {
	SetDefaultRegion("CA")
	if k := KeysFromNativeID("whatsapp", "16135550123"); len(k) != 1 || k[0] != [2]string{"phone", "+16135550123"} {
		t.Errorf("WhatsApp phone JID: %v", k)
	}
	if k := KeysFromNativeID("whatsapp", "lid-12345678901234"); len(k) != 0 {
		t.Errorf("WhatsApp LID must not yield a phone by itself: %v", k)
	}
	k := KeysFromIdentifiers([]string{"tel:6135550123", "mailto:Nadja@Example.com", "telegram:nadja", "tel:72727"})
	want := [][2]string{{"phone", "+16135550123"}, {"email", "nadja@example.com"}}
	if fmt.Sprint(k) != fmt.Sprint(want) {
		t.Errorf("identifiers: %v, want %v", k, want)
	}
}

func TestAutoMergeAndContactCards(t *testing.T) {
	f := newFixture(t)
	wa := f.ident("whatsapp", "16135550123", "Nadja", "phone:+16135550123")
	sms := f.ident("gmessages", "g.12", "+1 613-555-0123", "phone:+16135550123")
	mail := f.ident("gmail", "nadja.ford@gmail.com", "Nadja Ford", "email:nadja.ford@gmail.com")
	card := f.ident("androidcontacts", "gmail:me/people/c1", "Nadja F.", "phone:+16135550123", "email:nadjaford+x@googlemail.com")
	other := f.ident("telegram", "999", "Eve")
	f.recompute()

	p := f.personOf(wa)
	if f.personOf(sms) != p || f.personOf(mail) != p || f.personOf(card) != p {
		t.Fatalf("card did not glue: %v", f.groups())
	}
	if f.personOf(other) == p {
		t.Fatal("unrelated identity merged")
	}
	d := f.person(p)
	if d.DisplayName != "Nadja F." {
		t.Errorf("name = %q, want the contact card's", d.DisplayName)
	}
	if len(d.Identities) != 4 {
		t.Errorf("identities = %d", len(d.Identities))
	}
}

func TestNamePreferenceAndPhoneNames(t *testing.T) {
	f := newFixture(t)
	a := f.ident("messenger", "100", "Nadia Nadja", "phone:+16135550100")
	f.ident("whatsapp", "16135550100", "Nadja W", "phone:+16135550100")
	f.ident("gmessages", "g.1", "+1 613-555-0100", "phone:+16135550100")
	f.recompute()
	if got := f.person(f.personOf(a)).DisplayName; got != "Nadja W" {
		t.Errorf("name = %q, want WhatsApp's (gmessages has only a phone)", got)
	}
	b := f.ident("gmessages", "g.2", "", "phone:+16135550199")
	f.recompute()
	if got := f.person(f.personOf(b)).DisplayName; got != "+16135550199" {
		t.Errorf("nameless person = %q, want its phone", got)
	}
}

func TestSplitIsNeverRemerged(t *testing.T) {
	f := newFixture(t)
	mom := f.ident("whatsapp", "16135550111", "Mom", "phone:+16135550111")
	dad := f.ident("gmessages", "g.dad", "Dad", "phone:+16135550111") // shared family phone
	f.recompute()
	p := f.personOf(mom)
	if f.personOf(dad) != p {
		t.Fatal("shared key should auto-merge first")
	}
	newP, _, err := f.e.Split(f.ctx, p, []int64{dad})
	if err != nil {
		t.Fatal(err)
	}
	if f.personOf(dad) != newP || f.personOf(mom) == newP {
		t.Fatalf("split did not separate: %v", f.groups())
	}
	if f.personOf(mom) != p {
		t.Error("the remaining identities should keep the person ID")
	}
	// A third identity with the same phone joins one side, never both.
	third := f.ident("telegram", "333", "Mom TG", "phone:+16135550111")
	f.recompute()
	if f.personOf(mom) == f.personOf(dad) {
		t.Fatal("split was re-merged by a shared key")
	}
	if tp := f.personOf(third); tp != f.personOf(mom) && tp != f.personOf(dad) {
		t.Error("third identity should join one side")
	}
	// A later manual merge wins over the split.
	if _, _, err = f.e.Merge(f.ctx, nil, []int64{mom, dad}); err != nil {
		t.Fatal(err)
	}
	if f.personOf(mom) != f.personOf(dad) {
		t.Fatal("later merge should win")
	}
}

func TestRenameWinsAndClears(t *testing.T) {
	f := newFixture(t)
	a := f.ident("whatsapp", "16135550122", "Nadja", "phone:+16135550122")
	f.recompute()
	p := f.personOf(a)
	if _, err := f.e.Rename(f.ctx, p, "Nadi"); err != nil {
		t.Fatal(err)
	}
	f.ident("androidcontacts", "acc/people/1", "Nadja Card", "phone:+16135550122")
	f.recompute()
	if got := f.person(f.personOf(a)); got.DisplayName != "Nadi" || got.NameChoice == nil || got.NameChoice.Custom != "Nadi" {
		t.Errorf("rename should win over the card: %q, choice = %+v", got.DisplayName, got.NameChoice)
	}
	if _, err := f.e.Rename(f.ctx, f.personOf(a), ""); err != nil {
		t.Fatal(err)
	}
	if got := f.person(f.personOf(a)).DisplayName; got != "Nadja Card" {
		t.Errorf("cleared rename: %q", got)
	}
}

func TestContactNameFollowsTheChosenIdentity(t *testing.T) {
	f := newFixture(t)
	card := f.ident("androidcontacts", "account/people/1", "Alice Example", "phone:+16135550100")
	source := f.ident("whatsapp", "contact", "Alice", "phone:+16135550100")
	other := f.ident("telegram", "other", "Bob Example")
	f.recompute()
	p := f.personOf(card)
	if _, err := f.e.SetPersonName(f.ctx, p, "", other); err == nil {
		t.Fatal("accepted a name from another contact")
	}
	if _, err := f.e.SetPersonName(f.ctx, p, "", source); err != nil {
		t.Fatal(err)
	}
	if got := f.person(p); got.DisplayName != "Alice" || got.NameChoice == nil || got.NameChoice.IdentityID != source {
		t.Fatalf("picked name = %+v, choice = %+v", got.PersonSummary, got.NameChoice)
	}
	if err := f.s.SetIdentityName(f.ctx, source, "Ally"); err != nil {
		t.Fatal(err)
	}
	f.e = NewEngine(f.s)
	f.recompute()
	if got := f.person(p); got.DisplayName != "Ally" || got.NameChoice == nil || got.NameChoice.IdentityID != source {
		t.Fatalf("replayed name = %+v, choice = %+v", got.PersonSummary, got.NameChoice)
	}
	if _, err := f.e.Rename(f.ctx, p, ""); err != nil {
		t.Fatal(err)
	}
	if got := f.person(p); got.DisplayName != "Alice Example" || got.NameChoice != nil {
		t.Fatalf("automatic name = %+v, choice = %+v", got.PersonSummary, got.NameChoice)
	}
}

func TestSuggestionsApproveDismissEdit(t *testing.T) {
	f := newFixture(t)
	msgr := f.chatIdent("messenger:me", "messenger", "100", "Nadia Nadja")
	wa := f.chatIdent("whatsapp:me", "whatsapp", "16135550133", "Nadja", "phone:+16135550133")
	tg := f.chatIdent("telegram:me", "telegram", "200", "Nadja")
	f.chatIdent("whatsapp:me", "whatsapp", "16135550134", "Adam", "phone:+16135550134")
	f.chatIdent("messenger:me", "messenger", "101", "Al") // too short to suggest
	f.chatIdent("whatsapp:me", "whatsapp", "16135550135", "Al")
	f.recompute()

	sugg := f.e.Suggestions()
	// messenger/whatsapp, messenger/telegram and whatsapp/telegram all look alike.
	if len(sugg) != 3 {
		t.Fatalf("suggestions = %d: %+v", len(sugg), sugg)
	}
	ids := map[string]bool{}
	for _, s := range sugg {
		ids[s.ID] = true
	}
	f.recompute()
	for _, s := range f.e.Suggestions() {
		if !ids[s.ID] {
			t.Error("suggestion IDs must survive recomputation")
		}
	}

	var waTG *Suggestion
	for _, s := range sugg {
		pa, pb := s.PersonIDs[0], s.PersonIDs[1]
		if (pa == f.personOf(wa) && pb == f.personOf(tg)) || (pb == f.personOf(wa) && pa == f.personOf(tg)) {
			waTG = s
		}
	}
	if _, err := f.e.Dismiss(f.ctx, waTG.ID); err != nil {
		t.Fatal(err)
	}
	f.recompute()
	for _, s := range f.e.Suggestions() {
		if s.ID == waTG.ID {
			t.Fatal("dismissed suggestion came back")
		}
	}
	if len(f.e.Suggestions()) != 2 {
		t.Fatalf("after dismiss: %d", len(f.e.Suggestions()))
	}

	// Approve messenger+whatsapp with one tap.
	var mw *Suggestion
	for _, s := range f.e.Suggestions() {
		if s.PersonIDs[0] == f.personOf(msgr) || s.PersonIDs[1] == f.personOf(msgr) {
			if s.PersonIDs[0] == f.personOf(wa) || s.PersonIDs[1] == f.personOf(wa) {
				mw = s
			}
		}
	}
	if mw == nil {
		t.Fatal("no messenger/whatsapp suggestion")
	}
	if _, _, err := f.e.Accept(f.ctx, mw.ID, nil, nil); err != nil {
		t.Fatal(err)
	}
	if f.personOf(msgr) != f.personOf(wa) {
		t.Fatal("approve did not merge")
	}
	// The merged person and Telegram share networks? No: messenger+whatsapp vs telegram, so the
	// pair is suggested again unless dismissed; the WhatsApp/Telegram dismissal still holds.
	for _, s := range f.e.Suggestions() {
		if s.PersonIDs[0] == f.personOf(tg) || s.PersonIDs[1] == f.personOf(tg) {
			t.Fatal("dismissal must hold for the merged person")
		}
	}
}

func TestAcceptEditedSuggestion(t *testing.T) {
	f := newFixture(t)
	a := f.chatIdent("messenger:me", "messenger", "100", "Nadia Nadja")
	b := f.chatIdent("whatsapp:me", "whatsapp", "16135550133", "Nadja", "phone:+16135550133")
	extra := f.ident("telegram", "500", "N. F.")
	f.recompute()
	s := f.e.Suggestions()
	if len(s) != 1 {
		t.Fatalf("suggestions: %d", len(s))
	}
	// Edit: drop the WhatsApp person, add the Telegram one.
	if _, _, err := f.e.Accept(f.ctx, s[0].ID, []int64{f.personOf(a)}, []int64{extra}); err != nil {
		t.Fatal(err)
	}
	if f.personOf(a) != f.personOf(extra) || f.personOf(a) == f.personOf(b) {
		t.Fatalf("edited accept: %v", f.groups())
	}
	if len(f.e.Suggestions()) != 0 {
		t.Fatalf("removed member must not be suggested again: %+v", f.e.Suggestions())
	}
}

func TestDeterministicAcrossDevices(t *testing.T) {
	type idn struct{ net, id, name, key string }
	data := []idn{
		{"whatsapp", "16135550001", "A", "phone:+16135550001"},
		{"gmessages", "g.1", "A sms", "phone:+16135550001"},
		{"androidcontacts", "acc/people/1", "A Card", "email:a@example.com"},
		{"gmail", "a@example.com", "A Mail", "email:a@example.com"},
		{"telegram", "7", "B", "phone:+16135550002"},
		{"messenger", "8", "C", ""},
	}
	build := func(order []int) []string {
		f := newFixture(t)
		for _, i := range order {
			d := data[i]
			if d.key == "" {
				f.ident(d.net, d.id, d.name)
			} else {
				f.ident(d.net, d.id, d.name, d.key)
			}
		}
		// Glue the card to the phone too, so one person spans phone and email keys.
		cardID, _, _ := f.s.EnsureIdentity(f.ctx, "androidcontacts", "acc/people/1", "")
		_ = f.s.AddIdentityKey(f.ctx, cardID, "phone", "+16135550001")
		f.recompute()
		return f.groups()
	}
	a := build([]int{0, 1, 2, 3, 4, 5})
	b := build([]int{5, 3, 1, 4, 2, 0})
	if fmt.Sprint(a) != fmt.Sprint(b) {
		t.Fatalf("grouping depends on insertion order:\n%v\n%v", a, b)
	}
	if len(a) != 3 {
		t.Fatalf("groups: %v", a)
	}
}

func TestPersonIDsStayStable(t *testing.T) {
	f := newFixture(t)
	a := f.ident("whatsapp", "16135550001", "A", "phone:+16135550001")
	b := f.ident("telegram", "77", "B", "phone:+16135550002")
	f.recompute()
	pa, pb := f.personOf(a), f.personOf(b)
	// A card that links both merges them; the merged person keeps one of the old IDs.
	f.ident("androidcontacts", "acc/people/9", "AB", "phone:+16135550001", "phone:+16135550002")
	f.recompute()
	if got := f.personOf(a); got != pa && got != pb {
		t.Errorf("merged person got a new ID %d", got)
	}
	if f.personOf(a) != f.personOf(b) {
		t.Fatal("card did not merge")
	}
}

func TestSelfPersonAndThreads(t *testing.T) {
	f := newFixture(t)
	ctx := f.ctx
	if err := f.s.UpsertAccount(ctx, &store.Account{ID: "whatsapp:16135550000", Kind: "chat", Network: "whatsapp", BridgeID: "whatsapp", LoginID: "16135550000"}); err != nil {
		t.Fatal(err)
	}
	me := f.ident("whatsapp", "16135550000", "Me", "phone:+16135550000")
	nadja := f.ident("whatsapp", "16135550001", "Nadja", "phone:+16135550001")
	eve := f.ident("whatsapp", "16135550002", "Eve", "phone:+16135550002")
	nadjaSMS := f.ident("gmessages", "g.5", "Nadja SMS", "phone:+16135550001")

	conv := func(native, kind string, members ...int64) int64 {
		id, _, err := f.s.EnsureConversation(ctx, native, "whatsapp:16135550000", kind)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range members {
			if err = f.s.AddConversationIdentity(ctx, id, m); err != nil {
				t.Fatal(err)
			}
		}
		return id
	}
	dm := conv("!dm1", "dm", me, nadja)
	dm2 := conv("!dm2", "dm", nadjaSMS)
	group := conv("!g1", "group", me, nadja, eve)
	saved := conv("!saved", "dm", me)
	pending := conv("!pending", "dm")
	f.recompute()

	get := func(id int64) *store.Conversation {
		c, err := f.s.GetConversation(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	p := f.personOf(nadja)
	for _, id := range []int64{dm, dm2} {
		if c := get(id); c.ThreadKind != "person" || c.ThreadPersonID == nil || *c.ThreadPersonID != p {
			t.Errorf("dm %d: %+v", id, c)
		}
	}
	if c := get(group); c.ThreadKind != "group" || c.ThreadPersonID != nil {
		t.Errorf("group: %+v", c)
	}
	for _, id := range []int64{saved, pending} {
		if c := get(id); c.ThreadKind != "standalone" {
			t.Errorf("conversation %d should be standalone: %+v", id, c)
		}
	}
	if d := f.person(f.personOf(me)); !d.IsSelf {
		t.Error("own identity is not self")
	}
	for _, s := range f.e.Suggestions() {
		if s.PersonIDs[0] == f.personOf(me) || s.PersonIDs[1] == f.personOf(me) {
			t.Error("self suggested")
		}
	}

	// Items: the hub merges both 1:1 channels into one person row.
	add := func(conv int64, native string, ts int64, fromMe bool, sender *int64) {
		if _, err := f.s.InsertItem(ctx, &store.Item{AccountID: "whatsapp:16135550000", ConversationID: conv, Kind: "message",
			NativeID: native, TS: ts, Summary: native, FromMe: fromMe, SenderIdentityID: sender}, !fromMe); err != nil {
			t.Fatal(err)
		}
	}
	add(dm, "m1", 100, false, &nadja)
	add(dm2, "m2", 200, true, nil)
	add(group, "m3", 150, false, &eve)
	add(saved, "m4", 50, true, nil)
	add(dm, "m5", 300, false, &nadja)
	threads, err := f.s.ListThreads(ctx, store.HubFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(threads) != 3 {
		t.Fatalf("threads: %d", len(threads))
	}
	top := threads[0]
	if top.ID != store.PersonThreadID(p) || len(top.ConversationIDs) != 2 || top.UnreadCount != 2 || top.Title != f.person(p).DisplayName {
		t.Errorf("person row: %+v", top)
	}
	if len(top.RecentNetworks) != 1 || top.RecentNetworks[0] != "whatsapp" {
		t.Errorf("recent networks: %v", top.RecentNetworks)
	}
	if threads[1].Kind != "group" || threads[2].Kind != "standalone" {
		t.Errorf("order/kinds: %s %s", threads[1].Kind, threads[2].Kind)
	}
	if only, _ := f.s.ListThreads(ctx, store.HubFilter{Kinds: []string{"group"}}); len(only) != 1 {
		t.Errorf("kind filter: %d", len(only))
	}
	if only, _ := f.s.ListThreads(ctx, store.HubFilter{UnreadOnly: true}); len(only) != 2 {
		t.Errorf("unread filter: %d", len(only))
	}

	// Person timeline: 1:1 items only (views.md).
	tl, err := f.s.PersonTimeline(ctx, p, store.TimelineQuery{Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	if len(tl) != 3 || tl[0].Item.NativeID != "m1" || tl[2].Item.NativeID != "m5" {
		t.Errorf("1:1 timeline: %+v", tl)
	}
	// Network filter, search and a page from a time on (views.md "Network filter and search").
	natives := func(entries []*store.TimelineEntry) string {
		var out []string
		for _, e := range entries {
			out = append(out, e.Item.NativeID)
		}
		return strings.Join(out, ",")
	}
	for _, c := range []struct {
		q    store.TimelineQuery
		want string
	}{
		{store.TimelineQuery{Networks: []string{"whatsapp"}}, "m1,m2,m5"},
		{store.TimelineQuery{Networks: []string{"telegram"}}, ""},
		{store.TimelineQuery{AccountIDs: []string{"whatsapp:16135550000"}, Query: "m5"}, "m5"},
		{store.TimelineQuery{AfterTS: 200}, "m2,m5"},
		{store.TimelineQuery{BeforeTS: 300, Limit: 1}, "m2"},
	} {
		got, err := f.s.PersonTimeline(ctx, p, c.q)
		if err != nil || natives(got) != c.want {
			t.Errorf("timeline %+v = %q, %v; want %q", c.q, natives(got), err, c.want)
		}
	}

	// All activity: the 1:1 items plus what the person wrote in groups, never others' group messages.
	add(group, "m6", 250, false, &nadja)
	act, err := f.s.PersonActivity(ctx, p, store.TimelineQuery{Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	if got := natives(act); got != "m1,m2,m6,m5" || act[2].Group == nil || act[2].Group.ID != group || act[0].Group != nil {
		t.Errorf("all activity: %v", got)
	}
	if got, _ := f.s.PersonActivity(ctx, p, store.TimelineQuery{Query: "m6"}); natives(got) != "m6" {
		t.Errorf("all activity search: %v", natives(got))
	}
	d := f.person(p)
	if d.ReplyConversationID != dm2 {
		t.Errorf("reply channel = %d, want the one last used (%d)", d.ReplyConversationID, dm2)
	}
}

func TestPinsFollowMergesAndSplits(t *testing.T) {
	f := newFixture(t)
	ctx := f.ctx
	a := f.ident("whatsapp", "16135550001", "A", "phone:+16135550001")
	b := f.ident("telegram", "2", "B")
	c := f.ident("messenger", "3", "C")
	mk := func(native string, ident int64, ts int64) int64 {
		id, _, _ := f.s.EnsureConversation(ctx, native, "acc", "dm")
		_ = f.s.AddConversationIdentity(ctx, id, ident)
		_, _ = f.s.InsertItem(ctx, &store.Item{AccountID: "acc", ConversationID: id, Kind: "message", NativeID: native + "m", TS: ts, Summary: "x"}, false)
		return id
	}
	mk("!a", a, 100)
	mk("!b", b, 200)
	g, _, _ := f.s.EnsureConversation(ctx, "!g", "acc", "group")
	_, _ = f.s.InsertItem(ctx, &store.Item{AccountID: "acc", ConversationID: g, Kind: "message", NativeID: "gm", TS: 300, Summary: "x"}, false)
	f.recompute()

	pa := store.PersonThreadID(f.personOf(a))
	if err := f.s.PinThread(ctx, pa); err != nil {
		t.Fatal(err)
	}
	if err := f.s.PinThread(ctx, store.ConversationThreadID(g)); err != nil {
		t.Fatal(err)
	}
	ids := func() []string {
		ts, err := f.s.ListThreads(ctx, store.HubFilter{})
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, th := range ts {
			mark := ""
			if th.Pinned {
				mark = "*"
			}
			out = append(out, mark+th.ID)
		}
		return out
	}
	want := fmt.Sprint([]string{"*" + pa, "*c:" + fmt.Sprint(g), store.PersonThreadID(f.personOf(b))})
	if got := fmt.Sprint(ids()); got != want {
		t.Fatalf("pinned order: %s, want %s", got, want)
	}
	if err := f.s.ReorderPins(ctx, []string{"c:" + fmt.Sprint(g)}); err != nil {
		t.Fatal(err)
	}
	if got := ids(); got[0] != "*c:"+fmt.Sprint(g) || got[1] != "*"+pa {
		t.Fatalf("reorder: %v", got)
	}

	// Merge A with B and C: the merged person stays pinned.
	merged, _, err := f.e.Merge(ctx, []int64{f.personOf(a), f.personOf(b)}, []int64{c})
	if err != nil {
		t.Fatal(err)
	}
	th, err := f.s.GetThread(ctx, store.PersonThreadID(merged))
	if err != nil || th == nil || !th.Pinned || len(th.ConversationIDs) != 2 {
		t.Fatalf("merged thread: %+v %v", th, err)
	}
	// Split off A, the anchor: the pin stays with B and C.
	if _, _, err = f.e.Split(ctx, merged, []int64{a}); err != nil {
		t.Fatal(err)
	}
	if th, _ := f.s.GetThread(ctx, store.PersonThreadID(f.personOf(b))); th == nil || !th.Pinned {
		t.Fatalf("remainder lost its pin: %+v", th)
	}
	if th, _ := f.s.GetThread(ctx, store.PersonThreadID(f.personOf(a))); th == nil || th.Pinned {
		t.Fatalf("split-off part should not be pinned: %+v", th)
	}
	if err = f.s.UnpinThread(ctx, store.PersonThreadID(f.personOf(b))); err != nil {
		t.Fatal(err)
	}
	pins, _ := f.s.PinnedThreads(ctx)
	if len(pins) != 1 {
		t.Fatalf("pins after unpin: %v", pins)
	}
}

func TestRekeyFromGhosts(t *testing.T) {
	f := newFixture(t)
	ctx := f.ctx
	// A minimal bridgev2 ghost table, as bridgev2 creates it.
	if _, err := f.s.DB.Exec(`CREATE TABLE ghost (bridge_id TEXT NOT NULL, id TEXT NOT NULL, identifiers jsonb NOT NULL, contact_info_set BOOLEAN NOT NULL, PRIMARY KEY (bridge_id, id))`); err != nil {
		t.Fatal(err)
	}
	// An older normalizer stored a national number as "+6135550123".
	sms := f.ident("gmessages", "g.1", "Nadja", "phone:+6135550123")
	wa := f.ident("whatsapp", "16135550123", "Nadja")
	lid := f.ident("whatsapp", "lid-555", "Nadja LID")
	_, _ = f.s.DB.Exec(`INSERT INTO ghost VALUES ('gmessages', 'g.1', '["tel:6135550123"]', 1), ('whatsapp', '16135550123', '[]', 0), ('whatsapp', 'lid-555', '["tel:+16135550123"]', 1)`)
	n, err := f.e.RekeyFromGhosts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if n != 3 {
		t.Errorf("rekeyed %d identities, want 3", n)
	}
	keys, _ := f.s.IdentityKeys(ctx, sms)
	if fmt.Sprint(keys) != fmt.Sprint([][2]string{{"phone", "+16135550123"}}) {
		t.Errorf("sms keys: %v", keys)
	}
	f.recompute()
	if f.personOf(sms) != f.personOf(wa) || f.personOf(lid) != f.personOf(wa) {
		t.Errorf("rekeyed identities should merge: %v", f.groups())
	}
}

// A LID ghost whose contact info lacks the phone (Nadja's case) still pairs with its phone JID
// through the WhatsApp LID map, even after a manual merge put both in one person.
func TestKeysFromLIDMap(t *testing.T) {
	f := newFixture(t)
	ctx := f.ctx
	if n, err := f.e.KeysFromLIDMap(ctx); err != nil || n != 0 {
		t.Fatalf("without a LID map: %d, %v", n, err)
	}
	if _, err := f.s.DB.Exec(`CREATE TABLE whatsmeow_lid_map (lid TEXT PRIMARY KEY, pn TEXT UNIQUE NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	_, _ = f.s.DB.Exec(`INSERT INTO whatsmeow_lid_map VALUES ('100000000000401', '16135550402')`)
	lid := f.ident("whatsapp", "lid-100000000000401", "Nadja")
	pn := f.ident("whatsapp", "16135550402", "Nadja", "phone:+16135550402")
	other := f.ident("whatsapp", "lid-999", "Someone")
	f.recompute()
	if f.personOf(lid) == f.personOf(pn) {
		t.Fatal("merged before the LID map was read")
	}
	n, err := f.e.KeysFromLIDMap(ctx)
	if err != nil || n != 1 {
		t.Fatalf("KeysFromLIDMap = %d, %v", n, err)
	}
	if n, _ = f.e.KeysFromLIDMap(ctx); n != 0 {
		t.Errorf("second pass added %d keys", n)
	}
	f.recompute()
	if f.personOf(lid) != f.personOf(pn) || f.personOf(other) == f.personOf(pn) {
		t.Errorf("LID and phone JID should be one person: %v", f.groups())
	}
	if d := f.person(f.personOf(lid)); len(d.Identities) != 2 || d.Identities[0].Source != "auto" {
		t.Errorf("person: %+v", d.Identities)
	}
}

// Group merging (people.md "Group merging"): matching groups only become suggestions; the user
// merges, a merged group is one hub row and timeline, and a split is never suggested again.
func TestGroupMerging(t *testing.T) {
	f := newFixture(t)
	ctx := f.ctx
	for _, a := range []*store.Account{
		{ID: "whatsapp:1", Kind: "chat", Network: "whatsapp", BridgeID: "whatsapp", LoginID: "16135550000"},
		{ID: "messenger:9", Kind: "chat", Network: "messenger", BridgeID: "messenger", LoginID: "9"},
	} {
		if err := f.s.UpsertAccount(ctx, a); err != nil {
			t.Fatal(err)
		}
	}
	nadjaWA := f.ident("whatsapp", "16135550001", "Nadja", "phone:+16135550001")
	eveWA := f.ident("whatsapp", "16135550002", "Eve", "phone:+16135550002")
	adamWA := f.ident("whatsapp", "16135550003", "Adam", "phone:+16135550003")
	nadjaFB := f.ident("messenger", "101", "Nadia Nadja")
	eveFB := f.ident("messenger", "102", "Eve")
	adamFB := f.ident("messenger", "103", "Adam")
	conv := func(native, account, kind, title string, ts int64, members ...int64) int64 {
		id, _, err := f.s.EnsureConversation(ctx, native, account, kind)
		if err != nil {
			t.Fatal(err)
		}
		_ = f.s.SetConversationTitle(ctx, id, title)
		for _, m := range members {
			_ = f.s.AddConversationIdentity(ctx, id, m)
		}
		_, _ = f.s.InsertItem(ctx, &store.Item{AccountID: account, ConversationID: id, Kind: "message", NativeID: native + "/m", TS: ts, Summary: title}, false)
		return id
	}
	wa := conv("!wa-fords", "whatsapp:1", "group", "Fords Adam Nadja Eve", 100, nadjaWA, eveWA, adamWA)
	fb := conv("!fb-fords", "messenger:9", "group", "Fords", 200, nadjaFB, eveFB, adamFB)
	near := conv("!fb-two", "messenger:9", "group", "Two of them", 50, nadjaFB, eveFB)
	dm := conv("!wa-dm", "whatsapp:1", "dm", "Nadja", 10, nadjaWA)
	f.recompute()
	if len(f.e.GroupSuggestions()) != 0 {
		t.Fatalf("suggested before persons match: %+v", f.e.GroupSuggestions())
	}
	// Once the user merges the persons, the groups resolve to the same members: a suggestion only.
	for _, pair := range [][2]int64{{nadjaWA, nadjaFB}, {eveWA, eveFB}, {adamWA, adamFB}} {
		if _, _, err := f.e.Merge(ctx, nil, pair[:]); err != nil {
			t.Fatal(err)
		}
	}
	sugg := f.e.GroupSuggestions()
	byReason := map[string]*GroupSuggestion{}
	for _, s := range sugg {
		byReason[s.Reason] = s
	}
	same := byReason["Same members"]
	if same == nil || same.ConversationIDs != [2]int64{wa, fb} || byReason["All but one member in common"] == nil {
		t.Fatalf("suggestions: %+v", sugg)
	}
	if c, _ := f.s.GetConversation(ctx, wa); c.ThreadGroupID != nil {
		t.Fatal("groups were merged automatically")
	}
	if _, _, err := f.e.MergeGroups(ctx, []int64{wa, dm}); err == nil {
		t.Error("a 1:1 was merged into a group")
	}
	anchor, _, err := f.e.AcceptGroupSuggestion(ctx, same.ID)
	if err != nil || anchor != wa {
		t.Fatalf("accept: %d, %v", anchor, err)
	}
	threads, _ := f.s.ListThreads(ctx, store.HubFilter{Kinds: []string{"group"}})
	if len(threads) != 2 || threads[0].GroupID != wa || len(threads[0].ConversationIDs) != 2 || threads[0].ID != store.ConversationThreadID(wa) {
		t.Fatalf("hub rows: %+v", threads)
	}
	tl, _ := f.s.GroupTimeline(ctx, fb, store.TimelineQuery{Limit: 50})
	if len(tl) != 2 || tl[0].Item.ConversationID != wa || tl[1].Item.ConversationID != fb {
		t.Errorf("merged timeline: %+v", tl)
	}
	for _, s := range f.e.GroupSuggestions() {
		if s.ConversationIDs[0] == near || s.ConversationIDs[1] == near {
			if s.ConversationIDs[0] != wa {
				t.Errorf("near match should pair with the merged group once: %+v", s)
			}
		}
	}
	if _, err = f.e.SplitGroup(ctx, fb); err != nil {
		t.Fatal(err)
	}
	if c, _ := f.s.GetConversation(ctx, fb); c.ThreadGroupID != nil {
		t.Error("split group still merged")
	}
	for _, s := range f.e.GroupSuggestions() {
		if s.ConversationIDs == [2]int64{wa, fb} {
			t.Error("split groups suggested again")
		}
	}
}

// Marketplace chats (views.md "Marketplace threads") are their own thread kind, and their buyers
// and sellers are never suggested as contacts.
func TestMarketplaceThreads(t *testing.T) {
	f := newFixture(t)
	ctx := f.ctx
	if _, err := f.s.DB.Exec(`CREATE TABLE portal (bridge_id TEXT NOT NULL, id TEXT NOT NULL, receiver TEXT NOT NULL, mxid TEXT, parent_id TEXT, metadata jsonb NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	_, _ = f.s.DB.Exec(`INSERT INTO portal VALUES
		('messenger', '1', '9', '!mp1', '-12', '{"thread_type":5}'),
		('messenger', '2', '9', '!mp2', NULL, '{"thread_type":5}'),
		('messenger', '3', '9', '!grp', NULL, 'not json')`)
	_ = f.s.UpsertAccount(ctx, &store.Account{ID: "messenger:9", Kind: "chat", Network: "messenger", BridgeID: "messenger", LoginID: "9"})
	_ = f.s.UpsertAccount(ctx, &store.Account{ID: "whatsapp:1", Kind: "chat", Network: "whatsapp", BridgeID: "whatsapp", LoginID: "1"})
	seller := f.ident("messenger", "500", "David Novak")
	friend := f.ident("whatsapp", "16135550009", "David Novak", "phone:+16135550009")
	other := f.ident("messenger", "501", "Eve")
	conv := func(native, account, kind string, members ...int64) int64 {
		id, _, _ := f.s.EnsureConversation(ctx, native, account, kind)
		for _, m := range members {
			_ = f.s.AddConversationIdentity(ctx, id, m)
		}
		_, _ = f.s.InsertItem(ctx, &store.Item{AccountID: account, ConversationID: id, Kind: "message", NativeID: native + "/m", TS: 10, Summary: "x"}, false)
		return id
	}
	mp1 := conv("!mp1", "messenger:9", "group", seller)
	mp2 := conv("!mp2", "messenger:9", "group", other)
	grp := conv("!grp", "messenger:9", "group", other)
	conv("!dm", "whatsapp:1", "dm", friend)
	f.recompute()
	for id, want := range map[int64]string{mp1: "marketplace", mp2: "marketplace", grp: "group"} {
		if c, _ := f.s.GetConversation(ctx, id); c.ThreadKind != want {
			t.Errorf("conversation %d: %s, want %s", id, c.ThreadKind, want)
		}
	}
	if len(f.e.Suggestions()) != 0 {
		t.Errorf("a Marketplace seller was suggested: %+v", f.e.Suggestions())
	}
	sellerP := f.person(f.personOf(seller))
	if !f.e.IsMarketplaceOnly(sellerP.PersonSummary) || f.e.IsMarketplaceOnly(f.person(f.personOf(other)).PersonSummary) {
		t.Error("marketplace-only persons")
	}
	if only, _ := f.s.ListThreads(ctx, store.HubFilter{Kinds: []string{"marketplace"}}); len(only) != 2 {
		t.Errorf("marketplace filter: %d", len(only))
	}
	if groups, _ := f.s.PersonGroups(ctx, f.personOf(other)); len(groups) != 1 || groups[0].ID != grp {
		t.Errorf("shared groups include Marketplace: %+v", groups)
	}
}

// A unique full name shared with a contact card links automatically (people.md rule 3); ambiguous
// names, splits and dismissed name suggestions do not.
func TestUniqueCardNameLinks(t *testing.T) {
	f := newFixture(t)
	card := f.ident("androidcontacts", "device/1", "Dávid Novák")
	fb := f.ident("messenger", "1", "david novak")
	// Ambiguous: two cards with one name.
	f.ident("androidcontacts", "device/2", "Eve Ford")
	f.ident("androidcontacts", "device/3", "Eve Ford")
	eve := f.ident("messenger", "2", "Eve Ford")
	// Ambiguous: two WhatsApp identities with the card's name.
	f.ident("androidcontacts", "device/4", "Adam Roe")
	wa1 := f.ident("whatsapp", "16135550001", "Adam Roe", "phone:+16135550001")
	wa2 := f.ident("whatsapp", "16135550002", "Adam Roe", "phone:+16135550002")
	// One word is not a full name.
	f.ident("androidcontacts", "device/5", "Nadja")
	nadja := f.ident("messenger", "3", "Nadja")
	f.recompute()
	if f.personOf(card) != f.personOf(fb) {
		t.Error("unique full name should link")
	}
	if f.personOf(eve) == f.personOf(f.ident("androidcontacts", "device/2", "Eve Ford")) || f.personOf(wa1) == f.personOf(wa2) {
		t.Errorf("ambiguous names linked: %v", f.groups())
	}
	if f.personOf(nadja) == f.personOf(f.ident("androidcontacts", "device/5", "Nadja")) {
		t.Error("a one-word name linked")
	}
	// A split is respected.
	if _, _, err := f.e.Split(f.ctx, f.personOf(card), []int64{fb}); err != nil {
		t.Fatal(err)
	}
	if f.personOf(card) == f.personOf(fb) {
		t.Error("split name link re-merged")
	}
}

// Names show in full (people.md "Person name and picture"): a card's full name and the most complete
// identity name win, and an apostrophe stays part of its word, also for the full-name link.
func TestFullNames(t *testing.T) {
	f := newFixture(t)
	// A business card with an apostrophe keeps its whole name.
	dave := f.ident("androidcontacts", "device/d", "Dave's Auto Repair", "phone:+16135550300")
	wa := f.ident("whatsapp", "16135550300", "Dave", "phone:+16135550300")
	// A WhatsApp push name loses to a Messenger full name of the same person.
	sim := f.ident("whatsapp", "16135550301", "Sofia", "phone:+16135550301")
	f.ident("gmessages", "g.9", "Sofia Kovac", "phone:+16135550301")
	// "Dave's" alone is one word: no full-name link to a Messenger "Dave S".
	f.ident("androidcontacts", "device/e", "Dave's")
	daveS := f.ident("messenger", "9", "Dave S")
	// The full-name link works with the apostrophe intact.
	card := f.ident("androidcontacts", "device/f", "Ann O'Brien")
	fb := f.ident("messenger", "10", "Ann O’Brien")
	f.recompute()
	if got := f.person(f.personOf(wa)).DisplayName; got != "Dave's Auto Repair" || f.personOf(wa) != f.personOf(dave) {
		t.Errorf("business card name = %q", got)
	}
	if got := f.person(f.personOf(sim)).DisplayName; got != "Sofia Kovac" {
		t.Errorf("most complete name = %q, want the full name", got)
	}
	if f.personOf(daveS) == f.personOf(f.ident("androidcontacts", "device/e", "Dave's")) {
		t.Error(`"Dave's" was split at the apostrophe and linked to "Dave S"`)
	}
	if f.personOf(card) != f.personOf(fb) {
		t.Error("full-name link with an apostrophe failed")
	}
	if got := fullName("Dave's Auto Repair"); got != "daves auto repair" {
		t.Errorf("fullName = %q", got)
	}
}

// A default send channel is anchored on the person's identities, so a merge carries it along; a
// channel that disappears falls back to none (data-model.md "Default send channel").
func TestDefaultSendChannel(t *testing.T) {
	f := newFixture(t)
	ctx := f.ctx
	wa := f.ident("whatsapp", "16135550001", "Nadja", "phone:+16135550001")
	fb := f.ident("messenger", "5", "Nadia Nadja")
	f.recompute()
	dm, _, _ := f.s.EnsureConversation(ctx, "!wa-dm", "acc", "dm")
	p := f.personOf(wa)
	if d, _ := f.s.PersonDefaultChannel(ctx, p); d != nil {
		t.Fatalf("default before setting: %+v", d)
	}
	if err := f.s.SetPersonDefaultChannel(ctx, p, &store.DefaultChannel{ConversationID: dm}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.e.Merge(ctx, nil, []int64{wa, fb}); err != nil {
		t.Fatal(err)
	}
	if d, _ := f.s.PersonDefaultChannel(ctx, f.personOf(fb)); d == nil || d.ConversationID != dm {
		t.Errorf("default after merge: %+v", d)
	}
	if err := f.s.SetPersonDefaultChannel(ctx, f.personOf(fb), &store.DefaultChannel{Address: "nadja@example.com", AccountID: "gmail:me"}); err != nil {
		t.Fatal(err)
	}
	if d, _ := f.s.PersonDefaultChannel(ctx, f.personOf(wa)); d == nil || d.Address != "nadja@example.com" || d.ConversationID != 0 {
		t.Errorf("email default: %+v", d)
	}
	_ = f.s.SetPersonDefaultChannel(ctx, f.personOf(wa), &store.DefaultChannel{ConversationID: dm})
	if _, err := f.s.DB.Exec(`DELETE FROM most_conversation WHERE id = ?`, dm); err != nil {
		t.Fatal(err)
	}
	if d, _ := f.s.PersonDefaultChannel(ctx, f.personOf(wa)); d != nil {
		t.Errorf("a vanished conversation should fall back: %+v", d)
	}
	_ = f.s.SetPersonDefaultChannel(ctx, f.personOf(wa), nil)
	var n int
	_ = f.s.DB.QueryRow(`SELECT COUNT(*) FROM most_pref WHERE key = 'default_channel'`).Scan(&n)
	if n != 0 {
		t.Errorf("clear left %d prefs", n)
	}
}

// Hub order (views.md "Hub list"): pinned, unmuted unread, muted unread, then the rest by recency;
// a muted account mutes its rows.
func TestHubMutedOrder(t *testing.T) {
	f := newFixture(t)
	ctx := f.ctx
	_ = f.s.UpsertAccount(ctx, &store.Account{ID: "wa", Kind: "chat", Network: "whatsapp"})
	_ = f.s.UpsertAccount(ctx, &store.Account{ID: "tg", Kind: "chat", Network: "telegram"})
	mk := func(native, acc string, ts int64, unread bool) int64 {
		id, _, _ := f.s.EnsureConversation(ctx, native, acc, "group")
		_, _ = f.s.InsertItem(ctx, &store.Item{AccountID: acc, ConversationID: id, Kind: "message", NativeID: native + "/m", TS: ts, Summary: "x"}, unread)
		return id
	}
	readNew := mk("!read-new", "wa", 400, false)
	mutedUnread := mk("!muted-unread", "tg", 300, true)
	unread := mk("!unread", "wa", 100, true)
	readOld := mk("!read-old", "tg", 50, false)
	f.recompute()
	threads, err := f.s.ListThreads(ctx, store.HubFilter{MutedAccounts: map[string]bool{"tg": true}})
	if err != nil {
		t.Fatal(err)
	}
	var got []int64
	for _, th := range threads {
		got = append(got, th.ConversationID)
	}
	// Unmuted rows by last message, unread or not; then muted rows by last message.
	if fmt.Sprint(got) != fmt.Sprint([]int64{readNew, unread, mutedUnread, readOld}) {
		t.Errorf("order = %v", got)
	}
	if threads[1].Muted || !threads[2].Muted || !threads[3].Muted {
		t.Errorf("muted flags: %+v", threads)
	}
	muted, err := f.s.ListThreads(ctx, store.HubFilter{MutedOnly: true, MutedAccounts: map[string]bool{"tg": true}})
	if err != nil {
		t.Fatal(err)
	}
	got = nil
	for _, th := range muted {
		got = append(got, th.ConversationID)
	}
	if fmt.Sprint(got) != fmt.Sprint([]int64{mutedUnread, readOld}) {
		t.Errorf("muted only = %v", got)
	}
}

func TestNameWords(t *testing.T) {
	if got := nameWords("Nádjá  O'Ford-Smith, Jr."); fmt.Sprint(got) != "[ford nadja smith]" {
		t.Errorf("nameWords = %v", got)
	}
}

func TestSearch(t *testing.T) {
	f := newFixture(t)
	a := f.chatIdent("whatsapp:1", "whatsapp", "16135550123", "Nadjá", "phone:+16135550123")
	f.chatIdent("gmail:1", "gmail", "eve@example.com", "Eve", "email:eve@example.com")
	f.recompute()
	for _, q := range []string{"nadja", "555-0123", "16135550123"} {
		res, err := f.e.Search(f.ctx, q, 10)
		if err != nil || len(res) != 1 || res[0].ID != f.personOf(a) {
			t.Errorf("search %q: %+v %v", q, res, err)
		}
	}
	if res, _ := f.e.Search(f.ctx, "example.com", 10); len(res) != 1 {
		t.Errorf("email search: %d", len(res))
	}
	if res, _ := f.e.Search(f.ctx, "", 10); len(res) != 2 {
		t.Errorf("empty search lists all: %d", len(res))
	}
}
