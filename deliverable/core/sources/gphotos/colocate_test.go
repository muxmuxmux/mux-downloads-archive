package gphotos

import (
	"context"
	"fmt"
	"testing"
	"time"

	"most/core/people"
	"most/core/store"
)

// TestColocationSources: a static location shared in a chat, a live location's newest point, a
// tracked flight naming the person as a passenger, and a hotel booking email from the person each
// suggest phone photos taken there and then, with their own reason; places or times that don't
// match suggest nothing. All data is fictional.
func TestColocationSources(t *testing.T) {
	ctx := context.Background()
	st := newStore(t)
	day := time.Date(2026, 8, 3, 12, 0, 0, 0, time.UTC).UnixMilli()
	hour := int64(3600 * 1000)
	_ = st.UpsertAccount(ctx, &store.Account{ID: "whatsapp:1", Kind: "chat", Network: "whatsapp"})
	ident := func(native, name string) int64 {
		id, _, err := st.EnsureIdentity(ctx, "whatsapp", native, "")
		if err != nil {
			t.Fatal(err)
		}
		_ = st.SetIdentityName(ctx, id, name)
		return id
	}
	n := 0
	item := func(sender int64, ts int64, kind, payload, relatesTo, relation string) string {
		n++
		cid, _, _ := st.EnsureConversation(ctx, fmt.Sprintf("dm%d", sender), "whatsapp:1", "dm")
		_ = st.AddConversationIdentity(ctx, cid, sender)
		native := fmt.Sprintf("it%d", n)
		it := &store.Item{AccountID: "whatsapp:1", ConversationID: cid, Kind: kind, NativeID: native, EventType: "m.room.message",
			TS: ts, Payload: []byte(payload), RelatesTo: relatesTo, RelationType: relation}
		if sender != 0 {
			it.SenderIdentityID = &sender
		}
		if _, err := st.InsertItem(ctx, it, false); err != nil {
			t.Fatal(err)
		}
		return native
	}
	bob, carol, eve := ident("bob", "Bob Roe"), ident("carol", "Carol Diaz"), ident("eve", "Eve Stone")
	ident("dan", "Dan Ito")
	// Bob shares where he is in Vienna, an hour before the photo.
	item(bob, day-hour, "message", `{"msgtype":"m.location","body":"Location","geo_uri":"geo:48.2085,16.3721"}`, "", "")
	// Carol starts a live location in Lisbon in the morning; its newest point is in Vienna at noon.
	start := item(carol, day-6*hour, "message", `{"msgtype":"m.location","body":"Live Location","geo_uri":"geo:38.7167,-9.1333",
		"org.matrix.msc3488.location":{"description":"Live Location"}}`, "", "")
	item(0, day, "message", `{"lat":48.21,"lng":16.37,"updated_ts":0}`, start, store.RelationLive)
	// A flight to Lisbon with Dan as a passenger, and a hotel in Lisbon booked by email from Eve, the next week.
	week := day + 7*24*hour
	cid, _, _ := st.EnsureConversation(ctx, "trk1", "whatsapp:1", "tracking")
	cid2, _, _ := st.EnsureConversation(ctx, "trk2", "whatsapp:1", "tracking")
	hotelMail := item(eve, week-48*hour, "email", `{}`, "", "")
	for _, q := range []struct {
		conv       int64
		kind       string
		start, end int64
		native     string
		finding    string
	}{
		{cid, "flight", week, week + 3*hour, "src1", `{"kind":"flight","passengers":["DAN ITO"],"from":{"code":"VIE","name":"Vienna"},"to":{"code":"LIS","name":"Lisbon"}}`},
		{cid2, "lodging", week + 4*hour, week + 72*hour, hotelMail, `{"kind":"lodging","name":"Hotel Example","address":"Rua Exemplo 1, 1100-100 Lisboa, Portugal"}`},
	} {
		res, err := st.DB.Exec(`INSERT INTO most_tracking (conversation_id, kind, start_ts, end_ts, created_ts, updated_ts) VALUES (?, ?, ?, ?, 0, 0)`,
			q.conv, q.kind, q.start, q.end)
		if err != nil {
			t.Fatal(err)
		}
		tid, _ := res.LastInsertId()
		if _, err = st.DB.Exec(`INSERT INTO most_tracking_source (tracking_id, item_native_id, ts, finding) VALUES (?, ?, ?, ?)`, tid, q.native, q.start, q.finding); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := people.NewEngine(st).Recompute(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := DeviceAdd(ctx, st, []DevicePhoto{
		{ID: "i1", URI: "content://media/external/images/media/1", Taken: day, HasGeo: true, Lat: 48.2101, Lon: 16.3702},
		{ID: "i2", URI: "content://media/external/images/media/2", Taken: week + 5*hour, HasGeo: true, Lat: 38.7223, Lon: -9.1393},
		// Vienna, but a month later: nobody.
		{ID: "i3", URI: "content://media/external/images/media/3", Taken: day + 30*24*hour, HasGeo: true, Lat: 48.2101, Lon: 16.3702},
	}, time.Now()); err != nil {
		t.Fatal(err)
	}
	person := func(native string) int64 {
		var id int64
		_ = st.DB.QueryRow(`SELECT pi.person_id FROM most_person_identity pi JOIN most_identity i ON i.id = pi.identity_id
			WHERE i.network = 'whatsapp' AND i.native_id = ?`, native).Scan(&id)
		return id
	}
	for _, c := range []struct{ who, uri, reason string }{
		{"bob", "content://media/external/images/media/1", "Bob may be in this photo · they shared their location in Vienna on 3 Aug"},
		{"carol", "content://media/external/images/media/1", "Carol may be in this photo · they were sharing their live location in Vienna on 3 Aug"},
		{"dan", "content://media/external/images/media/2", "Dan may be in this photo · you were on the same flight, in Lisbon on 10 Aug"},
		{"eve", "content://media/external/images/media/2", "Eve may be in this photo · you were at the same hotel, in Lisbon on 10 Aug"},
	} {
		list, err := Suggestions(ctx, st, person(c.who), 0, time.UTC)
		if err != nil || len(list) != 1 || list[0].Photo.URI != c.uri || list[0].Reason != c.reason {
			t.Errorf("%s: %+v %v", c.who, list, err)
		}
	}
	// The viewer asks per photo.
	for uri, want := range map[string]int{"content://media/external/images/media/1": 2, "content://media/external/images/media/2": 2,
		"content://media/external/images/media/3": 0} {
		if list, _ := SuggestionsFor(ctx, st, uri, time.UTC); len(list) != want {
			t.Errorf("%s: %+v", uri, list)
		}
	}
}
