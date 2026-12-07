package store

import (
	"context"
	"encoding/json"
	"testing"
)

// Fictional points only (AGENTS.md): Bratislava's centre and a few streets away.

func TestLiveOfConnectorStarts(t *testing.T) {
	cases := []struct {
		name, payload string
		live, follows bool
	}{
		{"telegram", `{"msgtype":"m.location","body":"Live Location (see your Telegram client for live updates): 48.1440° N, 17.1078° E","geo_uri":"geo:48.144,17.1078","org.matrix.msc3488.location":{"uri":"geo:48.144,17.1078","description":"Live Location (see your Telegram client for live updates)"}}`, true, true},
		{"telegram static", `{"msgtype":"m.location","body":"Location: 48.1440° N","geo_uri":"geo:48.144,17.1078","org.matrix.msc3488.location":{"uri":"geo:48.144,17.1078","description":"Location"}}`, false, false},
		{"whatsapp", `{"msgtype":"m.location","body":"Live location: 48.14400, 17.10780\nhttps://maps.google.com/?q=48.14400,17.10780\n\nLive updates are only visible in the WhatsApp app.","geo_uri":"geo:48.14400,17.10780"}`, true, false},
		{"meta e2ee", `{"msgtype":"m.location","body":"Live location sharing started\n\nYou can see the location in the Messenger app","geo_uri":"geo:48.144000,17.107800"}`, true, false},
		{"most", `{"msgtype":"m.location","body":"Live location","geo_uri":"geo:48.144,17.1078","io.most.live":{"until_ts":5000}}`, true, true},
		{"plain", `{"msgtype":"m.location","body":"Hlavné námestie","geo_uri":"geo:48.144,17.1078"}`, false, false},
		{"no point", `{"msgtype":"m.notice","body":"Started sharing live location\n\nUse the WhatsApp app to see the location."}`, false, false},
	}
	for _, c := range cases {
		l := LiveOf([]byte(c.payload), 1000)
		if (l != nil) != c.live {
			t.Errorf("%s: live = %v, want %v", c.name, l != nil, c.live)
			continue
		}
		if l != nil && (l.Follows != c.follows || l.Lat != 48.144 || l.Lng != 17.1078 || l.UpdatedTS != 1000) {
			t.Errorf("%s: %+v", c.name, l)
		}
	}
}

func TestParseGeoURI(t *testing.T) {
	if lat, lng, ok := ParseGeoURI("geo:48.1,-17.2;u=35"); !ok || lat != 48.1 || lng != -17.2 {
		t.Fatalf("got %v %v %v", lat, lng, ok)
	}
	for _, bad := range []string{"", "48.1,17.2", "geo:91,0", "geo:x,y", "geo:48.1"} {
		if _, _, ok := ParseGeoURI(bad); ok {
			t.Errorf("%q parsed", bad)
		}
	}
}

// A live location's updates replace one row: the listing shows the newest point, a stop keeps the
// last point, and a plain location takes no update.
func TestSetLiveLocation(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	_ = s.UpsertAccount(ctx, &Account{ID: "telegram:1", Kind: "chat", Network: "telegram"})
	conv, _, _ := s.EnsureConversation(ctx, "!dm:most.local", "telegram:1", "dm")
	insert := func(nativeID, payload string, ts int64) {
		t.Helper()
		if _, err := s.InsertItem(ctx, &Item{AccountID: "telegram:1", ConversationID: conv, Kind: "message", NativeID: nativeID,
			EventType: "m.room.message", TS: ts, Summary: "Location", Payload: json.RawMessage(payload)}, true); err != nil {
			t.Fatal(err)
		}
	}
	insert("$live", `{"msgtype":"m.location","body":"Live Location","geo_uri":"geo:48.144,17.1078","org.matrix.msc3488.location":{"description":"Live Location (see your Telegram client for live updates)"}}`, 1000)
	insert("$plain", `{"msgtype":"m.location","body":"Location","geo_uri":"geo:48.144,17.1078"}`, 1100)

	if _, err := s.SetLiveLocation(ctx, "$plain", LiveLocation{Lat: 48.15, Lng: 17.11, UpdatedTS: 2000}); err != ErrNotLive {
		t.Fatalf("a plain location took an update: %v", err)
	}
	if _, err := s.SetLiveLocation(ctx, "$live", LiveLocation{Lat: 48.145, Lng: 17.109, UpdatedTS: 2000, UntilTS: 1000 + 900_000}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetLiveLocation(ctx, "$live", LiveLocation{Lat: 48.146, Lng: 17.110, UpdatedTS: 3000}); err != nil {
		t.Fatal(err)
	}
	// An older position arriving late does not move it back.
	if _, err := s.SetLiveLocation(ctx, "$live", LiveLocation{Lat: 1, Lng: 1, UpdatedTS: 2500}); err != nil {
		t.Fatal(err)
	}
	live := func() *LiveLocation {
		t.Helper()
		items, err := s.ListItems(ctx, conv, 0, 10)
		if err != nil {
			t.Fatal(err)
		}
		for _, it := range items {
			if it.NativeID == "$plain" && it.Live != nil {
				t.Fatal("a plain location shows as live")
			}
			if it.NativeID == "$live" {
				return it.Live
			}
		}
		t.Fatal("the live location is not listed")
		return nil
	}
	l := live()
	if l == nil || l.Lat != 48.146 || l.Lng != 17.110 || l.UpdatedTS != 3000 || l.UntilTS != 901_000 || l.Stopped || !l.Follows {
		t.Fatalf("after updates: %+v", l)
	}
	if _, err := s.SetLiveLocation(ctx, "$live", LiveLocation{UpdatedTS: 4000, Stopped: true}); err != nil {
		t.Fatal(err)
	}
	if l = live(); !l.Stopped || l.Lat != 48.146 || l.UpdatedTS != 4000 {
		t.Fatalf("after stop: %+v", l)
	}
	var n int
	if err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM most_item WHERE relation_type = 'live'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("live rows: %d, %v", n, err)
	}
	if c, _ := s.GetConversation(ctx, conv); c.UnreadCount != 2 {
		t.Fatalf("updates changed the unread count: %d", c.UnreadCount)
	}
}
