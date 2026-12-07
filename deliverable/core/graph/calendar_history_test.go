package graph

import (
	"testing"
	"time"

	"most/core/store"
)

// Events the calendar history pass counted join the stored events as the larger of the two counts:
// meeting edges between people and the user's meeting link. Calendar rows in the email history
// tables never count as email (graph.md "Edge kinds", "Links to the user").
func TestCalendarHistoryMeetings(t *testing.T) {
	f := newFixture(t)
	me := f.person("Me", "engaged", "whatsapp/me")
	if _, err := f.st.DB.Exec(`UPDATE most_person SET is_self = 1 WHERE id = ?`, me); err != nil {
		t.Fatal(err)
	}
	ana := f.person("Ana", "engaged", "email/ana@example.com")
	ben := f.person("Ben", "engaged", "email/ben@example.com")
	cid := f.person("Cid", "engaged", "email/cid@example.com")
	ident := func(addr string) int64 {
		var id int64
		if err := f.st.DB.QueryRow(`SELECT id FROM most_identity WHERE network = 'email' AND native_id = ?`, addr).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	anaI, benI, cidI := ident("ana@example.com"), ident("ben@example.com"), ident("cid@example.com")
	const acc = "androidcalendar:test/me@example.com"
	if err := f.st.UpsertAccount(f.ctx, &store.Account{ID: acc, Kind: "calendar", Network: "androidcalendar"}); err != nil {
		t.Fatal(err)
	}
	// Stored: two events with Ana and Ben.
	for _, native := range []string{"e1", "e2"} {
		cid, _, err := f.st.EnsureConversation(f.ctx, "conv/"+native, acc, "event")
		if err != nil {
			t.Fatal(err)
		}
		it := &store.Item{AccountID: acc, ConversationID: cid, Kind: "event", NativeID: native,
			TS: f.now.Add(-24 * time.Hour).UnixMilli(), Summary: "Standup", Payload: []byte(`{"title":"Standup","self_status":"accepted"}`)}
		if _, err = f.st.InsertItem(f.ctx, it, false); err != nil {
			t.Fatal(err)
		}
		for _, id := range []int64{anaI, benI} {
			if err = f.st.AddItemIdentity(f.ctx, it.ID, id, "attendee"); err != nil {
				t.Fatal(err)
			}
		}
	}
	// From the history pass: Ana and Ben at three events (two of them the stored ones), Ben and Cid
	// at one, one more event the user organized with Ana alone.
	ts := f.now.Add(-200 * 24 * time.Hour).UnixMilli()
	page := []store.CalendarHistoryEvent{
		{Key: "h1", TS: ts, Others: []int64{anaI, benI}},
		{Key: "h2", TS: ts, Others: []int64{anaI, benI}},
		{Key: "h3", TS: ts, Others: []int64{anaI, benI}},
		{Key: "h4", TS: ts, Others: []int64{benI, cidI}},
		{Key: "h5", TS: ts, FromMe: true, Others: []int64{anaI}},
	}
	if _, err := f.st.RecordCalendarHistory(f.ctx, acc, page); err != nil {
		t.Fatal(err)
	}
	f.on()

	n, err := f.g.networkOf(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	kind := func(x, y int64, k string) *EdgeKind {
		e := n.edges[pairOf(x, y)]
		if e == nil {
			return nil
		}
		return e.kinds[k]
	}
	if k := kind(ana, ben, EdgeMeeting); k == nil || k.Count != 3 || k.Weight != 3 || len(k.Evidence) != 1 {
		t.Fatalf("ana and ben: %+v", k)
	}
	if k := kind(ben, cid, EdgeMeeting); k == nil || k.Count != 1 || k.Weight != 1 || len(k.Evidence) != 0 {
		t.Fatalf("ben and cid: %+v", k)
	}
	if k := kind(ana, ben, EdgeThread); k != nil {
		t.Fatalf("calendar history counted as email: %+v", k)
	}
	me1 := func(p int64, k string) *EdgeKind {
		e := n.meEdges[p]
		if e == nil {
			return nil
		}
		return e.kinds[k]
	}
	// Ana: the larger of 2 stored and 4 counted.
	if k := me1(ana, EdgeMeeting); k == nil || k.Count != 4 || k.Weight != 4 {
		t.Fatalf("ana's meeting link: %+v", k)
	}
	if k := me1(cid, EdgeMeeting); k == nil || k.Count != 1 {
		t.Fatalf("cid's meeting link: %+v", k)
	}
	if k := me1(ana, EdgeChat); k != nil {
		t.Fatalf("calendar history counted as chat: %+v", k)
	}
	if err := f.g.SetSourceOn(f.ctx, SourceCalendar, false); err != nil {
		t.Fatal(err)
	}
	n, err = f.g.networkOf(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if kind(ana, ben, EdgeMeeting) != nil || kind(ben, cid, EdgeMeeting) != nil || me1(ana, EdgeMeeting) != nil {
		t.Fatal("disabled Calendar source still contributed meeting links")
	}

}
