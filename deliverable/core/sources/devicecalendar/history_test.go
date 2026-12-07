package devicecalendar

import (
	"context"
	"testing"
	"time"

	"most/core/store"
)

// The history pass counts who attended together from older instances, and skips cancelled,
// declined and future events, events with too many attendees, and calendars the user does not read
// (directory.md "History pass").
func TestHistoryCountsCoAttendees(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC).UnixMilli()
	day := int64(24 * time.Hour / time.Millisecond)
	mine := Calendar{ID: "1", AccountName: "me@example.com", AccountType: "test", Owner: "me@example.com", Access: 700, Visible: true}
	holidays := Calendar{ID: "2", AccountName: "me@example.com", AccountType: "test", Access: 200, Visible: true}
	acc := AccountID(NetworkAndroid, "test", "me@example.com")
	many := []Attendee{{Email: "me@example.com", Status: 1}}
	for _, c := range "abcdefghijklmnopqrstu" { // 21 others
		many = append(many, Attendee{Email: string(c) + "@example.com"})
	}
	req := &Request{
		Network:   NetworkAndroid,
		Calendars: []Calendar{mine, holidays},
		Instances: []Instance{
			// Bob organized; Alice and the user attended.
			{EventID: "10", CalendarID: "1", Begin: now - 100*day, End: now - 100*day + 3600000, Title: "Planning", Organizer: "bob@example.com"},
			// The user organized with Alice.
			{EventID: "11", CalendarID: "1", Begin: now - 90*day, Organizer: "me@example.com"},
			{EventID: "12", CalendarID: "1", Begin: now - 80*day, Organizer: "bob@example.com", Status: 2},
			{EventID: "13", CalendarID: "1", Begin: now - 70*day, Organizer: "bob@example.com", SelfStatus: 2},
			{EventID: "14", CalendarID: "1", Begin: now + day, Organizer: "bob@example.com"},
			{EventID: "15", CalendarID: "1", Begin: now - 60*day, Organizer: "me@example.com"},
			{EventID: "16", CalendarID: "2", Begin: now - 50*day, Organizer: "bob@example.com"},
		},
		Attendees: map[string][]Attendee{
			"10": {{Email: "Bob@Example.com", Name: "Bob", Organizer: true}, {Email: "alice@example.com", Name: "Alice"}, {Email: "me@example.com", Status: 1}},
			"11": {{Email: "alice@example.com"}},
			"12": {{Email: "alice@example.com"}},
			"13": {{Email: "alice@example.com"}},
			"14": {{Email: "alice@example.com"}},
			"15": many,
			"16": {{Email: "alice@example.com"}},
		},
	}
	res, err := History(ctx, st, req, now)
	if err != nil {
		t.Fatal(err)
	}
	if res.Events != 6 || res.Counted != 6 {
		t.Fatalf("result %+v", res)
	}
	ident := func(addr string) int64 {
		var id int64
		if err := st.DB.QueryRow(`SELECT id FROM most_identity WHERE network = 'email' AND native_id = ?`, addr).Scan(&id); err != nil {
			t.Fatalf("%s: %v", addr, err)
		}
		return id
	}
	alice, bob := ident("alice@example.com"), ident("bob@example.com")
	byID := map[int64]store.MailCorrespondent{}
	cs, err := st.MailCorrespondents(ctx, acc)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cs {
		byID[c.IdentityID] = c
	}
	if len(cs) != 2 || byID[alice].Received != 1 || byID[alice].Sent != 1 || byID[bob].Received != 1 || byID[bob].Sent != 0 {
		t.Fatalf("correspondents %+v", cs)
	}
	if byID[alice].FirstTS != now-100*day || byID[alice].LastTS != now-90*day {
		t.Fatalf("alice's times %+v", byID[alice])
	}
	if n, err := st.MailPairCount(ctx, acc, alice, bob); err != nil || n != 1 {
		t.Fatalf("pair %d %v", n, err)
	}
	// Nothing stored as events, and no provenance.
	var items, sources int
	if err = st.DB.QueryRow(`SELECT COUNT(*) FROM most_item`).Scan(&items); err != nil {
		t.Fatal(err)
	}
	if err = st.DB.QueryRow(`SELECT COUNT(*) FROM most_identity_source`).Scan(&sources); err != nil {
		t.Fatal(err)
	}
	if items != 0 || sources != 0 {
		t.Fatalf("items %d, sources %d", items, sources)
	}
	// The same page again counts nothing.
	if res, err = History(ctx, st, req, now); err != nil || res.Counted != 0 {
		t.Fatalf("again %+v %v", res, err)
	}
	if cs, _ = st.MailCorrespondents(ctx, acc); len(cs) != 2 {
		t.Fatalf("again correspondents %+v", cs)
	}
}
