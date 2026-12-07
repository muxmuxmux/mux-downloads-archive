package graph

import (
	"fmt"
	"testing"
	"time"

	"most/core/store"
)

// TestNearby: the city from a name or a point (only the city is kept); who lives here and near;
// a visitor from elsewhere at a calendar event here is in town and lifts their row today; an event
// in another city is a trip listing who lives there.
func TestNearby(t *testing.T) {
	f := newFixture(t)
	here := f.person("Here", "card", "androidcontacts/device/a")
	f.person("Near", "card", "androidcontacts/device/b")
	visitor := f.person("Visitor", "card", "androidcontacts/device/c", "email/v@example.com")
	f.person("Lisboeta", "card", "androidcontacts/device/d")
	f.on()
	f.ingest(ContactCard{NativeID: "device/a", Addresses: []CardAddress{{City: "Bratislava", Country: "Slovakia"}}},
		ContactCard{NativeID: "device/b", Addresses: []CardAddress{{City: "Wien", Country: "Austria"}}},
		ContactCard{NativeID: "device/c", Addresses: []CardAddress{{City: "Toronto", Country: "Canada"}}},
		ContactCard{NativeID: "device/d", Addresses: []CardAddress{{Formatted: "Rua X 1, 1100 Lisboa, Portugal"}}})
	if _, err := f.g.SetMyCity(f.ctx, "Nowhere Xyz", nil, nil); err == nil {
		t.Fatal("unknown city accepted")
	}
	lat, lon := 48.15, 17.10
	c, err := f.g.SetMyCity(f.ctx, "", &lat, &lon)
	if err != nil || c.Name != "Bratislava" {
		t.Fatalf("city %+v %v", c, err)
	}
	db, _ := f.g.conn(true)
	if raw, _ := metaGet(f.ctx, db, "nearby/city"); raw == "" || contains(raw, "48.15") {
		t.Fatalf("stored the point, not the city: %s", raw)
	}
	_ = f.st.UpsertAccount(f.ctx, &store.Account{ID: "androidcalendar:x", Kind: "calendar", Network: "androidcalendar"})
	add := func(native string, start time.Time, location string, attendee bool) {
		cid, _, _ := f.st.EnsureConversation(f.ctx, "conv/"+native, "androidcalendar:x", "event")
		it := &store.Item{AccountID: "androidcalendar:x", ConversationID: cid, Kind: "event", NativeID: native, TS: start.UnixMilli(),
			Payload: []byte(fmt.Sprintf(`{"title":%q,"location":%q,"start":%d,"end":%d}`, native, location, start.UnixMilli(),
				start.Add(time.Hour).UnixMilli()))}
		if _, err := f.st.InsertItem(f.ctx, it, false); err != nil {
			t.Fatal(err)
		}
		if attendee {
			var iid int64
			_ = f.st.DB.QueryRow(`SELECT id FROM most_identity WHERE network = 'email'`).Scan(&iid)
			_ = f.st.AddItemIdentity(f.ctx, it.ID, iid, "attendee")
		}
	}
	add("Dinner", time.Date(2026, 11, 23, 19, 0, 0, 0, f.loc), "Hlavné námestie 1, Bratislava", true)
	add("Conference", time.Date(2026, 11, 26, 9, 0, 0, 0, f.loc), "Web Summit, Lisbon", false)
	res, err := f.g.Nearby(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Here) != 1 || res.Here[0].Person.ID != here || len(res.Near) != 1 || res.Near[0].City != "Vienna" {
		t.Fatalf("here %+v near %+v", res.Here, res.Near)
	}
	if len(res.InTown) != 1 || res.InTown[0].Person.ID != visitor || res.InTown[0].Line != "In Bratislava today" {
		t.Fatalf("in town %+v", res.InTown)
	}
	if len(res.Trips) != 1 || res.Trips[0].Line != "Lisbon on Thursday" || res.Trips[0].Detail != "Lisboeta lives there" {
		t.Fatalf("trips %+v", res.Trips)
	}
	dec, _ := f.g.Decorate(f.ctx)
	if len(dec) != 1 || dec[0].PersonID != visitor || !dec[0].Lift {
		t.Fatalf("decorations %+v", dec)
	}
	if n := len(f.cards(KindTrip)) + len(f.cards(KindInTown)); n != 2 {
		t.Fatalf("today nearby cards %d", n)
	}
	places, _ := f.g.Places(f.ctx, "")
	for _, p := range places.Places {
		if !p.Matched {
			t.Errorf("unmatched place %+v", p)
		}
	}
	if err = f.g.Forget(f.ctx, SourceNearby); err != nil || f.g.MyCity(f.ctx) != nil {
		t.Fatalf("forget kept the city: %v", err)
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
