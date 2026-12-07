package api

import (
	"encoding/json"
	"os"
	"sync"
	"testing"
	"time"

	"most/core/store"
)

// TestScheduledPerConversation: scheduled.list given conversations returns only their pending
// messages, soonest first, with the translated one marked; every change publishes scheduled.changed
// naming the conversation; the thread carries the clock mark's count (views.md "Pending scheduled
// messages").
func TestScheduledPerConversation(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TMPDIR", os.Getenv("TMPDIR"))
	t.Setenv("HOME", os.Getenv("HOME"))
	core, err := New(Config{DataDir: dir, LogLevel: "warn", Networks: []string{"whatsapp"}})
	if err != nil {
		t.Fatal(err)
	}
	defer core.Shutdown()
	var mu sync.Mutex
	var changed [][]int64
	core.SetEventHandler(func(data []byte) {
		var m struct {
			Type            string  `json:"type"`
			ConversationIDs []int64 `json:"conversation_ids"`
		}
		if json.Unmarshal(data, &m) == nil && m.Type == "scheduled.changed" {
			mu.Lock()
			changed = append(changed, m.ConversationIDs)
			mu.Unlock()
		}
	})
	lastChange := func() []int64 {
		mu.Lock()
		defer mu.Unlock()
		if len(changed) == 0 {
			return nil
		}
		return changed[len(changed)-1]
	}
	ctx := core.ctx
	_ = core.Store.UpsertAccount(ctx, &store.Account{ID: "whatsapp:1", Kind: "chat", Network: "whatsapp"})
	alice, _, err := core.Store.EnsureConversation(ctx, "not-a-room-alice", "whatsapp:1", "dm")
	if err != nil {
		t.Fatal(err)
	}
	bob, _, err := core.Store.EnsureConversation(ctx, "not-a-room-bob", "whatsapp:1", "dm")
	if err != nil {
		t.Fatal(err)
	}
	// The hub lists conversations with activity.
	if _, err = core.Store.DB.ExecContext(ctx, `UPDATE most_conversation SET last_activity_ts = 1000 WHERE id IN (?, ?)`, alice, bob); err != nil {
		t.Fatal(err)
	}
	in := func(h int) int64 { return time.Now().Add(time.Duration(h) * time.Hour).UnixMilli() }

	later, err := core.scheduleAdd(alice, "see you later", "", "", in(5))
	if err != nil {
		t.Fatal(err)
	}
	if got := lastChange(); len(got) != 1 || got[0] != alice {
		t.Errorf("add event names %v, want [%d]", got, alice)
	}
	soon, _ := core.scheduleAdd(alice, "Ahoj", "", "Hi", in(1))
	other, _ := core.scheduleAdd(bob, "for Bob", "", "", in(2))

	list, err := core.scheduleList(alice)
	if err != nil || len(list) != 2 || list[0].ID != soon.ID || list[1].ID != later.ID {
		t.Fatalf("alice's pending: %+v %v", list, err)
	}
	if list[0].Original != "Hi" || list[1].Original != "" {
		t.Errorf("translated mark: %q %q", list[0].Original, list[1].Original)
	}
	if both, _ := core.scheduleList(alice, bob); len(both) != 3 {
		t.Errorf("alice and bob: %d", len(both))
	}

	// The hub row's clock mark counts the thread's pending messages.
	threads, err := core.Store.ListThreads(ctx, store.HubFilter{})
	if err != nil {
		t.Fatal(err)
	}
	counts := map[int64]int{}
	for _, th := range threads {
		for _, c := range th.ConversationIDs {
			counts[c] = th.Scheduled
		}
	}
	if counts[alice] != 2 || counts[bob] != 1 {
		t.Errorf("thread counts: alice %d, bob %d", counts[alice], counts[bob])
	}

	// Edit and cancel update the chat's list and name its conversation.
	if _, err = core.scheduleUpdate(later.ID, "see you tonight", in(3)); err != nil {
		t.Fatal(err)
	}
	if got := lastChange(); len(got) != 1 || got[0] != alice {
		t.Errorf("update event names %v", got)
	}
	if err = core.scheduleCancel(other.ID); err != nil {
		t.Fatal(err)
	}
	if got := lastChange(); len(got) != 1 || got[0] != bob {
		t.Errorf("cancel event names %v", got)
	}
	if l, _ := core.scheduleList(bob); len(l) != 0 {
		t.Errorf("a cancelled message is still pending: %+v", l)
	}
	if l, _ := core.scheduleList(alice); len(l) != 2 || l[1].Text != "see you tonight" {
		t.Errorf("after edit: %+v", l)
	}

	// Send now claims the message; its send fails here (no network), and the change names its chat.
	mu.Lock()
	changed = nil
	mu.Unlock()
	if _, err = core.scheduleSendNow(soon.ID); err != nil {
		t.Fatal(err)
	}
	if got := lastChange(); len(got) != 1 || got[0] != alice {
		t.Errorf("send now event names %v", got)
	}
}

func TestScheduledListFollowsActiveProfile(t *testing.T) {
	core, _ := newBareCore(t)
	ctx := core.ctx
	work, err := core.Store.CreateProfile(ctx, "Work", "", "")
	if err != nil {
		t.Fatal(err)
	}
	add := func(account string) *store.ScheduledSend {
		t.Helper()
		if err := core.Store.UpsertAccount(ctx, &store.Account{ID: account, Kind: "chat", Network: "whatsapp"}); err != nil {
			t.Fatal(err)
		}
		id, _, err := core.Store.EnsureConversation(ctx, "fixture-"+account, account, "dm")
		if err != nil {
			t.Fatal(err)
		}
		row, err := core.scheduleAdd(id, "Fixture message", "", "", core.now().Add(time.Hour).UnixMilli())
		if err != nil {
			t.Fatal(err)
		}
		return row
	}
	workRow := add("whatsapp:work")
	homeRow := add("whatsapp:home")
	if err := core.Store.SetAccountMember(ctx, work.ID, "whatsapp:work", true); err != nil {
		t.Fatal(err)
	}
	if err := core.scheduleCancel(homeRow.ID); err != nil {
		t.Fatal(err)
	}
	check := func(profile string, want ...int64) {
		t.Helper()
		var rows []store.ScheduledSend
		if err := json.Unmarshal(call(t, core, "scheduled.list", map[string]any{"profile_id": profile}), &rows); err != nil {
			t.Fatal(err)
		}
		if len(rows) != len(want) {
			t.Fatalf("%s: got %d rows, want %d", profile, len(rows), len(want))
		}
		for i, id := range want {
			if rows[i].ID != id {
				t.Fatalf("%s row %d: got %d, want %d", profile, i, rows[i].ID, id)
			}
		}
	}
	check(work.ID, workRow.ID)
	check(store.GlobalProfile, homeRow.ID)
	check(store.EverythingProfile, workRow.ID, homeRow.ID)
}

func TestScheduledEntryFindsExactRevisedTimelineItem(t *testing.T) {
	core, _ := newBareCore(t)
	ctx := core.ctx
	account := "messenger:fixture"
	if err := core.Store.UpsertAccount(ctx, &store.Account{ID: account, Kind: "chat", Network: "messenger"}); err != nil {
		t.Fatal(err)
	}
	convID, _, err := core.Store.EnsureConversation(ctx, "!fixture:most.local", account, "dm")
	if err != nil {
		t.Fatal(err)
	}
	add := func(it *store.Item) {
		t.Helper()
		it.AccountID, it.ConversationID, it.Kind, it.FromMe = account, convID, "message", true
		if _, err := core.Store.InsertItem(ctx, it, false); err != nil {
			t.Fatal(err)
		}
	}
	sent := &store.Item{NativeID: "$sent", TS: 1000, Summary: "first version"}
	add(sent)
	add(&store.Item{NativeID: "$other", TS: 1000, Summary: "first version"})
	add(&store.Item{NativeID: "$edit", TS: 2000, Summary: "revised version",
		RelatesTo: sent.NativeID, RelationType: "edit", SendStatus: "sent"})

	row, err := core.scheduleAdd(convID, sent.Summary, "", "", core.now().Add(time.Hour).UnixMilli())
	if err != nil {
		t.Fatal(err)
	}
	if err := core.Store.FinishScheduled(ctx, row.ID, "sent_late", "", &sent.ID); err != nil {
		t.Fatal(err)
	}
	var entry scheduledEntry
	got := call(t, core, "scheduled.entry", map[string]any{"id": row.ID, "conversation_id": convID})
	if err := json.Unmarshal(got, &entry); err != nil {
		t.Fatal(err)
	}
	if entry.Item == nil || entry.Item.ID != sent.ID || entry.Item.TS != sent.TS {
		t.Fatalf("scheduled anchor = %+v", entry.Item)
	}
	page, err := core.Store.ChannelTimeline(ctx, convID, store.TimelineQuery{
		AfterTS: entry.Item.TS, AfterID: entry.Item.ID, Limit: 1,
	})
	if err != nil || len(page) != 1 || page[0].ID != sent.ID || page[0].Summary != "revised version" {
		t.Fatalf("revised timeline page = %+v, %v", page, err)
	}
	wrong := call(t, core, "scheduled.entry", map[string]any{"id": row.ID, "conversation_id": convID + 1})
	if string(wrong) != "null" {
		t.Fatalf("cross-conversation result = %s", wrong)
	}
}
