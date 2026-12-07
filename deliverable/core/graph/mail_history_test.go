package graph

import (
	"fmt"
	"math"
	"testing"
	"time"

	"most/core/store"
)

// Email the history pass counted from headers joins the stored emails as the larger of the two
// counts: thread edges between people and the user's chat link (graph.md "Edge kinds", "Links to
// the user").
func TestMailHistoryLinks(t *testing.T) {
	f := newFixture(t)
	me := f.person("Me", "engaged", "whatsapp/me")
	if _, err := f.st.DB.Exec(`UPDATE most_person SET is_self = 1 WHERE id = ?`, me); err != nil {
		t.Fatal(err)
	}
	ana := f.person("Ana", "engaged", "gmail/ana@example.com")
	ben := f.person("Ben", "engaged", "gmail/ben@example.com")
	cid := f.person("Cid", "engaged", "gmail/cid@example.com")
	identity := func(addr string) int64 {
		id, _, err := f.st.EnsureIdentity(f.ctx, "gmail", addr, "")
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	anaI, benI, cidI := identity("ana@example.com"), identity("ben@example.com"), identity("cid@example.com")

	// Stored: three messages and two emails with Ana in her thread, one email to Ana and Ben,
	// three to Ben and Cid.
	at := f.now.Add(-time.Hour)
	f.talk(ana, []time.Time{at, at, at}, func(int) bool { return false })
	f.conv++
	anaConv, _, err := f.st.EnsureConversation(f.ctx, "ana-mail", "gmail:1", "email_thread")
	if err != nil {
		t.Fatal(err)
	}
	if err = f.st.SetConversationThread(f.ctx, anaConv, "person", &ana); err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		if _, err = f.st.InsertItem(f.ctx, &store.Item{AccountID: "gmail:1", ConversationID: anaConv, Kind: "email",
			NativeID: fmt.Sprintf("ana-mail/%d", i), TS: at.UnixMilli(), Summary: "x"}, false); err != nil {
			t.Fatal(err)
		}
	}
	f.email("Lunch", "gmail/ana@example.com", "gmail/ben@example.com")
	for range 3 {
		f.email("Project", "gmail/ben@example.com", "gmail/cid@example.com")
	}

	// From headers: Ana wrote 4 times and got 1, with Ben on 4 of them; Ben wrote twice with Cid on
	// one.
	ts := f.now.Add(-48 * time.Hour).UnixMilli()
	var page []store.MailHeader
	for i := range 4 {
		page = append(page, store.MailHeader{Key: fmt.Sprintf("a%d@example.com", i), TS: ts, Sender: anaI, Others: []int64{anaI, benI}})
	}
	page = append(page,
		store.MailHeader{Key: "s1@example.com", TS: ts, FromMe: true, Recipients: []int64{anaI}, Others: []int64{anaI}},
		store.MailHeader{Key: "b1@example.com", TS: ts, Sender: benI, Others: []int64{benI, cidI}},
		store.MailHeader{Key: "b2@example.com", TS: ts, Sender: benI, Others: []int64{benI}})
	if _, err = f.st.RecordMailHistory(f.ctx, "gmail:1", page); err != nil {
		t.Fatal(err)
	}
	f.on()

	n, err := f.g.networkOf(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	thread := func(x, y int64) *EdgeKind {
		e := n.edges[pairOf(x, y)]
		if e == nil {
			return nil
		}
		return e.kinds[EdgeThread]
	}
	if k := thread(ana, ben); k == nil || k.Count != 4 || k.Weight != 2 {
		t.Fatalf("ana and ben: %+v", k)
	}
	if k := thread(ben, cid); k == nil || k.Count != 3 || k.Weight != 1.5 {
		t.Fatalf("ben and cid: %+v", k)
	}
	chat := func(p int64) *EdgeKind {
		e := n.meEdges[p]
		if e == nil {
			return nil
		}
		return e.kinds[EdgeChat]
	}
	// Ana: 3 messages plus the larger of 2 stored emails and 5 from headers.
	if k := chat(ana); k == nil || k.Count != 8 || math.Abs(k.Weight-chatWeight(8)) > 1e-9 {
		t.Fatalf("ana's chat: %+v", k)
	}
	// Ben has no thread in mux: his chat link comes from headers alone.
	if k := chat(ben); k == nil || k.Count != 2 {
		t.Fatalf("ben's chat: %+v", k)
	}
	if k := chat(cid); k != nil {
		t.Fatalf("cid's chat: %+v", k)
	}
}
