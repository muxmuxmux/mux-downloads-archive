package api

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"

	"most/core/localmx"
	"most/core/networks"
	"most/core/people"
	"most/core/store"
)

// A followed live location from Alice shows on the Map while it moves, once per person, and
// leaves it when stopped; a start-only one (WhatsApp) and the user's own never show. Fictional
// people and points only.
func TestLiveOnMap(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := context.Background()
	s := c.Store
	_ = s.UpsertAccount(ctx, &store.Account{ID: "telegram:1", Kind: "chat", Network: "telegram"})
	conv, _, _ := s.EnsureConversation(ctx, "!alice:most.local", "telegram:1", "dm")
	alice, _, err := s.EnsureIdentity(ctx, "telegram", "101", "@telegram_101:most.local")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = people.Resolve(ctx, s, alice); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	insert := func(native, payload string, fromMe bool) {
		t.Helper()
		if _, err := s.InsertItem(ctx, &store.Item{AccountID: "telegram:1", ConversationID: conv, Kind: "message", NativeID: native,
			EventType: "m.room.message", SenderIdentityID: &alice, FromMe: fromMe, TS: now.Add(-10 * time.Minute).UnixMilli(),
			Summary: "Live location", Payload: json.RawMessage(payload)}, false); err != nil {
			t.Fatal(err)
		}
	}
	tg := `{"msgtype":"m.location","body":"Live Location","geo_uri":"geo:48.144,17.1078","org.matrix.msc3488.location":{"description":"Live Location (see your Telegram client for live updates)"}}`
	insert("$a1", tg, false)
	insert("$a0", tg, false)
	insert("$mine", tg, true)
	insert("$wa", `{"msgtype":"m.location","body":"Live location\n\nLive updates are only visible in the WhatsApp app.","geo_uri":"geo:48.1,17.1"}`, false)
	until := now.Add(time.Hour).UnixMilli()
	for _, n := range []string{"$a1", "$a0", "$mine"} {
		if _, err := s.SetLiveLocation(ctx, n, store.LiveLocation{Lat: 48.145, Lng: 17.109, UpdatedTS: now.Add(-time.Minute).UnixMilli(), UntilTS: until}); err != nil {
			t.Fatal(err)
		}
	}
	var got []LivePosition
	if err = json.Unmarshal(call(t, c, "live.map", map[string]any{}), &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Lat != 48.145 || got[0].UntilTS != until || got[0].ConversationID != conv || got[0].PersonID == 0 {
		t.Fatalf("on the map: %+v", got)
	}
	for _, n := range []string{"$a1", "$a0"} {
		if _, err := s.SetLiveLocation(ctx, n, store.LiveLocation{UpdatedTS: now.UnixMilli(), Stopped: true}); err != nil {
			t.Fatal(err)
		}
	}
	got = nil
	_ = json.Unmarshal(call(t, c, "live.map", map[string]any{}), &got)
	if len(got) != 0 {
		t.Fatalf("a stopped live location stays on the map: %+v", got)
	}
	// An update that names no message (WhatsApp) moves the sender's newest start-only live
	// location, which most then follows.
	_ = s.UpsertAccount(ctx, &store.Account{ID: localmx.AccountID("whatsapp", "1"), Kind: "chat", Network: "whatsapp"})
	waConv, _, _ := s.EnsureConversation(ctx, "!bob:most.local", localmx.AccountID("whatsapp", "1"), "dm")
	bob, _, err := s.EnsureIdentity(ctx, "whatsapp", "16135550102", string(localmx.GhostMXID("whatsapp", "16135550102")))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.InsertItem(ctx, &store.Item{AccountID: localmx.AccountID("whatsapp", "1"), ConversationID: waConv, Kind: "message",
		NativeID: "$bob", EventType: "m.room.message", SenderIdentityID: &bob, TS: now.Add(-5 * time.Minute).UnixMilli(),
		Payload: json.RawMessage(`{"msgtype":"m.location","body":"Live location\n\nLive updates are only visible in the WhatsApp app.","geo_uri":"geo:48.1,17.1"}`)}, false); err != nil {
		t.Fatal(err)
	}
	login := &bridgev2.UserLogin{UserLogin: &database.UserLogin{ID: "1"}}
	if !c.applyLiveEvent(networks.LiveEvent{Network: "whatsapp", Login: login, SenderIDs: []networkid.UserID{"90001", "16135550102"},
		Lat: 48.2, Lng: 17.2, Updated: now}) {
		t.Fatal("the update was not applied")
	}
	items, _ := s.ListItems(ctx, waConv, 0, 10)
	if len(items) != 1 || items[0].Live == nil || !items[0].Live.Follows || items[0].Live.Lat != 48.2 {
		t.Fatalf("WhatsApp live item = %+v", items)
	}
	// From someone with no live location here, it is dropped.
	if !c.applyLiveEvent(networks.LiveEvent{Network: "whatsapp", Login: login, SenderIDs: []networkid.UserID{"16135550199"}, Lat: 1, Lng: 1, Updated: now}) {
		t.Fatal("an update without a live location waits")
	}

	// After its end time it is off the map too.
	if liveActive(&store.LiveLocation{Follows: true, UntilTS: until}, time.UnixMilli(until)) {
		t.Fatal("active at its end time")
	}
}
