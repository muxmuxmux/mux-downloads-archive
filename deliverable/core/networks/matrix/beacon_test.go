//go:build goolm

package matrix

import (
	"context"
	"sync"
	"testing"
	"time"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/event"

	"most/core/localmx"
	"most/core/store"
)

const liveRoom = "!live:" + fakeServer

func TestParseGeo(t *testing.T) {
	if lat, lng, ok := parseGeo("geo:48.144,17.1078;u=12"); !ok || lat != 48.144 || lng != 17.1078 {
		t.Fatalf("%v %v %v", lat, lng, ok)
	}
	for _, bad := range []string{"", "geo:", "geo:91,0", "48.1,17.1"} {
		if _, _, ok := parseGeo(bad); ok {
			t.Errorf("%q parsed", bad)
		}
	}
	b := beaconContent{LocUnstable: &locationContent{URI: "geo:1,2"}, LocStable: &locationContent{URI: "geo:3,4"}, TSUnstable: 5}
	if b.uri() != "geo:3,4" || b.ts(9) != 5 {
		t.Fatalf("stable names first: %q %d", b.uri(), b.ts(9))
	}
}

// Alice's MSC3489 live location becomes one live location message in her chat, its later beacons
// and its stop reach the core as live updates; the user's own share sends a beacon_info, beacons
// and the stop; a plain location goes out as m.location. Fictional points only.
func TestBeacons(t *testing.T) {
	ctx := context.Background()
	e := startEnv(t)
	f := e.fake
	f.addRoom(liveRoom, []string{me, alice},
		map[string]any{"type": "m.room.name", "state_key": "", "sender": alice, "content": map[string]any{"name": "Walk"}})
	f.addToken(me, "OTHER", password)
	var mu sync.Mutex
	var updates []LiveUpdate
	e.mc.OnLive = func(u LiveUpdate) { mu.Lock(); updates = append(updates, u); mu.Unlock() }
	got := func() []LiveUpdate { mu.Lock(); defer mu.Unlock(); return append([]LiveUpdate(nil), updates...) }

	if done, err := passwordLogin(t, e, "me", password); err != nil || done.Type != bridgev2.LoginStepTypeComplete {
		t.Fatalf("login: %+v %v", done, err)
	}
	conv := e.conversation(t, liveRoom, "Walk")
	a := newPeer(t, f, alice, "ALICEDEV")

	start := time.Now().UnixMilli()
	info, err := a.cli.SendStateEvent(ctx, liveRoom, event.Type{Type: beaconInfoUnstable, Class: event.StateEventType}, alice,
		map[string]any{"description": "Alice", "live": true, "timeout": 3_600_000, "org.matrix.msc3488.ts": start,
			"org.matrix.msc3488.asset": map[string]any{"type": "m.self"}})
	if err != nil {
		t.Fatal(err)
	}
	beaconAt := func(lat, lng string) {
		t.Helper()
		if _, err := a.cli.SendMessageEvent(ctx, liveRoom, event.Type{Type: beaconUnstable, Class: event.MessageEventType}, map[string]any{
			"m.relates_to":                map[string]any{"rel_type": "m.reference", "event_id": info.EventID},
			"org.matrix.msc3488.location": map[string]any{"uri": "geo:" + lat + "," + lng + ";u=10"},
			"org.matrix.msc3488.ts":       time.Now().UnixMilli(),
		}); err != nil {
			t.Fatal(err)
		}
	}
	beaconAt("48.144", "17.1078")
	it := e.item(t, conv.ID, "the live location", func(it *store.Item) bool { return it.Live != nil })
	if it.Summary != localmx.LiveSummary || it.FromMe || !it.Live.Follows || it.Live.Lat != 48.144 || it.Live.UntilTS != start+3_600_000 {
		t.Fatalf("live item = %+v %+v", it, it.Live)
	}
	beaconAt("48.145", "17.109")
	waitFor(t, "the second position", func() bool {
		u := got()
		return len(u) >= 2 && u[len(u)-1].Lat == 48.145 && u[len(u)-1].MessageID == networkid.MessageID(info.EventID)
	})
	if _, err = a.cli.SendStateEvent(ctx, liveRoom, event.Type{Type: beaconInfoUnstable, Class: event.StateEventType}, alice,
		map[string]any{"live": false, "timeout": 3_600_000, "org.matrix.msc3488.ts": start}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the stop", func() bool { u := got(); return len(u) > 0 && u[len(u)-1].Stopped })
	if items, _ := e.st.ListItems(ctx, conv.ID, 0, 50); countLive(items) != 1 {
		t.Fatalf("one share made %d live messages", countLive(items))
	}

	// The user's own share.
	ul := e.br.GetCachedUserLoginByID(LoginID(me))
	c := ul.Client.(*MatrixClient)
	key := networkid.PortalKey{ID: liveRoom, Receiver: LoginID(me)}
	msg, err := c.StartLive(ctx, key, 48.15, 17.11, 15*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if err = c.UpdateLive(ctx, key, msg, 48.151, 17.111); err != nil {
		t.Fatal(err)
	}
	if err = c.StopLive(ctx, key, msg); err != nil {
		t.Fatal(err)
	}
	var infos []map[string]any
	for _, evt := range f.sentOfType(beaconInfoUnstable) {
		if evt["sender"] == me {
			infos = append(infos, evt)
		}
	}
	if len(infos) != 2 || infos[0]["state_key"] != me || infos[0]["content"].(map[string]any)["live"] != true ||
		infos[1]["content"].(map[string]any)["live"] != false || infos[0]["event_id"] != string(msg) {
		t.Fatalf("own beacon_info events = %+v", infos)
	}
	var own int
	for _, evt := range f.sentOfType(beaconUnstable) {
		if evt["sender"] == me {
			own++
			rel := evt["content"].(map[string]any)["m.relates_to"].(map[string]any)
			if rel["event_id"] != string(msg) || rel["rel_type"] != "m.reference" {
				t.Fatalf("own beacon = %+v", evt)
			}
		}
	}
	if own != 2 {
		t.Fatalf("own beacons = %d", own)
	}
	e.item(t, conv.ID, "the user's own live location", func(it *store.Item) bool { return it.Live != nil && it.FromMe })

	// A plain location goes out as m.location with its geo URI.
	portal, err := e.br.GetExistingPortalByKey(ctx, key)
	if err != nil || portal == nil {
		t.Fatal("no portal", err)
	}
	res := e.br.QueueMatrixEvent(ctx, &event.Event{
		ID: localmx.RandomEventID(), RoomID: portal.MXID, Sender: localmx.OwnerMXID, Type: event.EventMessage, Timestamp: time.Now().UnixMilli(),
		Content: event.Content{Parsed: &event.MessageEventContent{MsgType: event.MsgLocation, Body: "Here", GeoURI: "geo:48.144000,17.107800"}},
	})
	if res.Error != nil {
		t.Fatal(res.Error)
	}
	waitFor(t, "the location sent", func() bool {
		for _, evt := range f.sentOfType("m.room.message") {
			if c, _ := evt["content"].(map[string]any); c["msgtype"] == "m.location" && c["geo_uri"] == "geo:48.144000,17.107800" {
				return true
			}
		}
		return false
	})
}

func countLive(items []*store.Item) int {
	n := 0
	for _, it := range items {
		if it.Live != nil && !it.FromMe {
			n++
		}
	}
	return n
}
