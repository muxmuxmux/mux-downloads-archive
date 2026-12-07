package api

import (
	"encoding/json"
	"strings"
	"testing"

	"most/core/people"
	"most/core/store"
)

func TestDismissedSuggestionsShowsExistingPeopleAndGroupOperations(t *testing.T) {
	c, _ := newBareCore(t)
	account := &store.Account{ID: "whatsapp:example", Network: "whatsapp", Kind: "chat"}
	if err := c.Store.UpsertAccount(c.ctx, account); err != nil {
		t.Fatal(err)
	}
	for native, name := range map[string]string{"first": "Alice Example", "second": "Bob Example"} {
		id, _, err := c.Store.EnsureIdentity(c.ctx, "whatsapp", native, "")
		if err != nil {
			t.Fatal(err)
		}
		if err = c.Store.SetIdentityName(c.ctx, id, name); err != nil {
			t.Fatal(err)
		}
	}
	group, _, err := c.Store.EnsureConversation(c.ctx, "!synthetic-group", account.ID, "group")
	if err != nil {
		t.Fatal(err)
	}
	for _, op := range []people.Op{
		{ID: "person-reject", TS: 1000, Kind: people.OpDismiss, Args: people.OpArgs{
			A: []people.Ref{{Network: "whatsapp", NativeID: "first"}},
			B: []people.Ref{{Network: "whatsapp", NativeID: "second"}},
		}},
		{ID: "group-reject", TS: 2000, Kind: people.OpGroupDismiss, Args: people.OpArgs{
			Conversations: []string{"!synthetic-group", "!deleted-synthetic-group"},
		}},
		{ID: "rename", TS: 3000, Kind: people.OpRename},
	} {
		insertDismissedSuggestionOp(t, c, op)
	}
	if _, err = c.people.Recompute(c.ctx); err != nil {
		t.Fatal(err)
	}
	page := readDismissedSuggestions(t, c, store.EverythingProfile)
	if len(page.Rows) != 2 || page.NextOffset != 0 {
		t.Fatalf("unexpected history page: %+v", page)
	}
	first, second := page.Rows[0], page.Rows[1]
	if !first.Group || first.CanMerge || first.At != 2000 || first.Candidates[0].ID != group || first.Candidates[1].ID != 0 {
		t.Fatalf("unexpected group dismissal: %+v", first)
	}
	if second.Group || !second.CanMerge || second.Candidates[0].Name != "Alice Example" || second.Candidates[1].Name != "Bob Example" {
		t.Fatalf("unexpected contact dismissal: %+v", second)
	}
	for _, candidate := range second.Candidates {
		if candidate.Person == nil || candidate.Detail == nil || candidate.Person.ID != candidate.ID || candidate.Detail.PersonID != candidate.ID {
			t.Fatalf("missing suggestion card details: %+v", candidate)
		}
	}
	call(t, c, "people.cluster_merge", mergeParams{PersonIDs: []int64{second.Candidates[0].ID, second.Candidates[1].ID}})
	if got := readDismissedSuggestions(t, c, store.EverythingProfile); len(got.Rows) != 1 || got.Rows[0].ID != first.ID {
		t.Fatalf("resolved person pair remained in history: %+v", got)
	}
}

func TestDismissedSuggestionsGroupMergeBindsOriginalRooms(t *testing.T) {
	f := newGroupSuggestionFixture(t)
	const account = "matrix:@owner:example.com"
	a, an := f.room(t, account, "first", "", "")
	b, bn := f.room(t, account, "second", "", "")
	c, cn := f.room(t, account, "third", "", "")
	for _, pair := range []struct {
		id    string
		rooms []string
	}{
		{"first-pair", []string{an, bn}},
		{"second-pair", []string{bn, cn}},
	} {
		insertDismissedSuggestionOp(t, f.c, people.Op{ID: pair.id, TS: 1000, Kind: people.OpGroupDismiss,
			Args: people.OpArgs{Conversations: pair.rooms}})
	}
	empty, err := f.c.Store.CreateProfile(f.c.ctx, "Empty", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if got := readDismissedSuggestions(t, f.c, empty.ID); len(got.Rows) != 0 {
		t.Fatalf("dismissed groups leaked into another profile: %+v", got)
	}
	if got := readDismissedSuggestions(t, f.c, f.profile); len(got.Rows) != 2 || !got.Rows[0].CanMerge || !got.Rows[1].CanMerge {
		t.Fatalf("expected two selectable dismissed group pairs: %+v", got)
	}
	params := map[string]any{"id": "first-pair", "profile_id": empty.ID, "conversation_ids": []int64{a, b}}
	if msg := callErr(f.c, "people.merge_dismissed_groups", params); !strings.Contains(msg, "review") {
		t.Fatalf("accepted a pair outside the active profile: %q", msg)
	}
	params["profile_id"] = f.profile
	params["conversation_ids"] = []int64{a, c}
	if msg := callErr(f.c, "people.merge_dismissed_groups", params); !strings.Contains(msg, "review") {
		t.Fatalf("accepted an unrelated room: %q", msg)
	}
	params["conversation_ids"] = []int64{a, b}
	call(t, f.c, "people.merge_dismissed_groups", params)
	params["id"] = "second-pair"
	params["conversation_ids"] = []int64{b, c}
	if msg := callErr(f.c, "people.merge_dismissed_groups", params); !strings.Contains(msg, "review") {
		t.Fatalf("accepted a stale pair that acquired a third room: %q", msg)
	}
	if got := readDismissedSuggestions(t, f.c, f.profile); len(got.Rows) != 1 || got.Rows[0].ID != "second-pair" || got.Rows[0].CanMerge {
		t.Fatalf("expected only the historical, unavailable pair: %+v", got)
	}
}

func insertDismissedSuggestionOp(t *testing.T, c *Core, op people.Op) {
	t.Helper()
	raw, err := json.Marshal(op.Args)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = c.Store.DB.ExecContext(c.ctx, `INSERT INTO most_merge_op(op_id, ts, kind, args) VALUES(?,?,?,?)`,
		op.ID, op.TS, op.Kind, string(raw)); err != nil {
		t.Fatal(err)
	}
}

func readDismissedSuggestions(t *testing.T, c *Core, profile string) dismissedSuggestionsPage {
	t.Helper()
	var page dismissedSuggestionsPage
	if err := json.Unmarshal(call(t, c, "people.dismissed_suggestions", map[string]any{"profile_id": profile}), &page); err != nil {
		t.Fatal(err)
	}
	return page
}
