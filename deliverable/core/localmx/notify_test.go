package localmx

import (
	"context"
	"strings"
	"testing"
	"time"

	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/bridgev2/simplevent"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"
)

// Notification policy (chat-networks.md "Notifications"): an incoming message notifies when it is
// unread, newer than what the conversation had, and younger than notifyWindow, whatever the path.

// FetchMessages answers the creation backfill of "market…" portals with the message that created
// them, the way Messenger bundles a new thread's first messages.
func (c *fakeClient) FetchMessages(_ context.Context, p bridgev2.FetchMessagesParams) (*bridgev2.FetchMessagesResponse, error) {
	if !strings.HasPrefix(string(p.Portal.ID), "market") || !p.Forward {
		return &bridgev2.FetchMessagesResponse{}, nil
	}
	return &bridgev2.FetchMessagesResponse{Forward: true, Messages: []*bridgev2.BackfillMessage{{
		ConvertedMessage: &bridgev2.ConvertedMessage{Parts: []*bridgev2.ConvertedMessagePart{offerPart()}},
		Sender:           bridgev2.EventSender{Sender: "saber"},
		ID:               "offer1",
		Timestamp:        time.Now().Add(-2 * time.Minute),
	}}}, nil
}

// offerPart is a Marketplace offer as mautrix-meta bridges an XMA card with a listing photo: an
// image whose body is the card's link, with the text only in the card fields.
func offerPart() *bridgev2.ConvertedMessagePart {
	return &bridgev2.ConvertedMessagePart{
		Type: event.EventMessage,
		Content: &event.MessageEventContent{MsgType: event.MsgImage, Body: "https://www.facebook.com/marketplace/item/1/",
			FileName: "image.jpg", URL: id.ContentURIString("mxc://most.local/" + strings.Repeat("a", 64)), Info: &event.FileInfo{MimeType: "image/jpeg"}},
		Extra: map[string]any{
			"com.beeper.meta.full_post_title":   "Saber offered you CA$250",
			"com.beeper.meta.caption_body_text": "Road bike, 54 cm",
			"external_url":                      "https://www.facebook.com/marketplace/item/1/",
		},
	}
}

func (fb *fakeBridge) addedItem(t *testing.T, nativeID string) (bool, string) {
	t.Helper()
	var notified bool
	var summary string
	waitFor(t, "item "+nativeID, func() bool {
		fb.sink.mu.Lock()
		defer fb.sink.mu.Unlock()
		for i, it := range fb.sink.added {
			if it.NativeID == nativeID {
				notified, summary = fb.sink.notified[i], it.Summary
				return true
			}
		}
		return false
	})
	return notified, summary
}

// TestNewChatFromBackfillNotifies replays the Marketplace case: a new thread whose first message,
// an offer card, reaches most only through bridgev2's creation backfill (not forward, no
// SendNotification), while the live copy is dropped as a duplicate.
func TestNewChatFromBackfillNotifies(t *testing.T) {
	fb := startFakeBridge(t)
	key := networkid.PortalKey{ID: "market1", Receiver: fb.login.ID}
	room := RoomIDFor("fake", key)
	fb.br.QueueRemoteEvent(fb.login, &simplevent.Message[string]{
		EventMeta: simplevent.EventMeta{Type: bridgev2.RemoteEventMessage, PortalKey: key, CreatePortal: true,
			Sender: bridgev2.EventSender{Sender: "saber"}, Timestamp: time.Now().Add(-2 * time.Minute)},
		ID: "offer1",
		ConvertMessageFunc: func(context.Context, *bridgev2.Portal, bridgev2.MatrixAPI, string) (*bridgev2.ConvertedMessage, error) {
			return &bridgev2.ConvertedMessage{Parts: []*bridgev2.ConvertedMessagePart{offerPart()}}, nil
		},
	})
	notified, summary := fb.addedItem(t, string(DeterministicEventID(room, key, "offer1", "")))
	if !notified {
		t.Fatal("the first message of a new chat did not notify")
	}
	if summary != "Saber offered you CA$250\nRoad bike, 54 cm" {
		t.Fatalf("offer summary = %q", summary)
	}
	convID, _, _ := fb.st.ConversationIDByNativeID(context.Background(), string(room))
	if conv, _ := fb.st.GetConversation(context.Background(), convID); conv == nil || conv.UnreadCount != 1 {
		t.Fatalf("offer did not count as unread: %+v", conv)
	}
}

func TestBatchNotificationPolicy(t *testing.T) {
	ctx := context.Background()
	fb := startFakeBridge(t)
	room := fb.dm(t, "msg1", "hello")
	alice := fb.mx.FormatGhostMXID("alice")
	batch := func(req *mautrix.ReqBeeperBatchSend) {
		t.Helper()
		if _, err := fb.mx.BatchSend(ctx, room, req, nil); err != nil {
			t.Fatal(err)
		}
	}
	msg := func(eid string, age time.Duration, sender id.UserID, content *event.MessageEventContent) *event.Event {
		return &event.Event{ID: id.EventID(eid), Sender: sender, Type: event.EventMessage,
			Timestamp: time.Now().Add(-age).UnixMilli(), Content: event.Content{Parsed: content}}
	}
	text := func(s string) *event.MessageEventContent {
		return &event.MessageEventContent{MsgType: event.MsgText, Body: s}
	}

	// Catch-up after a reconnect: a non-forward batch notifies for new messages, not for old history.
	batch(&mautrix.ReqBeeperBatchSend{ForwardIfNoMessages: true, Events: []*event.Event{
		msg("$old", 3*time.Hour, alice, text("from this morning")),
		msg("$new", -time.Second, alice, text("still available?")),
		msg("$notice", -2*time.Second, alice, &event.MessageEventContent{MsgType: event.MsgNotice, Body: "Saber marked the listing as sold"}),
		msg("$mine", -3*time.Second, OwnerMXID, text("yes")),
	}})
	cases := map[string]bool{"$old": false, "$new": true, "$notice": true, "$mine": false}
	for eid, want := range cases {
		if got, _ := fb.addedItem(t, eid); got != want {
			t.Errorf("%s notified = %v, want %v", eid, got, want)
		}
	}
	if _, summary := fb.addedItem(t, "$notice"); summary != "Saber marked the listing as sold" {
		t.Errorf("notice summary = %q", summary)
	}

	// History paged in before the chat's oldest message never notifies, however recent.
	batch(&mautrix.ReqBeeperBatchSend{Events: []*event.Event{msg("$older", 4*time.Hour, alice, text("earlier"))}})
	if got, _ := fb.addedItem(t, "$older"); got {
		t.Error("backward history notified")
	}
	// A batch the network marks read never notifies.
	batch(&mautrix.ReqBeeperBatchSend{Forward: true, SendNotification: true, MarkReadBy: OwnerMXID,
		Events: []*event.Event{msg("$read", 0, alice, text("read elsewhere"))}})
	if got, _ := fb.addedItem(t, "$read"); got {
		t.Error("a message read on another device notified")
	}
}

// TestDeletedChatComesBack: a chat the network removed (bridgev2 DeleteRoom) is archived; its next
// message brings it back and notifies.
func TestDeletedChatComesBack(t *testing.T) {
	ctx := context.Background()
	fb := startFakeBridge(t)
	room := fb.message(t, "group9", "g1", "hello")
	if err := fb.mx.BotIntent().DeleteRoom(ctx, room, false); err != nil {
		t.Fatal(err)
	}
	convID, _, _ := fb.st.ConversationIDByNativeID(ctx, string(room))
	if conv, _ := fb.st.GetConversation(ctx, convID); !conv.Archived {
		t.Fatal("DeleteRoom did not archive")
	}
	fb.message(t, "group9", "g2", "are you there?")
	key := networkid.PortalKey{ID: "group9", Receiver: fb.login.ID}
	if notified, _ := fb.addedItem(t, string(DeterministicEventID(room, key, "g2", ""))); !notified {
		t.Fatal("message in a re-created chat did not notify")
	}
	if conv, _ := fb.st.GetConversation(ctx, convID); conv.Archived {
		t.Fatal("re-created chat stayed archived")
	}
}

func TestCardText(t *testing.T) {
	m, ok := MapEvent("m.room.message", []byte(`{"msgtype":"m.notice","body":"Failed to transfer attachment","com.beeper.meta.full_post_title":"Your item shipped"}`), "")
	if !ok || m.Summary != "Your item shipped" {
		t.Fatalf("card summary = %q", m.Summary)
	}
	if CardText("", "") != "" || CardText("A", "A") != "A" {
		t.Fatal("CardText")
	}
}
