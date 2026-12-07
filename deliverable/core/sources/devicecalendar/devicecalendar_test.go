package devicecalendar

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"

	"most/core/dedup"
	"most/core/people"
	"most/core/store"
)

func openStore(t *testing.T) *store.Store {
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

func convByTitle(t *testing.T, s *store.Store, title string) *store.Conversation {
	t.Helper()
	var id int64
	if err := s.DB.QueryRow(`SELECT id FROM most_conversation WHERE title = ? AND kind = 'event'`, title).Scan(&id); err != nil {
		t.Fatalf("conversation %q: %v", title, err)
	}
	c, err := s.GetConversation(context.Background(), id)
	if err != nil || c == nil {
		t.Fatal(err)
	}
	return c
}

func count(t *testing.T, s *store.Store, q string, args ...any) int {
	t.Helper()
	var n int
	if err := s.DB.QueryRow(q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

const (
	day  = int64(24 * time.Hour / time.Millisecond)
	hour = int64(time.Hour / time.Millisecond)
)

func request(now int64) *Request {
	return &Request{
		Network: NetworkAndroid, WindowStart: now - 30*day, WindowEnd: now + 14*day,
		Calendars: []Calendar{
			{ID: "1", AccountName: "me@gmail.com", AccountType: "com.google", Name: "me@gmail.com", Color: 0xFF3366CC, Owner: "me@gmail.com", Access: 700, Visible: true},
			{ID: "2", AccountName: "me@gmail.com", AccountType: "com.google", Name: "Holidays in Slovakia", Owner: "sk#holiday@group.v.calendar.google.com", Access: 200, Visible: true},
			{ID: "3", AccountName: "me@work.com", AccountType: "com.android.exchange", Name: "Calendar", Owner: "me@work.com", Access: 700, Visible: true},
		},
		Instances: []Instance{
			// A coffee with one other person, two days ago, invited by email.
			{EventID: "10", CalendarID: "1", Begin: now - 2*day, End: now - 2*day + 3600_000, Title: "Coffee with Nadja",
				Organizer: "me@gmail.com", UID: "coffee-uid@google.com", Location: "https://meet.google.com/abc-defg-hij"},
			// A weekly standup on the work calendar with a Zoom link: last week, tomorrow, next week.
			{EventID: "20", CalendarID: "3", Begin: now - 6*day, End: now - 6*day + 900_000, Title: "Standup", Recurring: true, FirstOfSeries: true,
				Organizer: "boss@work.com", UID: "standup-uid", SelfStatus: 1, Description: "Join: https://us02web.zoom.us/j/81234567890?pwd=abc."},
			{EventID: "20", CalendarID: "3", Begin: now + day, End: now + day + 900_000, Title: "Standup", Recurring: true,
				Organizer: "boss@work.com", UID: "standup-uid", SelfStatus: 1, Description: "Join: https://us02web.zoom.us/j/81234567890?pwd=abc."},
			{EventID: "21", SeriesID: "20", CalendarID: "3", Begin: now + 8*day, End: now + 8*day + 900_000, Title: "Standup (moved)", Recurring: true,
				Organizer: "boss@work.com", UID: "standup-uid", SelfStatus: 1},
			// The dentist, alone, in three days.
			{EventID: "30", CalendarID: "1", Begin: now + 3*day, End: now + 3*day + 1800_000, Title: "Dentist"},
			// A holiday on a read-only calendar: off by default.
			{EventID: "40", CalendarID: "2", Begin: now + 4*day, End: now + 5*day, AllDay: true, Title: "Christmas"},
		},
		Attendees: map[string][]Attendee{
			"10": {{Email: "me@gmail.com", Status: 1, Organizer: true}, {Name: "Nadja", Email: "Nadja@Example.com", Status: 1}},
			"20": {{Name: "Boss", Email: "boss@work.com", Organizer: true, Status: 1}, {Name: "Eve", Email: "eve@work.com", Status: 4}, {Email: "me@work.com", Status: 1}},
			"21": {{Name: "Boss", Email: "boss@work.com", Organizer: true, Status: 1}, {Name: "Eve", Email: "eve@work.com"}, {Email: "me@work.com", Status: 1}},
		},
		Reminders: map[string][]int{"20": {10}, "30": {60, 1440}},
	}
}

// The phone calendar becomes event conversations in the right threads, deduplicates with the
// invitation email, keeps the hub sorted by started events only, and matches the phone exactly
// within the window (calendar-meetings.md "Phone calendar on Android").
func TestSync(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	now := time.Now().UnixMilli()

	// Nadja is known from Telegram and email; the invitation email for the coffee is already here.
	tg, _, _ := s.EnsureIdentity(ctx, "telegram", "555", "")
	_ = s.SetIdentityName(ctx, tg, "Nadja")
	mail, _, _ := s.EnsureIdentity(ctx, "gmail", "nadja@example.com", "")
	_ = s.AddIdentityKey(ctx, mail, "email", "nadja@example.com")
	_ = s.AddIdentityKey(ctx, tg, "email", "nadja@example.com")
	_ = s.UpsertAccount(ctx, &store.Account{ID: "gmail:me@gmail.com", Kind: "email", Network: "gmail"})
	inviteConv, _, _ := s.EnsureConversation(ctx, "gmail:me@gmail.com/thr1", "gmail:me@gmail.com", "email_thread")
	invite := &store.Item{AccountID: "gmail:me@gmail.com", ConversationID: inviteConv, Kind: "email", NativeID: "invite-1", TS: now - 5*day, Summary: "Invitation: Coffee"}
	if _, err := s.InsertItem(ctx, invite, false); err != nil {
		t.Fatal(err)
	}
	ics := "BEGIN:VCALENDAR\nMETHOD:REQUEST\nBEGIN:VEVENT\nUID:coffee-uid@google.com\nDTSTART:20261121T150000Z\nEND:VEVENT\nEND:VCALENDAR\n"
	if _, err := dedup.Attach(ctx, s, invite.ID, "Coffee", 0, dedup.KeysFromICS([]byte(ics))); err != nil {
		t.Fatal(err)
	}

	res, err := Sync(ctx, s, request(now))
	if err != nil {
		t.Fatal(err)
	}
	if res.Calendars != 2 || res.Events != 5 || res.Added != 5 || res.Removed != 0 {
		t.Fatalf("first sync: %+v", res)
	}
	if len(res.Accounts) != 2 {
		t.Fatalf("accounts: %v", res.Accounts)
	}
	work, _ := s.GetAccount(ctx, AccountID(NetworkAndroid, "com.android.exchange", "me@work.com"))
	if work == nil || work.Kind != "calendar" || work.State != StateSynced || work.StateMessage != "Synced 3 events" || work.RemoteName != "me@work.com" {
		t.Fatalf("work account: %+v", work)
	}
	if n := count(t, s, `SELECT COUNT(*) FROM most_conversation WHERE title = 'Christmas'`); n != 0 {
		t.Error("a read-only calendar is off by default")
	}

	e := people.NewEngine(s)
	if _, err = e.Recompute(ctx); err != nil {
		t.Fatal(err)
	}
	coffee := convByTitle(t, s, "Coffee with Nadja")
	var nadjaPerson int64
	_ = s.DB.QueryRow(`SELECT person_id FROM most_person_identity WHERE identity_id = ?`, tg).Scan(&nadjaPerson)
	if coffee.ThreadKind != "person" || coffee.ThreadPersonID == nil || *coffee.ThreadPersonID != nadjaPerson {
		t.Errorf("a 1:1 event joins the person's thread: %+v (Nadja is %d)", coffee, nadjaPerson)
	}
	if coffee.LastActivityTS != now-2*day {
		t.Errorf("a past event sorts by its start: %d", coffee.LastActivityTS)
	}
	standup := convByTitle(t, s, "Standup (moved)") // the series takes its latest instance's title
	if standup.ThreadKind != "standalone" {
		t.Errorf("an event with two other attendees and no such group stands alone: %+v", standup)
	}
	if standup.LastActivityTS != now-6*day {
		t.Errorf("a weekly series sorts by its latest surfaced instance's start: %d", standup.LastActivityTS)
	}
	dentist := convByTitle(t, s, "Dentist")
	if dentist.ThreadKind != "standalone" || dentist.LastActivityTS != 0 {
		t.Errorf("a future event alone is standalone and not yet a hub row: %+v", dentist)
	}

	// The event and its invitation are one activity.
	evItem, _ := s.ItemByNativeID(ctx, convNativeID(AccountID(NetworkAndroid, "com.google", "me@gmail.com"), "1", "10")+"@"+itoa(now-2*day))
	if evItem == nil {
		t.Fatal("coffee item missing")
	}
	srcs, err := s.ActivitySources(ctx, evItem.ID)
	if err != nil || len(srcs) != 1 || srcs[0].ItemID != invite.ID || srcs[0].Network != "gmail" {
		t.Fatalf("the invitation is a source of the event's activity: %+v, %v", srcs, err)
	}
	var p Payload
	_ = json.Unmarshal(evItem.Payload, &p)
	if p.JoinKind != dedup.JoinMeet || p.JoinURL != "https://meet.google.com/abc-defg-hij" || !p.FromMe || p.SelfStatus != "accepted" {
		t.Errorf("coffee payload: %+v", p)
	}
	if len(p.Attendees) != 1 || p.Attendees[0].Name != "Nadja" || p.Color != "#3366CC" {
		t.Errorf("the user's own address is left out of the attendees: %+v", p)
	}

	// The standup instances: the Zoom link, the organizer as sender, distinct activities per instance.
	items, _ := s.ConversationItems(ctx, standup.ID)
	if len(items) != 3 {
		t.Fatalf("standup items: %d", len(items))
	}
	p = Payload{}
	_ = json.Unmarshal(items[1].Payload, &p)
	if p.JoinKind != dedup.JoinZoom || p.JoinURL != "https://us02web.zoom.us/j/81234567890?pwd=abc" || p.FromMe || len(p.Reminders) != 1 {
		t.Errorf("standup payload: %+v", p)
	}
	if items[1].SenderIdentityID == nil {
		t.Error("the organizer is the event's sender")
	}
	if n := count(t, s, `SELECT COUNT(DISTINCT activity_id) FROM most_item WHERE conversation_id = ?`, standup.ID); n != 3 {
		t.Errorf("each instance of a recurring event is its own activity: %d", n)
	}
	keys, _ := dedup.ActivityKeys(ctx, s, mustActivity(t, s, items[0].ID))
	if !hasKey(keys, dedup.ICalKey("standup-uid", time.Time{})) || !hasKey(keys, dedup.ZoomKey("81234567890", time.UnixMilli(items[0].TS))) {
		t.Errorf("the first instance carries the bare UID and the Zoom key: %v", keys)
	}

	// Agenda: in-window events, oldest first.
	entries, err := s.EventsBetween(ctx, now, now+14*day, 0)
	if err != nil || len(entries) != 3 || entries[0].Title != "Standup (moved)" || entries[1].Title != "Dentist" {
		t.Fatalf("upcoming: %+v, %v", entries, err)
	}
	if next, _ := s.NextEventSurface(ctx, now); next != now+day-10*60_000 {
		t.Errorf("the next surface is tomorrow's standup at its 10-minute alert: %d", next)
	}

	// Unchanged: nothing written.
	res, err = Sync(ctx, s, request(now))
	if err != nil || res.Added != 0 || res.Changed != 0 || res.Removed != 0 {
		t.Fatalf("unchanged resync: %+v, %v", res, err)
	}

	// The dentist is deleted on the phone, the holidays switched on, the work account removed.
	req := request(now)
	req.Instances = append(req.Instances[:4], req.Instances[5])
	req.Calendars = req.Calendars[:2]
	if err = s.SetPref(ctx, PrefScope, "cal/2", "on"); err != nil {
		t.Fatal(err)
	}
	res, err = Sync(ctx, s, req)
	if err != nil || res.Added != 1 || res.Removed != 1 {
		t.Fatalf("resync: %+v, %v", res, err)
	}
	if n := count(t, s, `SELECT COUNT(*) FROM most_conversation WHERE title = 'Dentist'`); n != 0 {
		t.Error("an event deleted on the phone loses its conversation")
	}
	if n := count(t, s, `SELECT COUNT(*) FROM most_conversation WHERE title = 'Christmas'`); n != 1 {
		t.Error("a calendar switched on is read")
	}
	if acc, _ := s.GetAccount(ctx, work.ID); acc != nil {
		t.Error("an account removed from the phone loses its events")
	}
	if n := count(t, s, `SELECT COUNT(*) FROM most_item WHERE account_id = ?`, work.ID); n != 0 {
		t.Errorf("work items left: %d", n)
	}

	// The holidays calendar switched off again: its events go, even outside the window.
	if err = s.SetPref(ctx, PrefScope, "cal/2", "off"); err != nil {
		t.Fatal(err)
	}
	if _, err = Sync(ctx, s, req); err != nil {
		t.Fatal(err)
	}
	if n := count(t, s, `SELECT COUNT(*) FROM most_conversation WHERE title = 'Christmas'`); n != 0 {
		t.Error("a calendar switched off loses its events")
	}
	// History before the window stays.
	if n := count(t, s, `SELECT COUNT(*) FROM most_item WHERE kind = 'event'`); n != 1 {
		t.Errorf("events left: %d", n)
	}
	req.WindowStart, req.WindowEnd = now, now+14*day
	req.Instances = nil
	if _, err = Sync(ctx, s, req); err != nil {
		t.Fatal(err)
	}
	if n := count(t, s, `SELECT COUNT(*) FROM most_item WHERE kind = 'event'`); n != 1 {
		t.Error("an instance older than the window stays as history")
	}
}

func itoa(n int64) string { b, _ := json.Marshal(n); return string(b) }

func mustActivity(t *testing.T, s *store.Store, itemID int64) int64 {
	t.Helper()
	var id sql.NullInt64
	if err := s.DB.QueryRow(`SELECT activity_id FROM most_item WHERE id = ?`, itemID).Scan(&id); err != nil || !id.Valid {
		t.Fatalf("item %d has no activity: %v", itemID, err)
	}
	return id.Int64
}

func hasKey(keys []dedup.Key, k dedup.Key) bool {
	for _, x := range keys {
		if x == k {
			return true
		}
	}
	return false
}

func TestRefreshEventActivity(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	now := time.Now().UnixMilli()
	req := request(now)
	if _, err := Sync(ctx, s, req); err != nil {
		t.Fatal(err)
	}
	// An hour after the dentist starts, its thread is a hub row at its start.
	if n, err := s.RefreshEventActivity(ctx, now+3*day+3600_000); err != nil || n < 1 {
		t.Fatalf("refresh: %d, %v", n, err)
	}
	if c := convByTitle(t, s, "Dentist"); c.LastActivityTS != now+3*day {
		t.Errorf("dentist after it started: %d", c.LastActivityTS)
	}
	if n, _ := s.RefreshEventActivity(ctx, now+3*day+3600_000); n != 0 {
		t.Errorf("a second refresh changes nothing: %d", n)
	}
}

func TestCalendarResourcesStayInEventDetailsWithoutPeopleLinks(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UnixMilli()
	req := request(now)
	req.Instances = req.Instances[:1]
	req.Instances[0].Organizer = "room@example.com"
	req.Attendees["10"] = []Attendee{
		{Email: "room@example.com", Name: "Meeting room", Organizer: true, Resource: true},
		{Email: "equipment@example.com", Name: "Equipment", Resource: true},
		{Email: "alice@example.com", Name: "Alice", Status: 1},
	}
	st := openStore(t)
	if _, err := Sync(ctx, st, req); err != nil {
		t.Fatal(err)
	}
	var raw []byte
	var sender sql.NullInt64
	if err := st.DB.QueryRow(`SELECT payload, sender_identity_id FROM most_item WHERE kind = 'event'`).Scan(&raw, &sender); err != nil {
		t.Fatal(err)
	}
	var payload Payload
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatal(err)
	}
	if sender.Valid || payload.Organizer == nil || !payload.Organizer.Resource || len(payload.Attendees) != 3 ||
		!payload.Attendees[1].Resource || !payload.Attendees[2].Resource {
		t.Fatalf("resources were lost from event details or linked as a person: %+v", payload)
	}
	if n := count(t, st, `SELECT COUNT(*) FROM most_identity WHERE network = 'email' AND native_id IN ('room@example.com', 'equipment@example.com')`); n != 0 {
		t.Fatal("live sync created resource identities")
	}
	if n := count(t, st, `SELECT COUNT(*) FROM most_item_identity WHERE role = 'attendee'`); n != 1 {
		t.Fatalf("got %d linked attendees, want Alice only", n)
	}
	older := openStore(t)
	if _, err := History(ctx, older, req, now); err != nil {
		t.Fatal(err)
	}
	if n := count(t, older, `SELECT COUNT(*) FROM most_identity WHERE network = 'email' AND native_id IN ('room@example.com', 'equipment@example.com')`); n != 0 {
		t.Fatal("history backfill created resource identities")
	}
}
