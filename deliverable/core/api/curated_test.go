package api

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"most/core/store"
)

// newBareCore starts a core with no networks, for API tests that need only the store.
func newBareCore(t testing.TB) (*Core, func() []map[string]any) {
	return newBareCoreWith(t, nil, nil)
}

// newBareCoreWith is newBareCore on a given clock and time zone (nil for the real ones).
func newBareCoreWith(t testing.TB, now func() time.Time, loc *time.Location) (*Core, func() []map[string]any) {
	t.Helper()
	t.Setenv("TMPDIR", os.Getenv("TMPDIR"))
	t.Setenv("HOME", os.Getenv("HOME"))
	var mu sync.Mutex
	var events []map[string]any
	ready := make(chan struct{}, 1)
	// Set before the start: a quick start could otherwise announce core.ready before a handler
	// set after New is there to hear it.
	onEvent := func(data []byte) {
		var evt map[string]any
		_ = json.Unmarshal(data, &evt)
		mu.Lock()
		events = append(events, evt)
		mu.Unlock()
		if evt["type"] == "core.ready" {
			ready <- struct{}{}
		}
	}
	c, err := New(Config{DataDir: t.TempDir(), LogLevel: "warn", Networks: []string{"none"}, Now: now, Location: loc, OnEvent: onEvent})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-ready:
	case <-time.After(30 * time.Second):
		t.Fatal("core did not become ready")
	}
	t.Cleanup(c.Shutdown)
	return c, func() []map[string]any {
		mu.Lock()
		defer mu.Unlock()
		return append([]map[string]any(nil), events...)
	}
}

func call(t *testing.T, c *Core, method string, params any) json.RawMessage {
	t.Helper()
	raw, _ := json.Marshal(map[string]any{"method": method, "params": params})
	var resp struct {
		OK     bool            `json:"ok"`
		Result json.RawMessage `json:"result"`
		Error  string          `json:"error"`
	}
	if err := json.Unmarshal(c.Call(raw), &resp); err != nil {
		t.Fatal(err)
	}
	if !resp.OK {
		t.Fatalf("%s: %s", method, resp.Error)
	}
	return resp.Result
}

func groupConversation(t *testing.T, c *Core, native, title string) int64 {
	t.Helper()
	ctx := context.Background()
	_ = c.Store.UpsertAccount(ctx, &store.Account{ID: "whatsapp:1", Kind: "chat", Network: "whatsapp"})
	id, _, err := c.Store.EnsureConversation(ctx, native, "whatsapp:1", "group")
	if err != nil {
		t.Fatal(err)
	}
	_ = c.Store.SetConversationTitle(ctx, id, title)
	if _, err = c.Store.InsertItem(ctx, &store.Item{AccountID: "whatsapp:1", ConversationID: id, Kind: "message",
		NativeID: native + "/1", TS: c.now().Add(-time.Hour).UnixMilli(), Summary: "hi"}, true); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestDraftsAreDebouncedAndSurviveRestart(t *testing.T) {
	c, _ := newBareCore(t)
	conv := groupConversation(t, c, "!g:most.local", "Fords")
	for _, text := range []string{"h", "he", "hello"} {
		call(t, c, "draft.set", map[string]any{"conversation_id": conv, "text": text})
	}
	// Unwritten text is already readable, but not yet in the database.
	if got := string(call(t, c, "draft.get", map[string]any{"conversation_id": conv})); got != `{"text":"hello"}` {
		t.Fatalf("draft.get = %s", got)
	}
	if d, _ := c.Store.Draft(c.ctx, "conv:!g:most.local"); d != "" {
		t.Fatalf("draft written before typing paused: %q", d)
	}
	// The debounce writes it once typing pauses; a loaded machine may fire the timer late.
	deadline := time.Now().Add(draftDelay + 10*time.Second)
	for {
		if d, _ := c.Store.Draft(c.ctx, "conv:!g:most.local"); d == "hello" {
			break
		}
		if time.Now().After(deadline) {
			d, _ := c.Store.Draft(c.ctx, "conv:!g:most.local")
			t.Fatalf("stored draft = %q", d)
		}
		time.Sleep(20 * time.Millisecond)
	}
	// The group thread's composer shares the conversation's draft, and the hub previews it.
	if got := string(call(t, c, "draft.get", map[string]any{"thread_id": fmt.Sprintf("c:%d", conv)})); got != `{"text":"hello"}` {
		t.Fatalf("thread draft.get = %s", got)
	}
	if hub := string(call(t, c, "hub.threads", map[string]any{})); !strings.Contains(hub, `"draft":"hello"`) {
		t.Fatalf("hub has no draft preview: %s", hub)
	}
	// A pending draft is written at shutdown.
	call(t, c, "draft.set", map[string]any{"conversation_id": conv, "text": "hello there"})
	c.flushDrafts()
	if d, _ := c.Store.Draft(c.ctx, "conv:!g:most.local"); d != "hello there" {
		t.Fatalf("flushed draft = %q", d)
	}
	// Clearing deletes at once.
	call(t, c, "draft.set", map[string]any{"conversation_id": conv, "text": ""})
	if d, _ := c.Store.Draft(c.ctx, "conv:!g:most.local"); d != "" {
		t.Fatalf("draft not cleared: %q", d)
	}
}

func TestDraftMentionsKeepPlainTextAndExpireOnLegacyWrites(t *testing.T) {
	c, _ := newBareCore(t)
	conv := groupConversation(t, c, "!mentions:most.local", "Fixture group")
	key := "conv:!mentions:most.local"
	text := "🙂 @Alice after"
	context := store.DraftMentionContext{ConversationID: conv, ProfileID: store.EverythingProfile,
		Mentions: []store.DraftMentionSpan{{ID: "alice-seat", Start: 3, End: 9}}}
	params := map[string]any{"conversation_id": conv}
	call(t, c, "draft.set", map[string]any{"conversation_id": conv, "text": text, "mention_context": context})
	assertVisible := func() {
		t.Helper()
		var got store.ComposerDraft
		if err := json.Unmarshal(call(t, c, "draft.get", params), &got); err != nil ||
			got.Text != text || got.MentionContext == nil ||
			got.MentionContext.ConversationID != conv || got.MentionContext.ProfileID != store.EverythingProfile ||
			len(got.MentionContext.Mentions) != 1 || got.MentionContext.Mentions[0] != context.Mentions[0] {
			t.Fatalf("draft did not preserve chat context: %+v, %v", got, err)
		}
	}
	assertVisible()
	c.flushDrafts()
	assertVisible()
	plain, err := c.Store.Draft(c.ctx, key)
	if err != nil || plain != text {
		t.Fatalf("plain draft = %q, %v", plain, err)
	}
	hub := string(call(t, c, "hub.threads", map[string]any{}))
	if !strings.Contains(hub, text) || strings.Contains(hub, "alice-seat") {
		t.Fatalf("wrong hub draft preview: %s", hub)
	}
	if _, err = c.Store.DB.ExecContext(c.ctx, `UPDATE most_draft SET text = ? WHERE thread_key = ?`, "@Other", key); err != nil {
		t.Fatal(err)
	}
	if got := string(call(t, c, "draft.get", params)); got != `{"text":"@Other"}` {
		t.Fatalf("draft metadata should not survive an older edit: %s", got)
	}
	call(t, c, "draft.set", map[string]any{"conversation_id": conv, "text": text, "mention_context": context})
	c.flushDrafts()
	if _, err = c.Store.DB.ExecContext(c.ctx, `UPDATE most_draft SET updated_ts = updated_ts + 1 WHERE thread_key = ?`, key); err != nil {
		t.Fatal(err)
	}
	if got := string(call(t, c, "draft.get", params)); strings.Contains(got, "mention_context") {
		t.Fatalf("legacy rewrite of the same text retained metadata: %s", got)
	}
	call(t, c, "draft.set", map[string]any{"conversation_id": conv, "text": text, "mention_context": context})
	call(t, c, "draft.set", map[string]any{"conversation_id": conv, "text": text})
	c.flushDrafts()
	if got := string(call(t, c, "draft.get", params)); strings.Contains(got, "mention_context") {
		t.Fatalf("plain replacement retained metadata: %s", got)
	}
	call(t, c, "draft.set", map[string]any{"conversation_id": conv, "text": text, "mention_context": context})
	call(t, c, "draft.set", map[string]any{"conversation_id": conv, "text": ""})
	c.flushDrafts()
	if got := string(call(t, c, "draft.get", params)); got != `{"text":""}` {
		t.Fatalf("cleared draft returned from debounce: %s", got)
	}

	invalid := []store.DraftMentionSpan{
		{ID: "bad", Start: 1, End: 9},
		{ID: "bad", Start: int(^uint(0) >> 1), End: 9},
		{ID: "bad", Start: 3, End: 300},
	}
	for _, span := range invalid {
		context.Mentions = []store.DraftMentionSpan{span}
		raw, _ := json.Marshal(map[string]any{"conversation_id": conv, "text": text, "mention_context": context})
		if _, _, err = c.handleCurated("draft.set", raw); err == nil {
			t.Fatalf("invalid range accepted: %+v", span)
		}
	}
}

// testClock is a settable clock for the core (Config.Now), so timer tests never depend on the
// wall clock, the time of day or the machine's time zone.
type testClock struct{ ms atomic.Int64 }

func newTestClock(start time.Time) *testClock {
	k := &testClock{}
	k.ms.Store(start.UnixMilli())
	return k
}

func (k *testClock) Now() time.Time          { return time.UnixMilli(k.ms.Load()) }
func (k *testClock) Advance(d time.Duration) { k.ms.Add(d.Milliseconds()) }

// snoozeClocks are the starting moments the snooze tests run at: around Graph's 9:00 wake, just
// before midnight and the new year (the due time falls on the next day), in several zones. They lie
// in the future, so the core's own timer loop never finds them due on the real clock.
func snoozeClocks(t *testing.T) map[string]struct {
	start time.Time
	loc   *time.Location
} {
	t.Helper()
	out := map[string]struct {
		start time.Time
		loc   *time.Location
	}{}
	for _, c := range []struct {
		name, zone             string
		y, mo, d, h, mi, s, ms int
	}{
		{"before 9:00 Auckland", "Pacific/Auckland", 2031, 3, 4, 8, 59, 59, 900},
		{"9:00 New York", "America/New_York", 2031, 3, 4, 9, 0, 0, 0},
		{"afternoon Berlin", "Europe/Berlin", 2031, 3, 4, 15, 0, 0, 0},
		{"midnight Kolkata", "Asia/Kolkata", 2031, 3, 4, 23, 59, 59, 900},
		{"new year UTC", "UTC", 2031, 12, 31, 23, 59, 59, 900},
	} {
		loc, err := time.LoadLocation(c.zone)
		if err != nil {
			t.Fatal(err)
		}
		out[c.name] = struct {
			start time.Time
			loc   *time.Location
		}{time.Date(c.y, time.Month(c.mo), c.d, c.h, c.mi, c.s, c.ms*1e6, loc), loc}
	}
	return out
}

// checkNextTimer checks the reminder timer's next due time, and that the core's shared timer
// (timers.next, the earliest of every on-device schedule) wakes no later than it.
func checkNextTimer(t *testing.T, c *Core, due int64) {
	t.Helper()
	if next, err := c.Store.NextReminderDue(c.ctx); err != nil || next != due {
		t.Fatalf("next snooze due = %d, %v; want %d", next, err, due)
	}
	var next struct {
		DueTS int64 `json:"due_ts"`
	}
	_ = json.Unmarshal(call(t, c, "timers.next", nil), &next)
	if next.DueTS <= 0 || next.DueTS > due {
		t.Fatalf("timers.next = %d, want a time no later than %d", next.DueTS, due)
	}
}

// TestSnoozeNewMessage covers a new message during a snooze (views.md "Reminders and snooze"): the
// chat comes back early still marked; if the user does not open it, the snooze still notifies at
// its time; opening it after the new message ends the snooze.
func TestSnoozeNewMessage(t *testing.T) {
	for name, at := range snoozeClocks(t) {
		t.Run(name, func(t *testing.T) {
			clock := newTestClock(at.start)
			c, events := newBareCoreWith(t, clock.Now, at.loc)
			g1 := groupConversation(t, c, "!g1:most.local", "Fords")
			g2 := groupConversation(t, c, "!g2:most.local", "Climbing")
			t1, t2 := fmt.Sprintf("c:%d", g1), fmt.Sprintf("c:%d", g2)

			due := clock.Now().Add(400 * time.Millisecond).UnixMilli()
			// An older client's notify=false is ignored: every snooze notifies and hides.
			call(t, c, "reminder.set", map[string]any{"thread_id": t1, "due_ts": due, "notify": false})
			call(t, c, "reminder.set", map[string]any{"thread_id": t2, "due_ts": due})
			var hub []store.Thread
			_ = json.Unmarshal(call(t, c, "hub.threads", map[string]any{}), &hub)
			if len(hub) != 0 {
				t.Fatalf("snoozed threads in the hub: %+v", hub)
			}

			clock.Advance(20 * time.Millisecond)
			for i, conv := range []int64{g1, g2} {
				if _, err := c.Store.InsertItem(c.ctx, &store.Item{AccountID: "whatsapp:1", ConversationID: conv, Kind: "message",
					NativeID: fmt.Sprintf("$new%d", i), TS: clock.Now().UnixMilli(), Summary: "are you there?"}, true); err != nil {
					t.Fatal(err)
				}
			}
			hub = nil
			_ = json.Unmarshal(call(t, c, "hub.threads", map[string]any{}), &hub)
			if len(hub) != 2 {
				t.Fatalf("new messages did not bring the threads back: %+v", hub)
			}
			for _, th := range hub {
				if th.Reminder == nil || th.Reminder.FiredTS != 0 || !th.Reminder.Notify {
					t.Fatalf("thread %s lost its pending snooze: %+v", th.ID, th.Reminder)
				}
			}

			// Opening t1 after its new message ends its snooze; t2 stays pending.
			call(t, c, "channel.mark_read", map[string]any{"conversation_id": g1})
			var st threadState
			_ = json.Unmarshal(call(t, c, "thread.state", map[string]any{"thread_id": t1}), &st)
			if st.Reminder != nil {
				t.Fatalf("t1 snooze after opening = %+v", st.Reminder)
			}
			checkNextTimer(t, c, due)

			// Not due yet: a tick fires nothing.
			call(t, c, "timers.tick", nil)
			clock.Advance(400 * time.Millisecond)
			call(t, c, "timers.tick", nil)
			fired := map[any]int{}
			for _, e := range events() {
				if e["type"] == "reminder.fired" {
					fired[e["thread_id"]]++
				}
			}
			if fired[t1] != 0 || fired[t2] != 1 {
				t.Fatalf("fired = %v, want only %s once", fired, t2)
			}
			_ = json.Unmarshal(call(t, c, "thread.state", map[string]any{"thread_id": t2}), &st)
			if st.Reminder == nil || st.Reminder.FiredTS == 0 || st.Archived {
				t.Fatalf("t2 after firing = %+v", st)
			}
		})
	}
}

func TestReminderFiresAndSnoozeHides(t *testing.T) {
	for name, at := range snoozeClocks(t) {
		t.Run(name, func(t *testing.T) {
			clock := newTestClock(at.start)
			c, events := newBareCoreWith(t, clock.Now, at.loc)
			g1 := groupConversation(t, c, "!g1:most.local", "Fords")
			g2 := groupConversation(t, c, "!g2:most.local", "Climbing")
			t1, t2 := fmt.Sprintf("c:%d", g1), fmt.Sprintf("c:%d", g2)

			// Past times are refused, on the core's clock.
			for _, past := range []int64{1, clock.Now().UnixMilli()} {
				raw, _ := json.Marshal(map[string]any{"method": "reminder.set", "params": map[string]any{"thread_id": t1, "due_ts": past}})
				if !strings.Contains(string(c.Call(raw)), "past") {
					t.Fatalf("a snooze at %d was accepted", past)
				}
			}

			due := clock.Now().Add(300 * time.Millisecond).UnixMilli()
			call(t, c, "reminder.set", map[string]any{"thread_id": t1, "due_ts": due, "notify": true, "archive": true})
			call(t, c, "reminder.set", map[string]any{"thread_id": t2, "due_ts": clock.Now().Add(time.Hour).UnixMilli(), "notify": false})

			var hub []store.Thread
			_ = json.Unmarshal(call(t, c, "hub.threads", map[string]any{}), &hub)
			if len(hub) != 0 {
				t.Fatalf("hidden threads still in the hub: %+v", hub)
			}
			var archived []store.Thread
			_ = json.Unmarshal(call(t, c, "hub.threads", map[string]any{"archived_only": true}), &archived)
			if len(archived) != 2 {
				t.Fatalf("archived view = %+v", archived)
			}
			checkNextTimer(t, c, due)

			// The alarm's tick fires it once it is due (the loop would too); the thread returns
			// marked, on top.
			clock.Advance(299 * time.Millisecond)
			call(t, c, "timers.tick", nil)
			if ev := events(); len(ev) > 0 {
				for _, e := range ev {
					if e["type"] == "reminder.fired" {
						t.Fatal("fired before its time")
					}
				}
			}
			clock.Advance(time.Millisecond)
			call(t, c, "timers.tick", nil)
			hub = nil
			_ = json.Unmarshal(call(t, c, "hub.threads", map[string]any{}), &hub)
			if len(hub) != 1 || hub[0].ID != t1 || hub[0].Reminder == nil || hub[0].Reminder.FiredTS != due {
				t.Fatalf("hub after firing = %+v", hub)
			}
			fired := 0
			for _, e := range events() {
				if e["type"] == "reminder.fired" && e["thread_id"] == t1 && e["title"] == "Fords" {
					fired++
				}
			}
			if fired != 1 {
				t.Fatalf("reminder.fired events = %d", fired)
			}
			// Reading the thread clears the mark.
			call(t, c, "channel.mark_read", map[string]any{"conversation_id": g1})
			var st threadState
			_ = json.Unmarshal(call(t, c, "thread.state", map[string]any{"thread_id": t1}), &st)
			if st.Reminder != nil || st.Archived {
				t.Fatalf("state after read = %+v", st)
			}
			checkNextTimer(t, c, clock.Now().Add(time.Hour-300*time.Millisecond).UnixMilli())

			// Clearing a snooze before it fires brings the thread back.
			call(t, c, "reminder.clear", map[string]any{"thread_id": t2})
			hub = nil
			_ = json.Unmarshal(call(t, c, "hub.threads", map[string]any{}), &hub)
			if len(hub) != 2 {
				t.Fatalf("hub after clearing the snooze = %+v", hub)
			}
		})
	}
}

// Leaving the screen writes a pending draft at once: Android may stop the app without a shutdown.
func TestDraftIsSavedWhenTheAppLeavesTheScreen(t *testing.T) {
	c, _ := newBareCore(t)
	conv := groupConversation(t, c, "!bg:most.local", "Fixture group")
	call(t, c, "draft.set", map[string]any{"conversation_id": conv, "text": "on my way"})
	if d, _ := c.Store.Draft(c.ctx, "conv:!bg:most.local"); d != "" {
		t.Fatalf("written before the pause: %q", d)
	}
	call(t, c, "app.visible", map[string]any{"visible": false})
	if d, _ := c.Store.Draft(c.ctx, "conv:!bg:most.local"); d != "on my way" {
		t.Fatalf("draft after leaving the screen = %q", d)
	}
}
