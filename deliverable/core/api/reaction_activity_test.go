package api

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"most/core/localmx"
	"most/core/store"
)

func TestReactionActivityFromWhatsApp(t *testing.T) {
	c, events := newBareCore(t)
	conn := localmx.New("whatsapp", "whatsapp", c.Store, c.blobs, (*sink)(c), c.log)
	reactor := conn.GhostIntent("fixture-alice")
	if err := reactor.SetDisplayName(c.ctx, "Alice"); err != nil {
		t.Fatal(err)
	}
	room, err := conn.BotIntent().CreateRoom(c.ctx, &mautrix.ReqCreateRoom{
		BeeperLocalRoomID:    conn.GenerateDeterministicRoomID(networkid.PortalKey{ID: "fixture-dm", Receiver: "fixture"}),
		IsDirect:             true,
		BeeperInitialMembers: []id.UserID{localmx.OwnerMXID, reactor.GetMXID()},
	})
	if err != nil {
		t.Fatal(err)
	}
	convID, accountID, err := c.Store.ConversationIDByNativeID(c.ctx, string(room))
	if err != nil || convID == 0 {
		t.Fatalf("resolve fixture chat: %d, %v", convID, err)
	}
	if err = c.Store.UpsertAccount(c.ctx, &store.Account{ID: accountID, Kind: "chat", Network: "whatsapp"}); err != nil {
		t.Fatal(err)
	}
	owner, _, err := conn.NewUserIntent(c.ctx, localmx.OwnerMXID, "")
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now().Add(-time.Minute).Truncate(time.Millisecond)
	send := func(intent bridgev2.MatrixAPI, kind event.Type, content event.Content, stamp time.Time) id.EventID {
		t.Helper()
		res, err := intent.SendMessage(c.ctx, room, kind, &content, &bridgev2.MatrixSendExtra{Timestamp: stamp})
		if err != nil {
			t.Fatal(err)
		}
		return res.EventID
	}
	reaction := func(target id.EventID, key string) event.Content {
		return event.Content{Parsed: &event.ReactionEventContent{
			RelatesTo: event.RelatesTo{Type: event.RelAnnotation, EventID: target, Key: key},
		}}
	}
	photo := send(owner, event.EventMessage, event.Content{Parsed: &event.MessageEventContent{
		MsgType: event.MsgImage, Body: "Fictional private caption", URL: id.ContentURIString("mxc://most.local/fictional"),
	}}, at)
	thumbsUp := send(reactor, event.EventReaction, reaction(photo, "👍"), at.Add(time.Second))

	added := lastEvent(events(), "item.added")
	if added["notify"] != true || added["delivery"] != "loud" || added["category"] != noticeChat ||
		added["conversation_id"] != float64(convID) {
		t.Fatalf("reaction notification event: %+v", added)
	}
	item, _ := added["item"].(map[string]any)
	if item["summary"] != "liked your photo" || item["sender_name"] != "Alice" || item["relates_to"] != string(photo) ||
		item["kind"] != store.KindReactionActivity || item["blob_ref"] != nil || added["replies"] != nil {
		t.Fatalf("reaction notification content: %+v", item)
	}
	if b, _ := json.Marshal(added); strings.Contains(string(b), "Fictional private caption") || strings.Contains(string(b), "mxc://most.local/fictional") {
		t.Fatal("notification included target content")
	}

	var threads []store.Thread
	if err := json.Unmarshal(call(t, c, "hub.threads", map[string]any{}), &threads); err != nil {
		t.Fatal(err)
	}
	if len(threads) != 1 || threads[0].Kind != "person" || threads[0].Preview != "Alice liked your photo" ||
		threads[0].PreviewFromMe || threads[0].PreviewSender != "" || threads[0].UnreadCount != 1 {
		t.Fatalf("merged chat row: %+v", threads)
	}
	var items []store.Item
	if err := json.Unmarshal(call(t, c, "channel.items", map[string]any{"conversation_id": convID}), &items); err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].NativeID != string(photo) || len(items[0].Reactions) != 1 ||
		items[0].Reactions[0].Key != "👍" || items[0].Reactions[0].Count != 1 {
		t.Fatalf("reaction should be folded onto the original photo: %+v", items)
	}
	held, err := c.Store.HeldCounts(c.ctx, at.UnixMilli(), at.Add(10*time.Second).UnixMilli(), 0, 0)
	if err != nil || held[convID] != 1 {
		t.Fatalf("eligible for one held summary entry: %+v, %v", held, err)
	}

	checkRow := func(unread int, preview string) {
		t.Helper()
		var conv store.Conversation
		if err := json.Unmarshal(call(t, c, "conversation.get", map[string]any{"conversation_id": convID}), &conv); err != nil {
			t.Fatal(err)
		}
		if conv.UnreadCount != unread || !strings.HasPrefix(conv.Preview, preview) {
			t.Fatalf("source chat: %+v, want unread %d, preview %q", conv, unread, preview)
		}
	}
	checkRow(1, "Alice liked your photo")
	call(t, c, "channel.mark_read", map[string]any{"conversation_id": convID})
	checkRow(0, "Alice liked your photo")

	// A replay with another native ID, a historical batch and the owner's reaction leave the
	// unread state and alerts unchanged.
	send(reactor, event.EventReaction, reaction(photo, "👍"), at.Add(2*time.Second))
	if _, err = conn.BatchSend(c.ctx, room, &mautrix.ReqBeeperBatchSend{
		Forward: true,
		Events: []*event.Event{{Sender: reactor.GetMXID(), Timestamp: at.Add(3 * time.Second).UnixMilli(),
			Type: event.EventReaction, Content: reaction(photo, "👋")}},
	}, nil); err != nil {
		t.Fatal(err)
	}
	send(owner, event.EventReaction, reaction(photo, "😀"), at.Add(4*time.Second))
	checkRow(0, "Alice liked your photo")

	// The bridge redacts a replaced reaction and writes its replacement at the same timestamp.
	replacedAt := at.Add(5 * time.Second)
	send(reactor, event.EventRedaction, event.Content{Parsed: &event.RedactionEventContent{Redacts: thumbsUp}}, replacedAt)
	send(reactor, event.EventReaction, reaction(photo, "❤"), replacedAt)
	checkRow(0, "Photo")
	if last := lastEvent(events(), "item.added"); last["item"].(map[string]any)["native_id"] != item["native_id"] {
		t.Fatalf("non-activity reaction published a notification event: %+v", last)
	}
	incoming := send(reactor, event.EventMessage, event.Content{Parsed: &event.MessageEventContent{
		MsgType: event.MsgText, Body: "Fictional incoming message",
	}}, at.Add(6*time.Second))
	call(t, c, "channel.mark_read", map[string]any{"conversation_id": convID})
	send(reactor, event.EventReaction, reaction(incoming, "👍"), at.Add(7*time.Second))
	checkRow(0, "Fictional incoming message")

	if err = c.Store.SetConversationMuted(c.ctx, convID, true); err != nil {
		t.Fatal(err)
	}
	photo2 := send(owner, event.EventMessage, event.Content{Parsed: &event.MessageEventContent{
		MsgType: event.MsgImage, Body: "Fictional second photo",
	}}, at.Add(8*time.Second))
	send(reactor, event.EventReaction, reaction(photo2, "🔥"), time.Now().Add(-2*time.Hour))
	checkRow(0, "Photo")
	send(reactor, event.EventReaction, reaction(photo2, "🔥"), at.Add(9*time.Second))
	// A reaction already present through offline history also must not alert through a live replay.
	checkRow(0, "Photo")
	send(reactor, event.EventReaction, reaction(photo2, "🎉"), at.Add(10*time.Second))
	checkRow(1, "Alice reacted 🎉 to your photo")
	if last := lastEvent(events(), "item.added"); last["notify"] != false ||
		last["item"].(map[string]any)["kind"] != store.KindReactionActivity {
		t.Fatalf("muted reaction should be unread without alerting: %+v", last)
	}
}
