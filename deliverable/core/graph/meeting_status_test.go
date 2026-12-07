package graph

import (
	"testing"
	"time"

	"most/core/store"
)

// Only events that happened with the user link its attendees: a cancelled event or one the user
// declined makes no meeting link (graph.md "Edge kinds").
func TestMeetingEdgesSkipCancelledAndDeclined(t *testing.T) {
	f := newFixture(t)
	ana := f.person("Ana", "engaged", "email/ana@example.com")
	ben := f.person("Ben", "engaged", "email/ben@example.com")
	_ = f.st.UpsertAccount(f.ctx, &store.Account{ID: "androidcalendar:x", Kind: "calendar", Network: "androidcalendar"})
	add := func(native, payload string) {
		cid, _, err := f.st.EnsureConversation(f.ctx, "conv/"+native, "androidcalendar:x", "event")
		if err != nil {
			t.Fatal(err)
		}
		it := &store.Item{AccountID: "androidcalendar:x", ConversationID: cid, Kind: "event", NativeID: native,
			TS: f.now.Add(-24 * time.Hour).UnixMilli(), Summary: native, Payload: []byte(payload)}
		if _, err = f.st.InsertItem(f.ctx, it, false); err != nil {
			t.Fatal(err)
		}
		for _, email := range []string{"ana@example.com", "ben@example.com"} {
			var iid int64
			_ = f.st.DB.QueryRow(`SELECT id FROM most_identity WHERE network = 'email' AND native_id = ?`, email).Scan(&iid)
			if err = f.st.AddItemIdentity(f.ctx, it.ID, iid, "attendee"); err != nil {
				t.Fatal(err)
			}
		}
	}
	add("cancelled", `{"title":"Off","cancelled":true}`)
	add("declined", `{"title":"Nope","self_status":"declined"}`)
	f.on()
	linked := func() bool {
		res, err := f.g.Network(f.ctx, -1)
		if err != nil {
			t.Fatal(err)
		}
		for _, l := range res.Links {
			if (l.A == ana && l.B == ben) || (l.A == ben && l.B == ana) {
				return true
			}
		}
		return false
	}
	if linked() {
		t.Fatal("a cancelled or declined event linked its attendees")
	}
	add("held", `{"title":"Lunch","self_status":"accepted"}`)
	f.g.MainChanged()
	if !linked() {
		t.Fatal("an attended event did not link its attendees")
	}
}
