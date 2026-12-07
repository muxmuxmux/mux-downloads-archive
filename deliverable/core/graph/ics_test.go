package graph

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"most/core/store"
)

const testICS = "BEGIN:VCALENDAR\r\nVERSION:2.0\r\n" +
	"BEGIN:VEVENT\r\nUID:ev1@lu.ma\r\nSUMMARY:Founders\\, Coffee\r\nDTSTART:20261125T080000Z\r\nDTEND:20261125T090000Z\r\n" +
	"LOCATION:Café\\, Bratislava\r\nURL:https://lu.ma/abc\r\nATTENDEE;CN=Sofia:mailto:Sofia@example.com\r\nEND:VEVENT\r\n" +
	"BEGIN:VEVENT\r\nUID:ev2@lu.ma\r\nSUMMARY:Nobody we know\r\nDTSTART;VALUE=DATE:20261126\r\nEND:VEVENT\r\n" +
	"BEGIN:VEVENT\r\nUID:ev3@lu.ma\r\nSUMMARY:Far future\r\nDTSTART:20270601T080000Z\r\nEND:VEVENT\r\n" +
	"END:VCALENDAR\r\n"

// TestCalendarFeeds: a feed is fetched once an hour with If-Modified-Since; an event with a known
// attendee shows in Today; one nobody known attends does not; removing the feed deletes it.
func TestCalendarFeeds(t *testing.T) {
	f := newFixture(t)
	f.person("Sofia", "engaged", "email/sofia@example.com")
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		if r.Header.Get("If-Modified-Since") == "Mon, 23 Nov 2026 08:00:00 GMT" {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("Last-Modified", "Mon, 23 Nov 2026 08:00:00 GMT")
		_, _ = w.Write([]byte(testICS))
	}))
	defer srv.Close()
	f.on()
	if err := f.g.AddFeed(f.ctx, "ftp://nope"); err == nil {
		t.Fatal("ftp feed accepted")
	}
	if err := f.g.AddFeed(f.ctx, srv.URL+"/cal.ics"); err != nil {
		t.Fatal(err)
	}
	if changed, err := f.g.FetchFeeds(f.ctx, srv.Client()); err != nil || !changed {
		t.Fatalf("fetch %v %v", changed, err)
	}
	cards := f.cards(KindEvent)
	if len(cards) != 1 || cards[0].Title != "Founders, Coffee" || !strings.Contains(cards[0].Line, "Sofia is going") ||
		cards[0].PointerURL != "https://lu.ma/abc" || cards[0].Detail != "Café, Bratislava" {
		t.Fatalf("cards %+v", cards)
	}
	// Within the hour nothing is fetched; after it, a conditional request answers 304.
	_, _ = f.g.FetchFeeds(f.ctx, srv.Client())
	if hits != 1 {
		t.Fatalf("%d fetches within the hour", hits)
	}
	f.now = f.now.Add(2 * time.Hour)
	changed, _ := f.g.FetchFeeds(f.ctx, srv.Client())
	if hits != 2 || changed {
		t.Fatalf("hits %d changed %v", hits, changed)
	}
	src := f.g.SourceList(f.ctx)
	for _, s := range src {
		if s.ID == SourceICS && (len(s.Hosts) != 1 || s.Hosts[0] != "127.0.0.1") {
			t.Fatalf("hosts %+v", s.Hosts)
		}
	}
	if err := f.g.RemoveFeed(f.ctx, srv.URL+"/cal.ics"); err != nil {
		t.Fatal(err)
	}
	f.now = f.now.Add(-2 * time.Hour)
	if len(f.cards(KindEvent)) != 0 {
		t.Fatal("removed feed still shows")
	}
}

func TestCalendarFeedMatchesOnlyUnambiguousCardEmails(t *testing.T) {
	f := newFixture(t)
	f.person("Sofia", "card", "androidcontacts/device/sofia")
	f.person("Alice", "card", "maccontacts/device/alice")
	for network, native := range map[string]string{"androidcontacts": "device/sofia", "maccontacts": "device/alice"} {
		id, _, err := f.st.EnsureIdentity(f.ctx, network, native, "")
		if err != nil {
			t.Fatal(err)
		}
		if err := f.st.AddIdentityKey(f.ctx, id, "email", "family@example.com"); err != nil {
			t.Fatal(err)
		}
		if network == "androidcontacts" {
			if err := f.st.AddIdentityKey(f.ctx, id, "email", "sofia@example.com"); err != nil {
				t.Fatal(err)
			}
		}
	}
	f.on()
	start := f.now.Add(24 * time.Hour).UnixMilli()
	events := []icsEvent{
		{UID: "unique", Title: "Reading club", Start: start, Attendees: []string{"sofia@example.com"}},
		{UID: "shared", Title: "Shared invite", Start: start, Attendees: []string{"family@example.com"}},
	}
	if _, err := f.g.storeFeed(f.ctx, "https://example.com/events.ics", "example.com", events); err != nil {
		t.Fatal(err)
	}
	if cards := f.cards(KindEvent); len(cards) != 1 || cards[0].Title != "Reading club" || !strings.Contains(cards[0].Line, "Sofia is going") {
		t.Fatalf("expected only the event with an unambiguous card address: %+v", cards)
	}
}

// TestParseICSDates: folded lines and a TZID start.
func TestParseICSDates(t *testing.T) {
	evs, err := ParseICS(strings.NewReader("BEGIN:VEVENT\nUID:x\nSUMMARY:Long\n line\nDTSTART;TZID=Europe/Bratislava:20261125T190000\nEND:VEVENT\n"))
	if err != nil || len(evs) != 1 || evs[0].Title != "Longline" {
		t.Fatalf("%+v %v", evs, err)
	}
	loc, _ := time.LoadLocation("Europe/Bratislava")
	if want := time.Date(2026, 11, 25, 19, 0, 0, 0, loc).UnixMilli(); evs[0].Start != want {
		t.Fatalf("start %v", time.UnixMilli(evs[0].Start))
	}
}

// TestEventCrossing: a phone calendar event gains a person Facebook's email says is going.
func TestEventCrossing(t *testing.T) {
	f := newFixture(t)
	adam := f.person("Adam Roe", "engaged", "whatsapp/adam")
	f.mail("notification@facebookmail.com", "Adam Roe is going to Web Summit", "", f.now.Add(-time.Hour))
	_ = f.st.UpsertAccount(f.ctx, &store.Account{ID: "androidcalendar:x", Kind: "calendar", Network: "androidcalendar"})
	cid, _, _ := f.st.EnsureConversation(f.ctx, "conv/ws", "androidcalendar:x", "event")
	start := time.Date(2026, 11, 25, 9, 0, 0, 0, f.loc)
	if _, err := f.st.InsertItem(f.ctx, &store.Item{AccountID: "androidcalendar:x", ConversationID: cid, Kind: "event", NativeID: "ws",
		TS: start.UnixMilli(), Payload: []byte(`{"title":"Web Summit"}`)}, false); err != nil {
		t.Fatal(err)
	}
	f.on()
	_ = f.g.SetSourceOn(f.ctx, SourceEventMail, true)
	f.scan()
	cards := f.cards(KindEvent)
	if len(cards) != 1 || cards[0].People[0].ID != adam {
		t.Fatalf("cards %+v", cards)
	}
}
