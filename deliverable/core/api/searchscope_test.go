package api

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"most/core/directory"
	"most/core/store"
)

// netPerson makes a person with a 1:1 on a network and one message in it; it returns the person
// and the conversation.
func netPerson(t *testing.T, c *Core, network, name, native, text string) (int64, int64) {
	t.Helper()
	ctx := context.Background()
	acc := network + ":1"
	_ = c.Store.UpsertAccount(ctx, &store.Account{ID: acc, Kind: "chat", Network: network})
	ident, _, err := c.Store.EnsureIdentity(ctx, network, native, "")
	if err != nil {
		t.Fatal(err)
	}
	_ = c.Store.SetIdentityName(ctx, ident, name)
	res, err := c.Store.DB.Exec(`INSERT INTO most_person (display_name) VALUES (?)`, name)
	if err != nil {
		t.Fatal(err)
	}
	pid, _ := res.LastInsertId()
	_, _ = c.Store.DB.Exec(`INSERT INTO most_person_identity (person_id, identity_id, source) VALUES (?, ?, 'auto')`, pid, ident)
	conv, _, _ := c.Store.EnsureConversation(ctx, "!dm-"+network+native, acc, "dm")
	_ = c.Store.AddConversationIdentity(ctx, conv, ident)
	_, _ = c.Store.DB.Exec(`UPDATE most_conversation SET thread_kind = 'person', thread_person_id = ?, last_activity_ts = ? WHERE id = ?`,
		pid, time.Now().UnixMilli(), conv)
	if _, err = c.Store.InsertItem(ctx, &store.Item{AccountID: acc, ConversationID: conv, Kind: "message",
		NativeID: "$" + network + native, TS: time.Now().Add(-time.Hour).UnixMilli(), Summary: text}, false); err != nil {
		t.Fatal(err)
	}
	return pid, conv
}

func personIDs(rs []*RankedResult) []int64 {
	var out []int64
	for _, r := range rs {
		if r.Person != nil {
			out = append(out, r.Person.ID)
		}
	}
	return out
}

// TestHubSearchFollowsRail (views.md "Search and filters"): with the rail on a network, search
// finds only that network's people and messages, and live search may ask only its accounts; on a
// label, only the labelled threads, and no network.
func TestHubSearchFollowsRail(t *testing.T) {
	c, _ := newBareCore(t)
	tg, _ := netPerson(t, c, "telegram", "Mirka Tele", "mt", "mirka lunch plans")
	wa, _ := netPerson(t, c, "whatsapp", "Mirka Whats", "mw", "mirka lunch plans")
	if all := personIDs(hubSearch(t, c, map[string]any{"query": "mirka"})); len(all) != 2 {
		t.Fatalf("without the rail: %v", all)
	}
	rs := hubSearch(t, c, map[string]any{"query": "mirka", "rail": map[string]any{"networks": []string{"telegram"}}})
	if p := personIDs(rs); len(p) != 1 || p[0] != tg {
		t.Fatalf("telegram rail:\n%s", describe(rs))
	}
	for _, r := range rs {
		if r.Message != nil && r.Message.Item != nil && r.Message.Item.AccountID != "telegram:1" {
			t.Fatalf("a message from another network:\n%s", describe(rs))
		}
	}
	rs = hubSearch(t, c, map[string]any{"query": "lunch", "rail": map[string]any{"account_ids": []string{"whatsapp:1"}}})
	if len(rs) != 1 || rs[0].Message == nil || rs[0].Message.Item.AccountID != "whatsapp:1" {
		t.Fatalf("whatsapp account rail:\n%s", describe(rs))
	}
	sc, err := c.railScopeOf(store.HubFilter{Networks: []string{"telegram"}}, "")
	if err != nil || len(sc.accounts) != 1 || !sc.accounts["telegram:1"] {
		t.Fatalf("live accounts for the telegram rail: %+v %v", sc, err)
	}

	var label store.Label
	_ = json.Unmarshal(call(t, c, "labels.create", map[string]any{"name": "Close", "color": "green"}), &label)
	call(t, c, "thread.set_labels", map[string]any{"thread_id": fmt.Sprintf("p:%d", wa), "label_ids": []int64{label.ID}})
	rs = hubSearch(t, c, map[string]any{"query": "mirka", "rail": map[string]any{"label_ids": []int64{label.ID}}})
	if p := personIDs(rs); len(p) != 1 || p[0] != wa {
		t.Fatalf("label rail:\n%s", describe(rs))
	}
	if sc, _ := c.railScopeOf(store.HubFilter{LabelIDs: []int64{label.ID}}, ""); sc.accounts != nil {
		t.Fatalf("a label asks networks: %+v", sc.accounts)
	}
	// Archived: the full search, scoped to the archived threads (views.md "Channel rail").
	call(t, c, "thread.archive", map[string]any{"thread_id": fmt.Sprintf("p:%d", tg)})
	rs = hubSearch(t, c, map[string]any{"query": "lunch", "rail": map[string]any{"archived_only": true}})
	if len(rs) != 1 || rs[0].Message == nil || rs[0].Message.Item.AccountID != "telegram:1" {
		t.Fatalf("archived rail:\n%s", describe(rs))
	}
	if p := personIDs(hubSearch(t, c, map[string]any{"query": "mirka", "rail": map[string]any{"archived_only": true}})); len(p) != 1 || p[0] != tg {
		t.Fatalf("archived people: %v", p)
	}
	// Type chips follow the rail too.
	_, waConv := netPerson(t, c, "whatsapp", "Link Sender", "ls", "see https://example.com")
	if rs := hubSearch(t, c, map[string]any{"query": "", "types": []string{"link"}}); len(rs) != 1 || rs[0].Message.Item.ConversationID != waConv {
		t.Fatalf("links:\n%s", describe(rs))
	}
	if rs := hubSearch(t, c, map[string]any{"query": "", "types": []string{"link"}, "rail": map[string]any{"networks": []string{"telegram"}}}); len(rs) != 0 {
		t.Fatalf("links under the telegram rail:\n%s", describe(rs))
	}
}

func TestHubSearchBrowsesSavedRailContacts(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := context.Background()
	for _, a := range []store.Account{
		{ID: "steam:one", Kind: "chat", Network: "steam"},
		{ID: "steam:two", Kind: "chat", Network: "steam"},
		{ID: "telegram:one", Kind: "chat", Network: "telegram"},
	} {
		if err := c.Store.UpsertAccount(ctx, &a); err != nil {
			t.Fatal(err)
		}
	}
	add := func(account, origin, network, id, name string) {
		t.Helper()
		if _, err := c.Store.ImportIdentities(ctx, account, origin, 1, []store.DirectoryEntry{
			{Network: network, NativeID: id, Name: name, Relation: "friend"},
		}); err != nil {
			t.Fatal(err)
		}
	}
	add("steam:one", store.OriginDirectory, "steam", "alice", "Alice")
	add("steam:two", store.OriginDirectory, "steam", "bob", "Bob")
	add("steam:one", store.OriginSearch, "steam", "stranger", "Abe")
	add("telegram:one", store.OriginDirectory, "telegram", "other", "Adam")
	if _, err := c.people.Recompute(ctx); err != nil {
		t.Fatal(err)
	}
	profile, err := c.Store.CreateProfile(ctx, "One", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Store.SetAccountMember(ctx, profile.ID, "steam:one", true); err != nil {
		t.Fatal(err)
	}
	search := func(p searchQueryParams, name string, nextOffset int) {
		t.Helper()
		p.Scope = "hub"
		var res SearchResponse
		if err := json.Unmarshal(call(t, c, "search.query", p), &res); err != nil {
			t.Fatal(err)
		}
		if len(res.Live) != 0 || res.NextOffset != nextOffset {
			t.Fatalf("expected local results and offset %d, got live %v and offset %d", nextOffset, res.Live, res.NextOffset)
		}
		if name == "" {
			if len(res.Results) != 0 {
				t.Fatalf("expected no results:\n%s", describe(res.Results))
			}
			return
		}
		if len(res.Results) != 1 || res.Results[0].Person == nil || res.Results[0].Person.DisplayName != name ||
			res.Results[0].PersonThread != nil {
			t.Fatalf("expected contact without a conversation for %q:\n%s", name, describe(res.Results))
		}
	}
	steam := &store.HubFilter{Networks: []string{"steam"}}
	secondAccount := &store.HubFilter{AccountIDs: []string{"steam:two"}}
	search(searchQueryParams{Rail: steam, Limit: 1, Live: true}, "Alice", 1)
	search(searchQueryParams{Rail: steam, Limit: 1, Offset: 1}, "Bob", 0)
	search(searchQueryParams{Rail: secondAccount}, "Bob", 0)
	search(searchQueryParams{Rail: secondAccount, ProfileID: profile.ID}, "", 0)
	search(searchQueryParams{Rail: steam, ProfileID: profile.ID}, "Alice", 0)
	search(searchQueryParams{Rail: steam, ProfileID: profile.ID, Query: "ali"}, "Alice", 0)
	search(searchQueryParams{Rail: &store.HubFilter{Networks: []string{"steam"}, ArchivedOnly: true}}, "", 0)
	search(searchQueryParams{}, "", 0)
}

// TestLiveResultsRanked (views.md "Ranking"): live hits from several networks are scored on one
// scale, a known person above a stranger, and never above a local person or group matching at a
// word start.
func TestLiveResultsRanked(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := context.Background()
	ids, err := c.Store.ImportIdentities(ctx, "linkedin:me", store.OriginDirectory, 1, []store.DirectoryEntry{
		{Network: "linkedin", NativeID: "L1", Name: "Rasto Known", Relation: "connection"},
	})
	if err != nil || len(ids) != 1 {
		t.Fatal(ids, err)
	}
	if _, err = c.people.Recompute(ctx); err != nil {
		t.Fatal(err)
	}
	var knownPerson int64
	_ = c.Store.DB.QueryRow(`SELECT person_id FROM most_person_identity WHERE identity_id = ?`, ids[0]).Scan(&knownPerson)
	if knownPerson == 0 {
		t.Fatal("no person for the connection")
	}
	r := directory.Result{Query: "rasto", Hits: []*directory.Hit{
		{IdentityID: 900, Name: "Rasto Stranger", Network: "telegram", AccountID: "telegram:1"},
		{IdentityID: ids[0], PersonID: knownPerson, Name: "Rasto Known", Network: "linkedin", AccountID: "linkedin:me"},
		{IdentityID: 901, Name: "Someone Else", Handle: "@rasto99", Network: "telegram", AccountID: "telegram:1"},
		{IdentityID: 902, Name: "Unrelated", Network: "whatsapp", AccountID: "whatsapp:1"},
	}}
	c.scoreLive(&r)
	stranger, friend, handle, other := r.Hits[0].Score, r.Hits[1].Score, r.Hits[2].Score, r.Hits[3].Score
	if !(friend > stranger && stranger > handle && handle > other && other > 0) {
		t.Fatalf("live order: friend %v stranger %v handle %v other %v", friend, stranger, handle, other)
	}
	localStranger := score("person", matchWordPrefix, fieldName, closeness(closenessIn{tierRank: 4}, 0), 0)
	localGroup := score("chat", matchWordPrefix, fieldName, 0, 0)
	for _, h := range r.Hits {
		if h.Score > liveCap || h.Score >= localStranger || h.Score >= localGroup {
			t.Fatalf("live %v ranks with local %v / %v", h.Score, localStranger, localGroup)
		}
	}
}
