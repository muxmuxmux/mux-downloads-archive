package devicecalendar

import (
	"context"
	"testing"
	"time"

	"most/core/people"
	"most/core/store"
)

// Events join threads by their exact attendee set (calendar-meetings.md "Events in threads"): one
// other person is that person's merged thread, the exact members of a group are that group's thread,
// anything else stands alone.
func TestAttendeeSetThreads(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	now := time.Now().UnixMilli()
	e := people.NewEngine(s)

	// David Brook: two email addresses and Slack, merged by hand into one person.
	work, _, _ := s.EnsureIdentity(ctx, "gmail", "dave@initech.com", "")
	_ = s.AddIdentityKey(ctx, work, "email", "dave@initech.com")
	home, _, _ := s.EnsureIdentity(ctx, "gmail", "david.brook@gmail.com", "")
	_ = s.AddIdentityKey(ctx, home, "email", "david.brook@gmail.com")
	slack, _, _ := s.EnsureIdentity(ctx, "slack", "T1-U1", "")
	_ = s.SetIdentityName(ctx, slack, "David Brook")
	if _, err := e.Recompute(ctx); err != nil {
		t.Fatal(err)
	}
	david, _, err := e.Merge(ctx, nil, []int64{work, home, slack})
	if err != nil {
		t.Fatal(err)
	}
	// His Slack DM and an email from him, so his thread already has other channels.
	_ = s.UpsertAccount(ctx, &store.Account{ID: "slack:T1", Kind: "chat", Network: "slack"})
	dm, _, _ := s.EnsureConversation(ctx, "!dm:slack", "slack:T1", "dm")
	_ = s.AddConversationIdentity(ctx, dm, slack)
	msg := &store.Item{AccountID: "slack:T1", ConversationID: dm, Kind: "message", NativeID: "$m1", TS: now - 3*day, Summary: "see you Tuesday", SenderIdentityID: &slack}
	if _, err = s.InsertItem(ctx, msg, false); err != nil {
		t.Fatal(err)
	}

	// The Fords group on WhatsApp with Nadja and Eve, whose chat identities carry their emails.
	nadja, _, _ := s.EnsureIdentity(ctx, "whatsapp", "nadja", "")
	_ = s.AddIdentityKey(ctx, nadja, "email", "nadja@example.com")
	eve, _, _ := s.EnsureIdentity(ctx, "whatsapp", "eve", "")
	_ = s.AddIdentityKey(ctx, eve, "email", "eve@example.com")
	_ = s.UpsertAccount(ctx, &store.Account{ID: "whatsapp:1", Kind: "chat", Network: "whatsapp"})
	fords, _, _ := s.EnsureConversation(ctx, "!fords:wa", "whatsapp:1", "group")
	_ = s.AddConversationIdentity(ctx, fords, nadja)
	_ = s.AddConversationIdentity(ctx, fords, eve)
	if _, err = s.InsertItem(ctx, &store.Item{AccountID: "whatsapp:1", ConversationID: fords, Kind: "message", NativeID: "$f1",
		TS: now - 4*day, Summary: "hi", SenderIdentityID: &nadja}, false); err != nil {
		t.Fatal(err)
	}

	cal := Calendar{ID: "1", AccountName: "me@initech.com", AccountType: "com.google", Name: "Initech", Owner: "me@initech.com", Access: 700, Visible: true}
	inst := func(id, title string, begin int64) Instance {
		return Instance{EventID: id, CalendarID: "1", Begin: begin, End: begin + hour, Title: title, Organizer: "me@initech.com"}
	}
	me := Attendee{Email: "me@initech.com", Status: 1, Organizer: true}
	req := &Request{
		Network: NetworkAndroid, WindowStart: now - 30*day, WindowEnd: now + 14*day, Calendars: []Calendar{cal},
		Instances: []Instance{
			inst("1", "Dave 1:1", now-2*day),
			inst("2", "Fords dinner", now-day),
			inst("3", "Fords plus one", now-day),
		},
		Attendees: map[string][]Attendee{
			"1": {me, {Name: "David Brook", Email: "Dave@Initech.com"}},
			"2": {me, {Email: "nadja@example.com"}, {Email: "eve@example.com"}},
			"3": {me, {Email: "nadja@example.com"}, {Email: "eve@example.com"}, {Email: "stranger@example.com"}},
		},
	}
	if _, err = Sync(ctx, s, req); err != nil {
		t.Fatal(err)
	}
	if _, err = e.Recompute(ctx); err != nil {
		t.Fatal(err)
	}

	// 1:1: the event is in David's merged thread, interleaved with his Slack message.
	oneOnOne := convByTitle(t, s, "Dave 1:1")
	if oneOnOne.ThreadKind != "person" || oneOnOne.ThreadPersonID == nil || *oneOnOne.ThreadPersonID != david {
		t.Fatalf("a 1:1 event joins the merged person's thread: %+v (David is %d)", oneOnOne, david)
	}
	tl, err := s.PersonTimeline(ctx, david, store.TimelineQuery{})
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, en := range tl {
		if en.Item != nil {
			kinds = append(kinds, en.Item.Kind)
		}
	}
	if len(kinds) != 2 || kinds[0] != "message" || kinds[1] != "event" {
		t.Errorf("David's timeline interleaves his Slack message and the event: %v", kinds)
	}

	// The exact members of the Fords group: the group's thread.
	dinner := convByTitle(t, s, "Fords dinner")
	if dinner.ThreadKind != "group" || dinner.ThreadGroupID == nil || *dinner.ThreadGroupID != fords {
		t.Fatalf("an event with exactly a group's members joins its thread: %+v (Fords is %d)", dinner, fords)
	}
	if g, _ := s.GetConversation(ctx, fords); g == nil || g.ThreadGroupID == nil || *g.ThreadGroupID != fords {
		t.Errorf("the group anchors its own thread: %+v", g)
	}
	if store.ThreadIDOf(dinner) != store.ConversationThreadID(fords) {
		t.Errorf("thread of the dinner: %s", store.ThreadIDOf(dinner))
	}
	members, _, err := s.GroupConversations(ctx, fords)
	if err != nil || len(members) != 2 {
		t.Errorf("the group's thread holds the chat and the event: %d, %v", len(members), err)
	}

	// One attendee more than the group: standalone.
	plus := convByTitle(t, s, "Fords plus one")
	if plus.ThreadKind != "standalone" || plus.ThreadGroupID != nil {
		t.Errorf("a mismatched attendee set stands alone: %+v", plus)
	}

	// Recomputing again changes nothing (no churn between classify and group placement).
	ch, err := e.Recompute(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(ch.Conversations) != 0 {
		t.Errorf("a second recompute rewrote threads: %v", ch.Conversations)
	}

	// Merged with the same group on Messenger, the event follows the merged group's anchor.
	_ = s.UpsertAccount(ctx, &store.Account{ID: "messenger:1", Kind: "chat", Network: "messenger"})
	fm, _, _ := s.EnsureConversation(ctx, "!fords:fb", "messenger:1", "group")
	_ = s.AddConversationIdentity(ctx, fm, nadja)
	_ = s.AddConversationIdentity(ctx, fm, eve)
	if _, _, err = e.MergeGroups(ctx, []int64{fords, fm}); err != nil {
		t.Fatal(err)
	}
	if dinner = convByTitle(t, s, "Fords dinner"); dinner.ThreadGroupID == nil || *dinner.ThreadGroupID != fords {
		t.Errorf("an event with a merged group's members joins the merged group: %+v", dinner)
	}
}

// A timed event surfaces at its earliest alert, or at its start without one, whether it repeats
// daily or not; an all-day event at the midnight its day starts. The hub sorts it by its start
// (calendar-meetings.md "Surfacing").
func TestSurfacing(t *testing.T) {
	loc, err := time.LoadLocation("Europe/Bratislava")
	if err != nil {
		t.Fatal(err)
	}
	at := func(h, m int) int64 { return time.Date(2026, 11, 24, h, m, 0, 0, loc).UnixMilli() }
	midnight := at(0, 0)
	for _, c := range []struct {
		name      string
		in        Instance
		reminders []int
		want      int64
	}{
		{"one-off without alerts", Instance{Begin: at(14, 0)}, nil, at(14, 0)},
		{"one-off with one alert", Instance{Begin: at(14, 0)}, []int{30}, at(13, 30)},
		{"weekly with 10 and 5 minute alerts", Instance{Begin: at(16, 30), Recurring: true}, []int{5, 10}, at(16, 20)},
		{"daily with an alert", Instance{Begin: at(9, 30), Recurring: true, Daily: true}, []int{15}, at(9, 15)},
		{"daily without alerts", Instance{Begin: at(9, 30), Recurring: true, Daily: true}, nil, at(9, 30)},
		{"an alert at the start", Instance{Begin: at(9, 30)}, []int{0}, at(9, 30)},
		{"negative minutes are not alerts", Instance{Begin: at(9, 30)}, []int{-1}, at(9, 30)},
		{"all day ignores alerts", Instance{Begin: midnight, AllDay: true}, []int{60}, midnight},
	} {
		if got := SurfaceAt(&c.in, c.reminders, loc); got != c.want {
			t.Errorf("%s: surfaces at %s, want %s", c.name, time.UnixMilli(got).In(loc), time.UnixMilli(c.want).In(loc))
		}
	}

	// In the store: an instance enters the hub at its first alert with its start as the hub time, and
	// unsurfaced instances stay out of timelines.
	ctx := context.Background()
	s := openStore(t)
	now := time.Now().UnixMilli()
	cal := Calendar{ID: "1", AccountName: "me@x.com", AccountType: "com.google", Name: "Me", Owner: "me@x.com", Access: 700, Visible: true}
	req := &Request{
		Network: NetworkAndroid, WindowStart: now - day, WindowEnd: now + 14*day, Zone: "Europe/Bratislava", Calendars: []Calendar{cal},
		Instances: []Instance{
			{EventID: "1", CalendarID: "1", Begin: now + 30*60_000, End: now + hour, Title: "Soon"},
			{EventID: "2", CalendarID: "1", Begin: now + 2*hour, End: now + 3*hour, Title: "Later"},
		},
		Reminders: map[string][]int{"1": {45, 10}, "2": {60}},
	}
	if _, err = Sync(ctx, s, req); err != nil {
		t.Fatal(err)
	}
	soon, later := convByTitle(t, s, "Soon"), convByTitle(t, s, "Later")
	if soon.LastActivityTS != now+30*60_000 {
		t.Errorf("an event 30 min away, past its 45-minute alert, sorts by its start: %d", soon.LastActivityTS)
	}
	if later.LastActivityTS != 0 {
		t.Errorf("an event 2 h away is not in the inbox yet: %d", later.LastActivityTS)
	}
	if items, _ := s.ListItems(ctx, later.ID, 0, 10); len(items) != 0 {
		t.Errorf("an unsurfaced event is not in its timeline yet: %d", len(items))
	}
	if items, _ := s.ListItems(ctx, soon.ID, 0, 10); len(items) != 1 {
		t.Errorf("a surfaced event is in its timeline: %d", len(items))
	}
	if next, _ := s.NextEventSurface(ctx, now); next != now+hour {
		t.Errorf("the timer wakes when the next event surfaces: %d, want %d", next, now+hour)
	}
	if n, _ := s.RefreshEventActivity(ctx, now+hour); n != 1 {
		t.Errorf("at its surface time the later event enters the inbox: %d", n)
	}
}
