package store

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"
)

// curatedFixture holds a person thread (Nadja, one WhatsApp 1:1) and a group thread.
type curatedFixture struct {
	s      *Store
	person int64
	dm     int64
	group  int64
}

func newCuratedFixture(t *testing.T) *curatedFixture {
	t.Helper()
	ctx := context.Background()
	s := openTest(t)
	_ = s.UpsertAccount(ctx, &Account{ID: "whatsapp:1", Kind: "chat", Network: "whatsapp"})
	nadja, _, err := s.EnsureIdentity(ctx, "whatsapp", "4917", "@whatsapp_4917:most.local")
	if err != nil {
		t.Fatal(err)
	}
	res, err := s.DB.Exec(`INSERT INTO most_person (display_name) VALUES ('Nadja')`)
	if err != nil {
		t.Fatal(err)
	}
	person, _ := res.LastInsertId()
	if _, err = s.DB.Exec(`INSERT INTO most_person_identity (person_id, identity_id, source) VALUES (?, ?, 'auto')`, person, nadja); err != nil {
		t.Fatal(err)
	}
	dm, _, _ := s.EnsureConversation(ctx, "!dm:most.local", "whatsapp:1", "dm")
	_ = s.AddConversationIdentity(ctx, dm, nadja)
	if _, err = s.DB.Exec(`UPDATE most_conversation SET thread_kind = 'person', thread_person_id = ? WHERE id = ?`, person, dm); err != nil {
		t.Fatal(err)
	}
	group, _, _ := s.EnsureConversation(ctx, "!group:most.local", "whatsapp:1", "group")
	_ = s.SetConversationTitle(ctx, group, "Fords")
	f := &curatedFixture{s: s, person: person, dm: dm, group: group}
	f.message(t, dm, "in-dm-1", time.Now().Add(-time.Hour).UnixMilli())
	f.message(t, group, "in-group-1", time.Now().Add(-2*time.Hour).UnixMilli())
	return f
}

func (f *curatedFixture) message(t *testing.T, conv int64, nativeID string, ts int64) {
	t.Helper()
	if _, err := f.s.InsertItem(context.Background(), &Item{AccountID: "whatsapp:1", ConversationID: conv, Kind: "message",
		NativeID: nativeID, TS: ts, Summary: nativeID}, true); err != nil {
		t.Fatal(err)
	}
}

func (f *curatedFixture) thread(t *testing.T, filter HubFilter, id string) *Thread {
	t.Helper()
	threads, err := f.s.ListThreads(context.Background(), filter)
	if err != nil {
		t.Fatal(err)
	}
	for _, th := range threads {
		if th.ID == id {
			return th
		}
	}
	return nil
}

func TestNetworkHubSortsSavedPinsAsOrdinaryRows(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	for _, network := range []string{"whatsapp", "signal"} {
		if err := s.UpsertAccount(ctx, &Account{ID: network + ":example", Kind: "chat", Network: network}); err != nil {
			t.Fatal(err)
		}
	}
	addGroup := func(network, name string, ts int64, pinned bool) string {
		t.Helper()
		account := network + ":example"
		id, _, err := s.EnsureConversation(ctx, "!"+name+":example.com", account, "group")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.InsertItem(ctx, &Item{AccountID: account, ConversationID: id,
			NativeID: name, Kind: "message", TS: ts, Summary: "Hello"}, true); err != nil {
			t.Fatal(err)
		}
		threadID := ConversationThreadID(id)
		if pinned {
			if err := s.PinThread(ctx, threadID); err != nil {
				t.Fatal(err)
			}
		}
		return threadID
	}
	whatsPin := addGroup("whatsapp", "whats-pinned", 100, true)
	signalPin := addGroup("signal", "signal-pinned", 200, true)
	signalNew := addGroup("signal", "signal-new", 300, false)
	whatsNew := addGroup("whatsapp", "whats-new", 400, false)

	check := func(filter HubFilter, want ...string) {
		t.Helper()
		rows, err := s.ListThreads(ctx, filter)
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, row := range rows {
			ids = append(ids, row.ID)
			if row.Pinned != (row.ID == whatsPin || row.ID == signalPin) {
				t.Fatalf("saved pin changed on %s", row.ID)
			}
		}
		if !slices.Equal(ids, want) {
			t.Fatalf("threads %v, want %v", ids, want)
		}
	}
	check(HubFilter{Networks: []string{"whatsapp"}}, whatsNew, whatsPin)
	check(HubFilter{Networks: []string{"signal"}}, signalNew, signalPin)
	check(HubFilter{Networks: []string{"whatsapp", "signal"}, ProfileID: EverythingProfile, UnreadOnly: true},
		whatsNew, signalNew, signalPin, whatsPin)
	check(HubFilter{Networks: []string{"whatsapp"}, Limit: 1}, whatsNew)
	check(HubFilter{AccountIDs: []string{"whatsapp:example"}}, whatsPin, whatsNew)
	check(HubFilter{}, whatsPin, signalPin, whatsNew, signalNew)
}

func TestDraftsPerConversationAndThread(t *testing.T) {
	ctx := context.Background()
	f := newCuratedFixture(t)
	s := f.s
	personTID := PersonThreadID(f.person)

	// The channel view's draft is the conversation's; the person view's is the thread's.
	convKey, err := s.DraftKey(ctx, "", f.dm)
	if err != nil || convKey != "conv:!dm:most.local" {
		t.Fatalf("conversation draft key = %q, %v", convKey, err)
	}
	threadKey, err := s.DraftKey(ctx, personTID, 0)
	if err != nil || threadKey != "person:whatsapp/4917" {
		t.Fatalf("person draft key = %q, %v", threadKey, err)
	}
	groupKey, _ := s.DraftKey(ctx, ConversationThreadID(f.group), 0)
	if groupKey != "conv:!group:most.local" {
		t.Fatalf("group draft key = %q", groupKey)
	}
	if err = s.SetDraft(ctx, threadKey, "see you at"); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Draft(ctx, threadKey); got != "see you at" {
		t.Fatalf("draft = %q", got)
	}
	if got, _ := s.Draft(ctx, convKey); got != "" {
		t.Fatalf("conversation draft leaked: %q", got)
	}
	if th := f.thread(t, HubFilter{}, personTID); th == nil || th.Draft != "see you at" {
		t.Fatalf("hub row draft = %+v", th)
	}
	// The has_draft filter keeps exactly the threads with a draft (views.md "Drafts").
	drafted, err := s.ListThreads(ctx, HubFilter{HasDraft: true})
	if err != nil || len(drafted) != 1 || drafted[0].ID != personTID {
		t.Fatalf("has_draft threads = %+v, %v", drafted, err)
	}

	// The newest of a thread's drafts is the hub preview.
	time.Sleep(2 * time.Millisecond)
	_ = s.SetDraft(ctx, convKey, "newer")
	if th := f.thread(t, HubFilter{}, personTID); th.Draft != "newer" {
		t.Fatalf("hub row draft = %q, want the newest", th.Draft)
	}
	// An existing person draft keeps its key.
	if k, _ := s.DraftKey(ctx, personTID, 0); k != threadKey {
		t.Fatalf("key moved: %q", k)
	}
	// Empty text deletes.
	_ = s.SetDraft(ctx, convKey, "  ")
	_ = s.SetDraft(ctx, threadKey, "")
	if th := f.thread(t, HubFilter{}, personTID); th.Draft != "" {
		t.Fatalf("draft not cleared: %q", th.Draft)
	}
	var n int
	_ = s.DB.QueryRow(`SELECT COUNT(*) FROM most_draft`).Scan(&n)
	if n != 0 {
		t.Fatalf("%d draft rows left", n)
	}
}

func TestArchiveIsLocalAndUnarchivesOnNewMessage(t *testing.T) {
	ctx := context.Background()
	f := newCuratedFixture(t)
	s := f.s
	gid := ConversationThreadID(f.group)
	if err := s.ArchiveThread(ctx, gid); err != nil {
		t.Fatal(err)
	}
	if f.thread(t, HubFilter{}, gid) != nil {
		t.Fatal("archived thread is still in the hub")
	}
	if th := f.thread(t, HubFilter{ArchivedOnly: true}, gid); th == nil || !th.Archived {
		t.Fatalf("archived view = %+v", th)
	}
	if f.thread(t, HubFilter{ArchivedOnly: true}, PersonThreadID(f.person)) != nil {
		t.Fatal("unarchived thread in the archived view")
	}
	// Archive never touches the network's own flag.
	c, _ := s.GetConversation(ctx, f.group)
	if c.Archived {
		t.Fatal("conversation archive flag set")
	}

	// History older than the archive does not unarchive; a new message does.
	f.message(t, f.group, "old", time.Now().Add(-24*time.Hour).UnixMilli())
	if f.thread(t, HubFilter{}, gid) != nil {
		t.Fatal("old history unarchived the thread")
	}
	f.message(t, f.group, "new", time.Now().Add(time.Second).UnixMilli())
	if th := f.thread(t, HubFilter{}, gid); th == nil || th.Archived {
		t.Fatalf("new message did not unarchive: %+v", th)
	}

	// Explicit unarchive.
	_ = s.ArchiveThread(ctx, PersonThreadID(f.person))
	if f.thread(t, HubFilter{}, PersonThreadID(f.person)) != nil {
		t.Fatal("person thread not archived")
	}
	_ = s.UnarchiveThread(ctx, PersonThreadID(f.person))
	if f.thread(t, HubFilter{}, PersonThreadID(f.person)) == nil {
		t.Fatal("person thread not unarchived")
	}
	var archived int
	_ = s.DB.QueryRow(`SELECT archived FROM most_archive WHERE thread_key = 'person:whatsapp/4917'`).Scan(&archived)
	if archived != 0 {
		t.Fatal("unarchive must keep the row with archived = 0")
	}
}

func TestRemindersDueFireAndSort(t *testing.T) {
	ctx := context.Background()
	f := newCuratedFixture(t)
	s := f.s
	gid := ConversationThreadID(f.group)
	pid := PersonThreadID(f.person)
	nowTS := time.Now().UnixMilli()

	if next, _ := s.NextReminderDue(ctx); next != 0 {
		t.Fatalf("next = %d with no reminders", next)
	}
	_ = s.SetReminder(ctx, gid, nowTS+60_000, true, false)
	_ = s.SetReminder(ctx, pid, nowTS+120_000, false, true)
	if next, _ := s.NextReminderDue(ctx); next != nowTS+60_000 {
		t.Fatalf("next = %d", next)
	}
	// One reminder per thread: setting again replaces.
	_ = s.SetReminder(ctx, gid, nowTS+30_000, true, true)
	var n int
	_ = s.DB.QueryRow(`SELECT COUNT(*) FROM most_reminder`).Scan(&n)
	if n != 2 {
		t.Fatalf("%d reminder rows, want 2", n)
	}
	due, err := s.DueReminders(ctx, nowTS+40_000)
	if err != nil || len(due) != 1 || due[0].ThreadID != gid || !due[0].Notify || !due[0].Archive {
		t.Fatalf("due = %+v, %v", due, err)
	}

	// Fired: the group sorts to the top of the unpinned rows, above the more recent person thread.
	_ = s.MarkReminderFired(ctx, due[0].Key, nowTS+40_000)
	threads, _ := s.ListThreads(ctx, HubFilter{})
	if len(threads) < 1 || threads[0].ID != gid || threads[0].Reminder == nil || threads[0].Reminder.FiredTS == 0 {
		t.Fatalf("hub order = %+v", threads)
	}
	if due, _ = s.DueReminders(ctx, nowTS+40_000); len(due) != 0 {
		t.Fatal("fired reminder is still due")
	}
	if key, _ := s.FiredReminderOf(ctx, f.group); key != "conv:!group:most.local" {
		t.Fatalf("fired reminder of group = %q", key)
	}
	if key, _ := s.FiredReminderOf(ctx, f.dm); key != "" {
		t.Fatalf("fired reminder of dm = %q", key)
	}

	// A new message brings a snoozed thread back early, still marked: it fires at its time unless
	// the user opens the thread first (views.md "Reminders and snooze").
	if th := f.thread(t, HubFilter{IncludeArchived: true}, pid); th.Reminder == nil {
		t.Fatal("snooze not shown")
	}
	_ = s.ArchiveThread(ctx, pid) // snoozing hides the chat
	if th := f.thread(t, HubFilter{SnoozedOnly: true}, pid); th == nil || !th.Archived {
		t.Fatalf("snoozed_only misses the pending snooze: %+v", th)
	}
	f.message(t, f.dm, "reply", time.Now().Add(time.Second).UnixMilli())
	if th := f.thread(t, HubFilter{IncludeArchived: true}, pid); th.Reminder == nil || th.Reminder.FiredTS != 0 {
		t.Fatalf("snooze after a new message = %+v", th.Reminder)
	}
	// The Snoozed filter keeps the pending snooze, back early or not, and drops the fired one.
	snoozed, err := s.ListThreads(ctx, HubFilter{SnoozedOnly: true})
	if err != nil || len(snoozed) != 1 || snoozed[0].ID != pid {
		t.Fatalf("snoozed_only = %+v, %v", snoozed, err)
	}
	if r, _ := s.ReminderOfConversation(ctx, f.dm); r == nil || r.ThreadID != pid {
		t.Fatalf("snooze of the dm = %+v", r)
	}

	r, err := s.ClearReminder(ctx, gid)
	if err != nil || r == nil || !r.Notify {
		t.Fatalf("clear = %+v, %v", r, err)
	}
	if r, _ = s.ClearReminder(ctx, gid); r != nil {
		t.Fatal("cleared twice")
	}
}

func TestCuratedSchemaIsSafeToRerun(t *testing.T) {
	s := openTest(t)
	// The v7 statements are IF NOT EXISTS, so running them again (a renumbered upgrade) is harmless.
	if _, err := s.DB.Exec(curatedSchema); err != nil {
		t.Fatal(err)
	}
}

// TestUpgradeMakesSnoozesNotify checks the v10 upgrade (views.md "Reminders and snooze"): a timed
// snooze from before becomes one that notifies, a fired one keeps its mark, and a reminder that did
// not archive keeps firing without hiding its thread.
func TestUpgradeMakesSnoozesNotify(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	for _, q := range []string{
		`UPDATE most_version SET version = 9`,
		`INSERT INTO most_reminder (thread_key, due_ts, notify, archive, created_ts, fired_ts) VALUES ('conv:!a:most.local', 500, 0, 1, 1, NULL)`,
		`INSERT INTO most_reminder (thread_key, due_ts, notify, archive, created_ts, fired_ts) VALUES ('conv:!b:most.local', 600, 1, 0, 1, NULL)`,
		`INSERT INTO most_reminder (thread_key, due_ts, notify, archive, created_ts, fired_ts) VALUES ('conv:!c:most.local', 400, 0, 1, 1, 450)`,
	} {
		if _, err := s.DB.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if err := s.Upgrade(ctx); err != nil {
		t.Fatal(err)
	}
	type row struct {
		notify, archive bool
		fired           int64
	}
	want := map[string]row{
		"conv:!a:most.local": {true, true, 0},
		"conv:!b:most.local": {true, false, 0},
		"conv:!c:most.local": {true, true, 450},
	}
	for key, w := range want {
		r, err := s.reminderByKey(ctx, key)
		if err != nil || r == nil {
			t.Fatalf("%s: %+v %v", key, r, err)
		}
		if got := (row{r.Notify, r.Archive, r.FiredTS}); got != w {
			t.Errorf("%s = %+v, want %+v", key, got, w)
		}
	}
	if next, _ := s.NextReminderDue(ctx); next != 500 {
		t.Fatalf("next due = %d, want 500", next)
	}
}

func TestCallPreviewOnHubRows(t *testing.T) {
	ctx := context.Background()
	f := newCuratedFixture(t)
	pid := PersonThreadID(f.person)
	if th := f.thread(t, HubFilter{}, pid); th.PreviewCall != nil {
		t.Fatalf("a message preview has a call: %+v", th.PreviewCall)
	}
	call := func(native string, payload string, fromMe bool) {
		t.Helper()
		if _, err := f.s.InsertItem(ctx, &Item{AccountID: "whatsapp:1", ConversationID: f.dm, Kind: "call", NativeID: native,
			TS: time.Now().UnixMilli(), Summary: "call", FromMe: fromMe, Payload: json.RawMessage(payload)}, false); err != nil {
			t.Fatal(err)
		}
	}
	call("c1", `{"most.call_state":"ended","most.call_direction":"outgoing","most.call_duration":245,
		"com.beeper.action_message":{"type":"call","call_type":"voice"}}`, true)
	if got := f.thread(t, HubFilter{}, pid).PreviewCall; got == nil ||
		*got != (CallPreview{State: "ended", Direction: "outgoing", DurationSec: 245}) {
		t.Fatalf("outgoing call = %+v", got)
	}
	time.Sleep(2 * time.Millisecond)
	call("c2", `{"most.call_state":"missed","com.beeper.action_message":{"type":"call","call_type":"video"}}`, false)
	if got := f.thread(t, HubFilter{}, pid).PreviewCall; got == nil ||
		*got != (CallPreview{State: "missed", Direction: "incoming", Video: true}) {
		t.Fatalf("missed video call = %+v", got)
	}
}
