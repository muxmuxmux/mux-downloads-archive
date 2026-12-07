package localmx

import (
	"context"
	"testing"
	"time"

	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"
)

// TestIncomingVoiceNoteIsStoredWithItsAudio: a bridge uploads a voice note through the ghost and
// sends m.audio with the MSC3245 voice flag, the way WhatsApp, Telegram, Signal, Messenger and
// Google Messages do. It is stored as an incoming message from that sender, with its blob.
func TestIncomingVoiceNoteIsStoredWithItsAudio(t *testing.T) {
	ctx := context.Background()
	c, _ := newTestConnector(t)
	key := networkid.PortalKey{ID: "4917012345678@s.whatsapp.net", Receiver: "491700"}
	alice := c.GhostIntent(networkid.UserID("4917012345678"))
	room, err := c.BotIntent().CreateRoom(ctx, &mautrix.ReqCreateRoom{
		BeeperLocalRoomID:    c.GenerateDeterministicRoomID(key),
		IsDirect:             true,
		BeeperInitialMembers: []id.UserID{OwnerMXID, alice.GetMXID()},
	})
	if err != nil {
		t.Fatal(err)
	}
	for i, tc := range []struct{ name, mime string }{{"ogg", "audio/ogg"}, {"mp4", "audio/mp4"}} {
		uri, _, err := alice.UploadMedia(ctx, room, []byte("fake voice "+tc.name), "Voice message."+tc.name, tc.mime)
		if err != nil {
			t.Fatalf("%s: upload: %v", tc.name, err)
		}
		content := &event.MessageEventContent{MsgType: event.MsgAudio, Body: "Voice message." + tc.name, URL: uri,
			MSC3245Voice: &event.MSC3245Voice{}, MSC1767Audio: &event.MSC1767Audio{Duration: 7000},
			Info: &event.FileInfo{MimeType: tc.mime, Size: 12}}
		if _, err = alice.SendMessage(ctx, room, event.EventMessage, &event.Content{Parsed: content}, &bridgev2.MatrixSendExtra{
			Timestamp: time.Now(), MessageMeta: &database.Message{ID: networkid.MessageID("v" + tc.name)},
		}); err != nil {
			t.Fatalf("%s: send: %v", tc.name, err)
		}
		convID, _, _ := c.Store.ConversationIDByNativeID(ctx, string(room))
		items, _ := c.Store.ListItems(ctx, convID, 0, 10)
		if len(items) != i+1 {
			t.Fatalf("%s: items = %d", tc.name, len(items))
		}
		it := items[len(items)-1]
		if it.FromMe || it.SenderIdentityID == nil || it.BlobRef == "" || it.Summary != "Voice message" {
			t.Fatalf("%s: stored %+v", tc.name, it)
		}
		if _, err = c.Blobs.PathFor(uri); err != nil {
			t.Fatalf("%s: blob not on disk: %v", tc.name, err)
		}
	}
}
