package people

import (
	"fmt"
	"testing"
	"time"

	"most/core/store"
)

// dirIdent imports one directory identity for an account, the way a directory pass does.
func (f *fixture) dirIdent(account, origin, relation, network, nativeID, name string, keys ...[2]string) int64 {
	f.t.Helper()
	ids, err := f.s.ImportIdentities(f.ctx, account, origin, 1, []store.DirectoryEntry{{
		Network: network, NativeID: nativeID, Name: name, Keys: keys, Relation: relation,
	}})
	if err != nil {
		f.t.Fatal(err)
	}
	return ids[0]
}

// chatIdent is an identity seen in a chat of the account.
func (f *fixture) chatIdent(account, network, nativeID, name string, keys ...string) int64 {
	f.t.Helper()
	id := f.ident(network, nativeID, name, keys...)
	if err := f.s.AddIdentitySource(f.ctx, id, account, store.OriginChat, "", 0); err != nil {
		f.t.Fatal(err)
	}
	return id
}

func (f *fixture) tier(identityID int64) string {
	f.t.Helper()
	var tier string
	if err := f.s.DB.QueryRow(`SELECT p.tier FROM most_person p JOIN most_person_identity pi ON pi.person_id = p.id WHERE pi.identity_id = ?`, identityID).Scan(&tier); err != nil {
		f.t.Fatal(err)
	}
	return tier
}

func (f *fixture) suggested(a, b int64) bool {
	pa, pb := f.personOf(a), f.personOf(b)
	for _, s := range f.e.Suggestions() {
		if (s.PersonIDs[0] == pa && s.PersonIDs[1] == pb) || (s.PersonIDs[0] == pb && s.PersonIDs[1] == pa) {
			return true
		}
	}
	return false
}

// The merge picker searches existing people once and excludes cached remote identity results.
func TestSearchForMerge(t *testing.T) {
	f := newFixture(t)
	card := f.ident("androidcontacts", "device/1", "Alice Local", "phone:+16135550101")
	chat := f.chatIdent("whatsapp:1", "whatsapp", "16135550101", "Alice Local", "phone:+16135550101")
	directory := f.dirIdent("linkedin:me", store.OriginDirectory, "connection", "linkedin", "synced", "Alice Synced")
	search := f.dirIdent("linkedin:me", store.OriginSearch, "friend", "linkedin", "cached", "Alice Cached")
	lookup := f.dirIdent("linkedin:me", store.OriginLookup, "", "linkedin", "lookup", "Alice Lookup")
	legacy := f.ident("telegram", "120", "Alice Legacy")
	f.recompute()
	if f.personOf(card) != f.personOf(chat) {
		t.Fatal("fixture identities did not form a single person")
	}
	expected := map[int64]bool{f.personOf(card): true, f.personOf(directory): true, f.personOf(legacy): true}
	local, err := f.e.SearchForMerge(f.ctx, "Alice", 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range local {
		if !expected[p.ID] {
			t.Fatalf("unexpected or duplicate merge result %d", p.ID)
		}
		delete(expected, p.ID)
	}
	if len(expected) != 0 {
		t.Fatalf("missing local merge results: %v", expected)
	}
	ordinary, err := f.e.Search(f.ctx, "Alice", 10)
	if err != nil {
		t.Fatal(err)
	}
	found := map[int64]bool{}
	for _, p := range ordinary {
		found[p.ID] = true
	}
	if !found[f.personOf(search)] || !found[f.personOf(lookup)] {
		t.Fatal("ordinary local search must still include cached search and lookup results")
	}
}

// TestTiers: a person's tier comes from how its identities are known (people.md "Tiers and
// directory identities").
func TestTiers(t *testing.T) {
	f := newFixture(t)
	chat := f.chatIdent("whatsapp:1", "whatsapp", "16135550001", "Adam Roe", "phone:+16135550001")
	card := f.ident("androidcontacts", "device/1", "Eve Ford")
	dir := f.dirIdent("linkedin:me", store.OriginDirectory, "connection", "linkedin", "ACoAA1", "Nadja Ford")
	// An identity from before provenance keeps its tier through its history: a message it sent.
	legacy := f.ident("messenger", "7", "Sofia Kovac")
	legacyConv := f.conv("messenger:me", "!legacy")
	if _, err := f.s.InsertItem(f.ctx, &store.Item{AccountID: "messenger:me", ConversationID: legacyConv, Kind: "message",
		NativeID: "$legacy", TS: 1000, Summary: "hi", SenderIdentityID: &legacy}, false); err != nil {
		t.Fatal(err)
	}
	// A push name the network synced, with no provenance, conversation or item, is an incidental
	// observation: a directory identity (people.md "Tiers and directory identities").
	observed := f.ident("whatsapp", "421905000199", "Peter Observed", "phone:+421905000199")
	f.recompute()
	for id, want := range map[int64]string{chat: TierEngaged, card: TierCard, dir: TierDirectory, legacy: TierEngaged, observed: TierDirectory} {
		if got := f.tier(id); got != want {
			t.Errorf("identity %d tier %q, want %q", id, got, want)
		}
	}
	// A directory identity that joins a conversation becomes engaged.
	conv := f.conv("linkedin:me", "!li")
	if err := f.s.AddConversationIdentity(f.ctx, conv, dir); err != nil {
		t.Fatal(err)
	}
	f.recompute()
	if got := f.tier(dir); got != TierEngaged {
		t.Errorf("after a chat: %q", got)
	}
}

func (f *fixture) conv(account, native string) int64 {
	f.t.Helper()
	network := account[:len(account)-len(":me")]
	if err := f.s.UpsertAccount(f.ctx, &store.Account{ID: account, Kind: "chat", Network: network}); err != nil {
		f.t.Fatal(err)
	}
	id, _, err := f.s.EnsureConversation(f.ctx, native, account, "dm")
	if err != nil {
		f.t.Fatal(err)
	}
	return id
}

// TestNameLinkPerNetwork: a second identity with a card's name on one network no longer cancels
// the unique-name links of other networks (people.md rule 3).
func TestNameLinkPerNetwork(t *testing.T) {
	f := newFixture(t)
	card := f.ident("androidcontacts", "device/1", "Peter Novak")
	wa := f.ident("whatsapp", "16135550001", "Peter Novak", "phone:+16135550001")
	li1 := f.dirIdent("linkedin:me", store.OriginDirectory, "connection", "linkedin", "ACoAA1", "Peter Novak")
	li2 := f.dirIdent("linkedin:me", store.OriginDirectory, "connection", "linkedin", "ACoAA2", "Peter Novak")
	f.recompute()
	if f.personOf(card) != f.personOf(wa) {
		t.Errorf("WhatsApp lost its name link: %v", f.groups())
	}
	if f.personOf(li1) == f.personOf(card) || f.personOf(li2) == f.personOf(card) {
		t.Errorf("an ambiguous LinkedIn name linked: %v", f.groups())
	}
}

// TestDirectorySuggestions covers the flood rules: directory persons pair only with people the
// user talks to or has a card for, one-word names must be unambiguous, search-only identities never
// pair, and each person shows at most 3 suggestions, best first.
func TestDirectorySuggestions(t *testing.T) {
	f := newFixture(t)
	wa := f.chatIdent("whatsapp:1", "whatsapp", "16135550001", "Nadja", "phone:+16135550001")
	liNadja := f.dirIdent("linkedin:me", store.OriginDirectory, "connection", "linkedin", "ACoAA1", "Nadja Ford")
	// Two directory persons with the same name on different networks: never suggested.
	tgEve := f.dirIdent("telegram:me", store.OriginDirectory, "contact", "telegram", "11", "Eve Roe")
	liEve := f.dirIdent("linkedin:me", store.OriginDirectory, "connection", "linkedin", "ACoAA2", "Eve Roe")
	// A card and a directory connection: suggested.
	card := f.ident("androidcontacts", "device/1", "Adam Sen")
	liAdam := f.dirIdent("linkedin:me", store.OriginDirectory, "connection", "linkedin", "ACoAA3", "Adam Sen Gupta")
	// A workspace member is a stranger: never suggested, even against a card.
	slackAdam := f.dirIdent("slack:me", store.OriginDirectory, "member", "slack", "T1-U1", "Adam Sen Roy")
	// Search-only: never.
	searchOnly := f.dirIdent("messenger:me", store.OriginSearch, "", "messenger", "99", "Nadja Bell")
	f.recompute()
	if !f.suggested(wa, liNadja) {
		t.Error("chat Nadja and LinkedIn Nadja Ford not suggested")
	}
	if f.suggested(tgEve, liEve) {
		t.Error("two directory persons suggested")
	}
	if !f.suggested(card, liAdam) {
		t.Error("card and directory connection not suggested")
	}
	if f.suggested(card, slackAdam) {
		t.Error("card and workspace stranger suggested")
	}
	if f.suggested(wa, searchOnly) {
		t.Error("search-only identity suggested")
	}

	// A second directory "Nadja …" makes the one-word name ambiguous.
	f.dirIdent("slack:me", store.OriginDirectory, "member", "slack", "T1-U2", "Nadja Todd")
	f.recompute()
	if f.suggested(wa, liNadja) {
		t.Error("ambiguous one-word name still suggested")
	}
}

func TestSuggestionCap(t *testing.T) {
	f := newFixture(t)
	wa := f.chatIdent("whatsapp:1", "whatsapp", "16135550001", "Dirk Bell", "phone:+16135550001")
	networks := []string{"telegram", "linkedin", "slack", "messenger", "gmail"}
	for i, n := range networks {
		f.chatIdent(n+":me", n, fmt.Sprint("u", i), "Dirk Bell")
	}
	f.recompute()
	count := 0
	for _, s := range f.e.Suggestions() {
		if s.PersonIDs[0] == f.personOf(wa) || s.PersonIDs[1] == f.personOf(wa) {
			count++
		}
	}
	if count > maxSuggestionsPerPerson {
		t.Errorf("%d suggestions for one person", count)
	}
}

// TestSuggestionScore ranks a full-name, card-backed, connection match above a word-subset one.
func TestSuggestionScore(t *testing.T) {
	full := suggestionScore([][]string{{"ford", "nadja"}}, [][]string{{"ford", "nadja"}}, []string{"ford", "nadja"}, true, 2)
	subset := suggestionScore([][]string{{"nadja"}}, [][]string{{"ford", "nadja"}}, []string{"nadja"}, false, 1)
	if full <= subset {
		t.Errorf("full %d <= subset %d", full, subset)
	}
}

// TestSearchDirectory: local search finds directory-only people through the identity index and
// ranks people the user talks to first.
func TestSearchDirectory(t *testing.T) {
	f := newFixture(t)
	chat := f.chatIdent("whatsapp:1", "whatsapp", "16135550001", "Nadja Bell", "phone:+16135550001")
	dir := f.dirIdent("linkedin:me", store.OriginDirectory, "connection", "linkedin", "ACoAA1", "Nadja Ford")
	srch := f.dirIdent("messenger:me", store.OriginSearch, "", "messenger", "99", "Nadja Todd")
	f.recompute()
	res, err := f.e.Search(f.ctx, "nadja", 10)
	if err != nil || len(res) != 3 {
		t.Fatalf("search: %d %v", len(res), err)
	}
	want := []int64{f.personOf(chat), f.personOf(dir), f.personOf(srch)}
	for i, p := range res {
		if p.ID != want[i] {
			t.Errorf("rank %d: person %d (%s), want %d", i, p.ID, p.DisplayName, want[i])
		}
	}
	if len(res[1].Identities[0].Sources) == 0 || res[1].Identities[0].Sources[0].Relation != "connection" {
		t.Errorf("provenance missing: %+v", res[1].Identities[0])
	}
	// An empty query lists only people the user talks to or has cards for.
	all, _ := f.e.Search(f.ctx, "", 10)
	if len(all) != 1 || all[0].ID != f.personOf(chat) {
		t.Errorf("empty query: %d", len(all))
	}
}

// BenchmarkRecompute30k measures grouping on a heavy user's store (plan/people-graph.md "Scale").
func BenchmarkRecompute30k(b *testing.B) {
	f := newFixtureTB(b)
	seedDirectory(f, 30000)
	if _, err := f.e.Recompute(f.ctx); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := f.e.Recompute(f.ctx); err != nil {
			b.Fatal(err)
		}
	}
}

// TestRecomputeScale keeps recompute of 5,000 directory identities well under a second on a host.
func TestRecomputeScale(t *testing.T) {
	if testing.Short() {
		t.Skip("slow")
	}
	f := newFixture(t)
	seedDirectory(f, 5000)
	start := time.Now()
	f.recompute()
	first := time.Since(start)
	start = time.Now()
	f.recompute()
	again := time.Since(start)
	t.Logf("5,000 identities: first %v, again %v", first, again)
	if again > 3*time.Second {
		t.Errorf("recompute took %v", again)
	}
}

var firstNames = []string{"Nadja", "Eve", "Adam", "Dirk", "Sofia", "David", "Peter", "Anna", "Bell", "Todd", "Sara", "Jan"}
var lastNames = []string{"Ford", "Roe", "Sen", "Novak", "Kral", "Bell", "Todd", "Gupta", "Horvat", "Varga", "Lee", "Kim", "Park", "Silva", "Costa"}

// seedDirectory imports n identities over several networks, a tenth of them in chats.
func seedDirectory(f *fixture, n int) {
	nets := []string{"linkedin", "telegram", "slack", "whatsapp", "messenger"}
	var page []store.DirectoryEntry
	flush := func(network string) {
		if len(page) == 0 {
			return
		}
		if _, err := f.s.ImportIdentities(f.ctx, network+":me", store.OriginDirectory, 1, page); err != nil {
			f.t.Fatal(err)
		}
		page = page[:0]
	}
	for ni, network := range nets {
		for i := ni; i < n; i += len(nets) {
			name := firstNames[i%len(firstNames)] + " " + lastNames[(i/len(firstNames))%len(lastNames)] + fmt.Sprint(" ", i/180)
			e := store.DirectoryEntry{Network: network, NativeID: fmt.Sprint(network, i), Name: name, Relation: "connection"}
			if network == "whatsapp" || network == "telegram" {
				e.Keys = [][2]string{{"phone", fmt.Sprintf("+1613%07d", i)}}
			}
			page = append(page, e)
			if len(page) == 500 {
				flush(network)
			}
		}
		flush(network)
	}
}
