package api

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"most/core/store"
)

func dmOf(t testing.TB, c *Core, native string) int64 {
	t.Helper()
	var id int64
	if err := c.Store.DB.QueryRow(`SELECT id FROM most_conversation WHERE native_id = ?`, "!dm-"+native+":most.local").Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func addItem(t testing.TB, c *Core, conv int64, native, kind, summary string, payload map[string]any, age time.Duration) int64 {
	t.Helper()
	raw, _ := json.Marshal(payload)
	if payload == nil {
		raw = []byte("{}")
	}
	it := &store.Item{AccountID: "whatsapp:1", ConversationID: conv, Kind: kind, NativeID: native, TS: time.Now().Add(-age).UnixMilli(),
		Summary: summary, Payload: raw}
	if _, err := c.Store.InsertItem(context.Background(), it, false); err != nil {
		t.Fatal(err)
	}
	return it.ID
}

func hubSearch(t *testing.T, c *Core, params map[string]any) []*RankedResult {
	t.Helper()
	params["scope"] = "hub"
	var res SearchResponse
	if err := json.Unmarshal(call(t, c, "search.query", params), &res); err != nil {
		t.Fatal(err)
	}
	return res.Results
}

func describe(rs []*RankedResult) string {
	var b strings.Builder
	for _, r := range rs {
		switch r.Kind {
		case "person":
			fmt.Fprintf(&b, "person %s (%s) %.1f\n", r.Person.DisplayName, r.Reason, r.Score)
		case "chat":
			fmt.Fprintf(&b, "chat %s %.1f\n", r.Chat.Title, r.Score)
		case "tracking":
			fmt.Fprintf(&b, "tracking %s %s %.1f\n", r.Type, r.Tracking.Summary, r.Score)
		default:
			fmt.Fprintf(&b, "%s %q %.1f\n", r.Type, r.Message.Text, r.Score)
		}
	}
	return b.String()
}

// TestHubSearchRanked (views.md "Hub search"): one list where a person's exact name comes before a
// directory namesake, a typo still finds a name, messages follow; type chips keep only their type,
// with or without a query; a voice note is found by its transcript; Graph finds people by employer
// and city with the reason.
func TestHubSearchRanked(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := context.Background()
	broadcastPerson(t, c, "Nadja Bell", "nadja", true)
	if id, _ := c.Store.IdentityByMXID(ctx, "@whatsapp_nadja:most.local"); id != nil {
		_ = c.Store.SetIdentityName(ctx, id.ID, "Nadja Bell")
	}
	if _, err := c.Store.ImportIdentities(ctx, "linkedin:me", store.OriginDirectory, 1, []store.DirectoryEntry{
		{Network: "linkedin", NativeID: "ACoAA1", Name: "Nadja Ford", Relation: "connection"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.people.Recompute(ctx); err != nil {
		t.Fatal(err)
	}
	broadcastPerson(t, c, "Bartholomew Quill", "bart", false)
	if id, _ := c.Store.IdentityByMXID(ctx, "@whatsapp_bart:most.local"); id != nil {
		_ = c.Store.SetIdentityName(ctx, id.ID, "Bartholomew Quill")
	}
	dm := dmOf(t, c, "nadja")
	addItem(t, c, dm, "$photo", "message", "Photo: the lake", map[string]any{"msgtype": "m.image", "body": "lake.jpg", "filename": "lake.jpg"}, 2*time.Hour)
	addItem(t, c, dm, "$video", "message", "Video: the lake", map[string]any{"msgtype": "m.video"}, 150*time.Minute)
	addItem(t, c, dm, "$file", "message", "File: lake-plan.pdf", map[string]any{"msgtype": "m.file", "body": "lake-plan.pdf"}, 3*time.Hour)
	addItem(t, c, dm, "$link", "message", "the lake https://example.com/lake", map[string]any{"msgtype": "m.text"}, 4*time.Hour)
	addItem(t, c, dm, "$loc", "message", "Location: Lake shore", map[string]any{"msgtype": "m.location"}, 5*time.Hour)
	voice := addItem(t, c, dm, "$voice", "message", "Voice message", map[string]any{"msgtype": "m.audio", "org.matrix.msc3245.voice": map[string]any{}}, 6*time.Hour)
	if _, err := c.Store.PutItemText(ctx, &store.ItemText{ItemID: voice, Kind: "transcript", Lang: "en", Text: "meet me by the boathouse tomorrow"}); err != nil {
		t.Fatal(err)
	}

	rs := hubSearch(t, c, map[string]any{"query": "nadja"})
	if len(rs) < 2 || rs[0].Kind != "person" || rs[0].Person.DisplayName != "Nadja Bell" ||
		rs[1].Kind != "person" || rs[1].Person.DisplayName != "Nadja Ford" {
		t.Fatalf("nadja:\n%s", describe(rs))
	}
	if !strings.Contains(rs[1].Reason, "connections") {
		t.Errorf("the directory person's reason %q", rs[1].Reason)
	}
	if rs := hubSearch(t, c, map[string]any{"query": "bartholmew"}); len(rs) == 0 || rs[0].Kind != "person" || rs[0].Person.DisplayName != "Bartholomew Quill" {
		t.Fatalf("typo:\n%s", describe(rs))
	}

	rs = hubSearch(t, c, map[string]any{"query": "lake"})
	types := map[string]bool{}
	for _, r := range rs {
		if r.Kind == "message" {
			types[r.Type] = true
			if r.Message.Item == nil {
				t.Fatalf("message without its item: %+v", r)
			}
		}
	}
	for _, want := range []string{"photo", "video", "file", "link", "location"} {
		if !types[want] {
			t.Errorf("lake has no %s result:\n%s", want, describe(rs))
		}
	}
	for _, mediaType := range []string{store.TypePhoto, store.TypeVideo} {
		if rs := hubSearch(t, c, map[string]any{"types": []string{mediaType}}); len(rs) != 1 || rs[0].Type != mediaType {
			t.Fatalf("%s only:\n%s", mediaType, describe(rs))
		}
	}
	if rs := hubSearch(t, c, map[string]any{"query": "lake", "types": []string{"media"}}); len(rs) != 2 {
		t.Fatalf("combined media:\n%s", describe(rs))
	}
	if rs := hubSearch(t, c, map[string]any{"query": "", "types": []string{"link", "location"}}); len(rs) != 2 || rs[0].Type != "link" || rs[1].Type != "location" {
		t.Fatalf("links and locations, newest first:\n%s", describe(rs))
	}
	if rs := hubSearch(t, c, map[string]any{"query": "boathouse", "types": []string{"audio"}}); len(rs) != 1 || rs[0].Message.Ref != voice ||
		!strings.Contains(rs[0].Message.Snippet, "[boathouse]") {
		t.Fatalf("transcript:\n%s", describe(rs))
	}
	if _, err := c.Store.DeleteItemText(ctx, voice, "transcript"); err != nil {
		t.Fatal(err)
	}
	if rs := hubSearch(t, c, map[string]any{"query": "boathouse"}); len(rs) != 0 {
		t.Fatalf("a deleted transcript still matches:\n%s", describe(rs))
	}

	// Graph: employer and city from a contact card.
	call(t, c, "contacts.device_sync", map[string]any{"network": "androidcontacts", "region": "SK", "contacts": []map[string]any{{
		"key": "eva", "name": "Eva Novak", "phones": []string{"+421900000002"}, "company": "Initech",
		"addresses": []map[string]any{{"city": "Bratislava", "country": "Slovakia"}},
	}}})
	if _, err := c.people.Recompute(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := c.graph.SearchIndexNow(ctx); err != nil {
		t.Fatal(err)
	}
	for q, reason := range map[string]string{"initech": "Works at Initech", "bratislava": "Lives in Bratislava", "slovakia": "Lives in Bratislava, Slovakia"} {
		rs := hubSearch(t, c, map[string]any{"query": q})
		if len(rs) == 0 || rs[0].Kind != "person" || rs[0].Person.DisplayName != "Eva Novak" || rs[0].Reason != reason {
			t.Fatalf("%s:\n%s", q, describe(rs))
		}
	}
	// Profile scope: a profile without Eva's conversation does not list her.
	var prof struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(call(t, c, "profiles.create", map[string]any{"name": "Work"}), &prof)
	if rs := hubSearch(t, c, map[string]any{"query": "initech", "profile_id": prof.ID}); len(rs) != 0 {
		t.Fatalf("out of profile:\n%s", describe(rs))
	}
}

func TestHubSearchOpensOneMergedPersonAcrossNetworks(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := context.Background()
	alice, wa := netPerson(t, c, "whatsapp", "Alice Brook", "alice-wa", "copper mosaic from one channel")
	alias, tg := netPerson(t, c, "telegram", "Alicia Reed", "alice-tg", "copper mosaic from another channel")
	var merged struct {
		PersonID int64 `json:"person_id"`
	}
	if err := json.Unmarshal(call(t, c, "people.merge", map[string]any{"person_ids": []int64{alice, alias}}), &merged); err != nil {
		t.Fatal(err)
	}
	call(t, c, "people.rename", map[string]any{"person_id": merged.PersonID, "name": "Alice Example"})
	for _, conv := range []int64{wa, tg} {
		if err := c.Store.SetConversationTitle(ctx, conv, "Canal Quill"); err != nil {
			t.Fatal(err)
		}
	}
	for _, query := range []string{"Alice Example", "Alicia Reed", "Canal Quill"} {
		rows := hubSearch(t, c, map[string]any{"query": query, "profile_id": store.EverythingProfile})
		if len(rows) != 1 || rows[0].Kind != "person" || rows[0].Person == nil || rows[0].Person.ID != merged.PersonID {
			t.Fatalf("query %q did not return one canonical result: %+v", query, rows)
		}
		chat := rows[0].Chat
		if chat == nil || chat.Kind != "person" || chat.PersonID == nil || *chat.PersonID != merged.PersonID ||
			len(chat.ConversationIDs) != 2 || len(chat.Networks) != 2 || chat.Title != "Alice Example" {
			t.Fatalf("query %q did not keep the combined thread: %+v", query, chat)
		}
	}
	var timeline []*store.TimelineEntry
	if err := json.Unmarshal(call(t, c, "person.timeline", map[string]any{"person_id": merged.PersonID}), &timeline); err != nil {
		t.Fatal(err)
	}
	networks := map[string]bool{}
	for _, entry := range timeline {
		networks[entry.Network] = true
	}
	if !networks["whatsapp"] || !networks["telegram"] || len(timeline) != 2 {
		t.Fatalf("combined timeline has %d rows across %d networks", len(timeline), len(networks))
	}
	rows := hubSearch(t, c, map[string]any{"query": "copper mosaic"})
	if len(rows) != 2 || rows[0].Message == nil || rows[1].Message == nil || rows[0].Message.Ref == rows[1].Message.Ref {
		t.Fatalf("individual matches lost: %+v", rows)
	}
	rows = hubSearch(t, c, map[string]any{"query": "Alice Example", "rail": store.HubFilter{Networks: []string{"whatsapp"}}})
	if len(rows) != 1 || rows[0].Person == nil || rows[0].Person.ID != merged.PersonID || rows[0].Chat != nil {
		t.Fatalf("network search changed the scoped person behavior: %+v", rows)
	}
	if target := rows[0].PersonThread; target == nil || len(target.ConversationIDs) != 1 || target.ConversationIDs[0] != wa || target.ConversationID != wa {
		t.Fatal("contact actions must use only the WhatsApp conversation under the WhatsApp rail")
	}
	bob, bobDM := netPerson(t, c, "whatsapp", "Bob Dune", "bob-dune", "hello")
	rows = hubSearch(t, c, map[string]any{"query": "Bob Dune"})
	if len(rows) != 1 || rows[0].Person == nil || rows[0].Person.ID != bob || rows[0].Chat != nil {
		t.Fatalf("unmerged person's result changed: %+v", rows)
	}
	if target := rows[0].PersonThread; target == nil || target.Kind != "person" || target.ConversationID != bobDM {
		t.Fatal("the single chat must be available for contact actions")
	}
	rows = hubSearch(t, c, map[string]any{"query": "Bob Dune", "rail": store.HubFilter{Networks: []string{"telegram"}}})
	if len(rows) != 0 {
		t.Fatal("a chat outside the search scope supplied a result or action target")
	}
}

func TestLinkedInHubFullNamesUseAnEligibleSavedAlias(t *testing.T) {
	c, _ := newBareCore(t)
	const work = "linkedin:work-fixture"
	const outside = "linkedin:outside-fixture"
	for _, owner := range []string{work, outside} {
		if err := c.Store.UpsertAccount(c.ctx, &store.Account{ID: owner, Network: "linkedin", Kind: "chat"}); err != nil {
			t.Fatal(err)
		}
	}
	var profile store.Profile
	if err := json.Unmarshal(call(t, c, "profiles.create", map[string]any{"name": "Work"}), &profile); err != nil {
		t.Fatal(err)
	}
	call(t, c, "profiles.set_account", map[string]any{"profile_id": profile.ID, "account_id": work, "member": true})
	importCSV := func(owner, rows string) {
		path := filepath.Join(t.TempDir(), "Connections.csv")
		contents := "First Name,Last Name,URL,Connected On\n" + rows
		if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
		call(t, c, "directory.import", map[string]any{"account_id": owner, "path": path})
	}
	importCSV(work, "Nóra,Reed,https://www.linkedin.com/in/nora-fixture,11 Feb 2024\n"+
		"Marta,Willow,https://www.linkedin.com/in/marta-fixture,12 Feb 2024\n"+
		"Oren,,https://www.linkedin.com/in/oren-fixture,12 Feb 2024\n"+
		",Marsh,https://www.linkedin.com/in/marsh-fixture,12 Feb 2024\n")
	importCSV(outside, "Hazel,Reed,https://www.linkedin.com/in/hazel-fixture,11 Feb 2024\n")
	if _, err := c.people.Recompute(c.ctx); err != nil {
		t.Fatal(err)
	}
	search := func(query string) []*RankedResult {
		return hubSearch(t, c, map[string]any{"query": query, "profile_id": profile.ID,
			"rail": store.HubFilter{Networks: []string{"linkedin"}}, "live": false})
	}
	one := func(query string) int64 {
		t.Helper()
		hits := search(query)
		if len(hits) != 1 || hits[0].Person == nil {
			t.Fatalf("%q should return one local person:\n%s", query, describe(hits))
		}
		return hits[0].Person.ID
	}
	merge := func(a, b int64, label string) int64 {
		t.Helper()
		var merged struct {
			ID int64 `json:"person_id"`
		}
		if err := json.Unmarshal(call(t, c, "people.merge", map[string]any{"person_ids": []int64{a, b}}), &merged); err != nil {
			t.Fatal(err)
		}
		call(t, c, "people.rename", map[string]any{"person_id": merged.ID, "name": label})
		return merged.ID
	}
	known := merge(one("Nóra Reed"), one("Marta Willow"), "Lab contact")
	for _, query := range []string{"Nora Reed", "Reed Nora", "Nor Ree", "NORA   REED"} {
		if matched := one(query); matched != known {
			t.Fatalf("%q did not resolve the same merged archive contact", query)
		}
	}
	merge(one("Oren"), one("Marsh"), "Two aliases")
	for _, query := range []string{"Hazel Reed", "Nora Willow", "Oren Marsh"} {
		if hits := search(query); len(hits) != 0 {
			t.Fatalf("%q should not match out of profile or join separate names:\n%s", query, describe(hits))
		}
	}
}

func TestHubSearchKeepsOneMergedGroupResult(t *testing.T) {
	c, _ := newBareCore(t)
	first := groupConversation(t, c, "!garden-first:example.com", "Garden Circle")
	second := groupConversation(t, c, "!garden-second:example.com", "Garden Circle")
	if _, err := c.people.Recompute(context.Background()); err != nil {
		t.Fatal(err)
	}
	var merged struct {
		ConversationID int64 `json:"conversation_id"`
	}
	if err := json.Unmarshal(call(t, c, "groups.merge", map[string]any{"conversation_ids": []int64{first, second}}), &merged); err != nil {
		t.Fatal(err)
	}
	rows := hubSearch(t, c, map[string]any{"query": "Garden Circle"})
	if len(rows) != 1 || rows[0].Kind != "chat" || rows[0].Chat == nil || rows[0].Chat.GroupID != merged.ConversationID ||
		len(rows[0].Chat.ConversationIDs) != 2 {
		t.Fatalf("merged group result changed: %+v", rows)
	}
}

func TestHubSearchRanksCompactGroupTitles(t *testing.T) {
	c, _ := newBareCore(t)
	compact := groupConversation(t, c, "!ridge-alumni:example.com", "Cedar-Ridge 4 Alumni")
	exact := groupConversation(t, c, "!ridge-exact:example.com", "CedarRidge")
	prefix := groupConversation(t, c, "!ridge-prefix:example.com", "CedarRidge Council")
	if _, err := c.people.Recompute(c.ctx); err != nil {
		t.Fatal(err)
	}
	var response SearchResponse
	if err := json.Unmarshal(call(t, c, "search.query", map[string]any{"scope": "hub", "query": "cedarridge"}), &response); err != nil {
		t.Fatal(err)
	}
	var ranked, chats []int64
	for _, row := range response.Results {
		if row.Kind == "chat" {
			ranked = append(ranked, row.Chat.ConversationID)
		}
	}
	for _, row := range response.Chats {
		chats = append(chats, row.ConversationID)
	}
	want := []int64{exact, prefix, compact}
	if !slices.Equal(ranked, want) || !slices.Equal(chats, want) {
		t.Fatalf("want exact, prefix, then compact title: ranked %v, chats %v", ranked, chats)
	}
	rows := hubSearch(t, c, map[string]any{"query": "cxdarxidge"})
	if !slices.ContainsFunc(rows, func(row *RankedResult) bool { return row.Chat != nil && row.Chat.ConversationID == compact }) {
		t.Fatalf("two edits should still find a joined group title:\n%s", describe(rows))
	}
}

func TestHubSearchMergedGroupAliasesFollowScope(t *testing.T) {
	c, _ := newBareCore(t)
	local := groupConversation(t, c, "!ridge-alumni:example.com", "Cedar-Ridge 4 Alumni")
	const otherAccount = "telegram:1"
	if err := c.Store.UpsertAccount(c.ctx, &store.Account{ID: otherAccount, Kind: "chat", Network: "telegram"}); err != nil {
		t.Fatal(err)
	}
	native := "!orchard-team:example.com"
	other, _, err := c.Store.EnsureConversation(c.ctx, native, otherAccount, "group")
	if err != nil {
		t.Fatal(err)
	}
	if err = c.Store.SetConversationTitle(c.ctx, other, "Apple-Orchard Crew"); err != nil {
		t.Fatal(err)
	}
	if _, err = c.Store.InsertItem(c.ctx, &store.Item{AccountID: otherAccount, ConversationID: other, Kind: "message",
		NativeID: native + "/1", TS: c.now().UnixMilli(), Summary: "hi"}, true); err != nil {
		t.Fatal(err)
	}
	if _, err = c.people.Recompute(c.ctx); err != nil {
		t.Fatal(err)
	}
	call(t, c, "groups.merge", map[string]any{"conversation_ids": []int64{local, other}})
	call(t, c, "group.set_name", map[string]any{"conversation_id": local, "name": "Red-Maple Council"})
	profile, err := c.Store.CreateProfile(c.ctx, "Test profile", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err = c.Store.SetAccountMember(c.ctx, profile.ID, otherAccount, true); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"redmaple", "cedarridge", "appleorchard"} {
		rows := hubSearch(t, c, map[string]any{"query": q})
		if len(rows) != 1 || rows[0].Chat == nil || len(rows[0].Chat.ConversationIDs) != 2 || rows[0].Chat.Title != "Red-Maple Council" {
			t.Fatalf("query %q should find one merged group:\n%s", q, describe(rows))
		}
	}
	for _, scope := range []map[string]any{
		{"profile_id": profile.ID},
		{"rail": store.HubFilter{AccountIDs: []string{otherAccount}}},
		{"profile_id": profile.ID, "rail": store.HubFilter{Networks: []string{"telegram"}}},
	} {
		scope["query"] = "cedarridge"
		if rows := hubSearch(t, c, scope); len(rows) != 0 {
			t.Fatalf("an excluded native group title matched in scope %v:\n%s", scope, describe(rows))
		}
		scope["query"] = "appleorchard"
		rows := hubSearch(t, c, scope)
		if len(rows) != 1 || rows[0].Chat == nil || !slices.Equal(rows[0].Chat.ConversationIDs, []int64{other}) {
			t.Fatalf("visible native group title did not keep only its scoped chat in %v:\n%s", scope, describe(rows))
		}
	}
}

func TestHubSearchSelfProfile(t *testing.T) {
	c, _ := newBareCore(t)
	me := func() *int64 {
		t.Helper()
		var res struct {
			PersonID *int64 `json:"person_id"`
		}
		if err := json.Unmarshal(call(t, c, "people.me", nil), &res); err != nil {
			t.Fatal(err)
		}
		return res.PersonID
	}
	if id := me(); id != nil {
		t.Fatalf("empty store has a self profile: %d", *id)
	}
	ctx := context.Background()
	if _, err := c.Store.ImportIdentities(ctx, "linkedin:me", store.OriginDirectory, 1, []store.DirectoryEntry{
		{Network: "linkedin", NativeID: "alice", Name: "Alice Example", Relation: "connection"},
		{Network: "linkedin", NativeID: "ali", Name: "Ali Example", Relation: "connection"},
		{Network: "linkedin", NativeID: "bob", Name: "Bob Example", Relation: "connection"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.people.Recompute(ctx); err != nil {
		t.Fatal(err)
	}
	ids := map[string]int64{}
	for _, name := range []string{"Alice Example", "Ali Example", "Bob Example"} {
		var idsForName int64
		if err := c.Store.DB.QueryRow(`SELECT id FROM most_person WHERE display_name = ?`, name).Scan(&idsForName); err != nil {
			t.Fatal(err)
		}
		ids[name] = idsForName
	}
	call(t, c, "people.self_mark", map[string]any{"person_ids": []int64{ids["Alice Example"], ids["Ali Example"]}})
	want := min(ids["Alice Example"], ids["Ali Example"])
	if id := me(); id == nil || *id != want {
		t.Fatalf("primary self profile: %v, want %d", id, want)
	}
	var prof struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(call(t, c, "profiles.create", map[string]any{"name": "Work"}), &prof); err != nil {
		t.Fatal(err)
	}
	for _, params := range []map[string]any{
		{"query": "Alice Example"}, {"query": "Ali Example"}, {"query": "example"},
		{"query": " ME "}, {"query": "you", "profile_id": prof.ID},
	} {
		rs := hubSearch(t, c, params)
		n := 0
		for _, r := range rs {
			if r.Person != nil && r.Person.IsSelf {
				n++
				if r.Person.ID != want || r.Reason != "Your profile" || len(r.Person.Reach) != 0 {
					t.Errorf("wrong self result for %v: %+v", params, r)
				}
			}
		}
		if n != 1 {
			t.Errorf("want exactly one self result for %v:\n%s", params, describe(rs))
		}
	}
	for _, params := range []map[string]any{
		{"query": "Alice Example", "types": []string{"media"}},
		{"query": "Alice Example", "rail": store.HubFilter{Networks: []string{"linkedin"}}},
		{"query": "me elsewhere"},
	} {
		for _, r := range hubSearch(t, c, params) {
			if r.Person != nil && r.Person.IsSelf {
				t.Errorf("unexpected self result for %v", params)
			}
		}
	}
	for _, scope := range []string{"new_conversation", "merge", "directory"} {
		var res SearchResponse
		if err := json.Unmarshal(call(t, c, "search.query", map[string]any{"scope": scope, "query": "example"}), &res); err != nil {
			t.Fatal(err)
		}
		for _, p := range res.People {
			if p.IsSelf {
				t.Errorf("%s search exposed a self profile", scope)
			}
		}
	}
}

// fakeWord makes a pronounceable made-up word, so the fixture holds no real names.
func fakeWord(r *rand.Rand) string {
	cons, vow := "bcdfghklmnprstvz", "aeiou"
	n := 2 + r.Intn(2)
	var b strings.Builder
	for i := 0; i < n; i++ {
		b.WriteByte(cons[r.Intn(len(cons))])
		b.WriteByte(vow[r.Intn(len(vow))])
	}
	return b.String()
}

// seedSearchFixture fills a core with about 1,600 people and 15,000 items, a third of them in one
// long thread.
func seedSearchFixture(b testing.TB, c *Core) {
	b.Helper()
	ctx := context.Background()
	r := rand.New(rand.NewSource(1))
	vocab := make([]string, 400)
	for i := range vocab {
		vocab[i] = fakeWord(r)
	}
	_ = c.Store.UpsertAccount(ctx, &store.Account{ID: "whatsapp:1", Kind: "chat", Network: "whatsapp"})
	tx, err := c.Store.DB.Begin()
	if err != nil {
		b.Fatal(err)
	}
	var convs []int64
	for i := 0; i < 1600; i++ {
		name := strings.Title(fakeWord(r)) + " " + strings.Title(fakeWord(r)) //nolint:staticcheck
		tier := []string{"engaged", "card", "directory"}[i%3]
		res, err := tx.Exec(`INSERT INTO most_identity (network, native_id, display_name) VALUES ('whatsapp', ?, ?)`, fmt.Sprint("n", i), name)
		if err != nil {
			b.Fatal(err)
		}
		ident, _ := res.LastInsertId()
		res, _ = tx.Exec(`INSERT INTO most_person (display_name, tier) VALUES (?, ?)`, name, tier)
		pid, _ := res.LastInsertId()
		_, _ = tx.Exec(`INSERT INTO most_person_identity (person_id, identity_id, source) VALUES (?, ?, 'auto')`, pid, ident)
		if i < 400 {
			res, _ = tx.Exec(`INSERT INTO most_conversation (account_id, native_id, kind, title, thread_kind, thread_person_id, last_activity_ts)
				VALUES ('whatsapp:1', ?, 'dm', ?, 'person', ?, ?)`, fmt.Sprint("!dm", i), name, pid, time.Now().UnixMilli())
			cid, _ := res.LastInsertId()
			_, _ = tx.Exec(`INSERT INTO most_conversation_identity (conversation_id, identity_id) VALUES (?, ?)`, cid, ident)
			convs = append(convs, cid)
		}
	}
	for g := 0; g < 30; g++ {
		res, _ := tx.Exec(`INSERT INTO most_conversation (account_id, native_id, kind, title, thread_kind, last_activity_ts)
			VALUES ('whatsapp:1', ?, 'group', ?, 'group', ?)`, fmt.Sprint("!grp", g), strings.Title(fakeWord(r))+" group", time.Now().UnixMilli()) //nolint:staticcheck
		cid, _ := res.LastInsertId()
		convs = append(convs, cid)
	}
	big := convs[len(convs)-1]
	nowMS := time.Now().UnixMilli()
	for i := 0; i < 15000; i++ {
		conv := convs[r.Intn(len(convs))]
		if i%3 == 0 {
			conv = big
		}
		words := make([]string, 4+r.Intn(12))
		for j := range words {
			words[j] = vocab[r.Intn(len(vocab))]
		}
		payload := `{"msgtype":"m.text"}`
		switch i % 20 {
		case 1:
			payload = `{"msgtype":"m.image"}`
		case 2:
			payload = `{"msgtype":"m.file"}`
		}
		if _, err := tx.Exec(`INSERT INTO most_item (account_id, conversation_id, kind, native_id, ts, summary, payload)
			VALUES ('whatsapp:1', ?, 'message', ?, ?, ?, ?)`, conv, fmt.Sprint("$", i), nowMS-int64(i)*60_000, strings.Join(words, " "), payload); err != nil {
			b.Fatal(err)
		}
	}
	if err = tx.Commit(); err != nil {
		b.Fatal(err)
	}
}

// BenchmarkHubSearch (views.md "Hub search"): typical queries on about 15,000 items and 1,600
// people stay under about 100 ms each.
func BenchmarkHubSearch(b *testing.B) {
	c, _ := newBareCore(b)
	seedSearchFixture(b, c)
	r := rand.New(rand.NewSource(2))
	queries := []string{"ba", "kemo", "lupa sito", "zadi", "gro"}
	for i := 0; i < 5; i++ {
		queries = append(queries, fakeWord(r))
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		q := queries[i%len(queries)]
		if _, err := c.searchQuery(searchQueryParams{Query: q, Scope: "hub"}); err != nil {
			b.Fatal(err)
		}
	}
}

// TestHubSearchSpeed keeps typical queries on the benchmark's fixture well under the budget, with
// room for a slower phone and a loaded test machine.
func TestHubSearchSpeed(t *testing.T) {
	if testing.Short() {
		t.Skip("slow fixture")
	}
	c, _ := newBareCore(t)
	seedSearchFixture(t, c)
	var worst time.Duration
	for _, q := range []string{"ba", "kemo", "lupa sito", "zadi", "gro", "bartholmew"} {
		start := time.Now()
		res, err := c.searchQuery(searchQueryParams{Query: q, Scope: "hub"})
		if err != nil {
			t.Fatal(err)
		}
		d := time.Since(start)
		worst = max(worst, d)
		t.Logf("%q: %d results in %v", q, len(res.Results), d)
	}
	if worst > 400*time.Millisecond {
		t.Fatalf("slowest query took %v", worst)
	}
}

// TestHubSearchNotBehindWriters (architecture.md "The UI's reads"): search reads through the
// read pool, so a writer holding the write lock (a people recomputation, a reply-bank write) or a
// recomputation in progress never delays it.
func TestHubSearchNotBehindWriters(t *testing.T) {
	c, _ := newBareCore(t)
	seedSearchFixture(t, c)
	ctx := context.Background()
	// A writer holds the write lock for the whole test, as a long recomputation would.
	conn, err := c.Store.DB.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err = conn.ExecContext(ctx, `BEGIN IMMEDIATE`); err != nil {
		t.Fatal(err)
	}
	defer conn.ExecContext(ctx, `ROLLBACK`) //nolint:errcheck
	if _, err = conn.ExecContext(ctx, `UPDATE most_person SET display_name = display_name WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	// And the people engine recomputes in the background meanwhile.
	go func() { _, _ = c.people.Recompute(context.Background()) }()
	for _, q := range []string{"ba", "kemo", "zadi"} {
		start := time.Now()
		done := make(chan error, 1)
		go func() {
			_, err := c.searchQuery(searchQueryParams{Query: q, Scope: "hub"})
			done <- err
		}()
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("%q waited behind the writer", q)
		}
		if d := time.Since(start); d > 400*time.Millisecond {
			t.Fatalf("%q took %v behind a writer", q, d)
		}
	}
}
