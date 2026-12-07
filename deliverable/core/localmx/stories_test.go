package localmx

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"os"
	"testing"
	"time"

	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"most/core/store"
)

func TestWhatsAppStatusPhotoResolvesInLocalMediaStore(t *testing.T) {
	ctx := context.Background()
	c, _ := newTestConnector(t)
	account := AccountID("whatsapp", "fixture")
	if err := c.Store.UpsertAccount(ctx, &store.Account{ID: account, Network: "whatsapp", Kind: "chat"}); err != nil {
		t.Fatal(err)
	}
	room := RoomIDFor("whatsapp", networkid.PortalKey{ID: "status@broadcast", Receiver: "fixture"})
	if _, err := c.BotIntent().CreateRoom(ctx, &mautrix.ReqCreateRoom{BeeperLocalRoomID: room}); err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	img.SetRGBA(0, 0, color.RGBA{G: 255, A: 255})
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, img); err != nil {
		t.Fatal(err)
	}
	author := c.GhostIntent("alice")
	uri, _, err := author.UploadMedia(ctx, room, encoded.Bytes(), "story.png", "image/png")
	if err != nil {
		t.Fatal(err)
	}
	response, err := author.SendMessage(ctx, room, event.EventMessage, &event.Content{Parsed: &event.MessageEventContent{
		MsgType: event.MsgImage, Body: "In the garden", FileName: "story.png", URL: uri,
	}}, &bridgev2.MatrixSendExtra{Timestamp: time.Now(), MessageMeta: &database.Message{ID: "post-photo"}})
	if err != nil {
		t.Fatal(err)
	}
	post, err := c.Store.ItemByNativeID(ctx, string(response.EventID))
	if err != nil || post == nil || post.Kind != store.KindStory || post.BlobRef == "" || c.Blobs.URI(post.BlobRef) != uri {
		t.Fatalf("status did not retain the exact local media reference: %v", err)
	}
	path, err := c.Blobs.PathFor(c.Blobs.URI(post.BlobRef))
	if err != nil {
		t.Fatal(err)
	}
	media, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(media, encoded.Bytes()) {
		t.Fatalf("viewer media did not resolve to the received bytes: %v", err)
	}
}

func TestWhatsAppStatusFeedIsNotAChat(t *testing.T) {
	ctx := context.Background()
	c, sink := newTestConnector(t)
	accountID := AccountID("whatsapp", "fixture")
	if err := c.Store.UpsertAccount(ctx, &store.Account{ID: accountID, Network: "whatsapp", Kind: "chat"}); err != nil {
		t.Fatal(err)
	}
	key := networkid.PortalKey{ID: "status@broadcast", Receiver: "fixture"}
	room := RoomIDFor("whatsapp", key)
	if _, err := c.BotIntent().CreateRoom(ctx, &mautrix.ReqCreateRoom{BeeperLocalRoomID: room, Name: "Status Broadcast"}); err != nil {
		t.Fatal(err)
	}
	author := c.GhostIntent("alice")
	changes := 0
	c.StoriesChanged = func() { changes++ }
	extra := &bridgev2.MatrixSendExtra{Timestamp: time.Now(), MessageMeta: &database.Message{ID: "post-1"}}
	post := &event.Content{Parsed: &event.MessageEventContent{MsgType: event.MsgText, Body: "Fictional sunset"}}
	first, err := author.SendMessage(ctx, room, event.EventMessage, post, extra)
	if err != nil {
		t.Fatal(err)
	}
	dupe, err := author.SendMessage(ctx, room, event.EventMessage, post, extra)
	if err != nil || first.EventID != dupe.EventID || changes != 1 {
		t.Fatalf("duplicate delivery was not folded: %v", err)
	}
	if _, err = c.BatchSend(ctx, room, &mautrix.ReqBeeperBatchSend{Forward: true, Events: []*event.Event{
		{ID: "$batch", Sender: author.GetMXID(), Type: event.EventMessage, Content: *post},
		{ID: "$notice", Sender: c.BotIntent().GetMXID(), Type: event.EventMessage,
			Content: event.Content{Parsed: &event.MessageEventContent{MsgType: event.MsgNotice, Body: "Fixture notice"}}},
	}}, nil); err != nil {
		t.Fatal(err)
	}
	if changes != 2 || len(sink.added) != 0 || sink.changed != 0 {
		t.Fatal("a status or bot notice entered live chat events")
	}
	convID, _, err := c.Store.ConversationIDByNativeID(ctx, string(room))
	if err != nil {
		t.Fatal(err)
	}
	conv, err := c.Store.GetConversation(ctx, convID)
	if err != nil || conv.Kind != store.KindStoryFeed || conv.UnreadCount != 0 || conv.LastActivityTS != 0 {
		t.Fatalf("status counted as ordinary chat activity: %v", err)
	}
	it, err := c.Store.ItemByNativeID(ctx, string(first.EventID))
	if err != nil || it.Kind != store.KindStory || it.SenderIdentityID == nil {
		t.Fatalf("status was not saved with the original bridge event and author: %v", err)
	}
	if channels, err := c.Store.ListThreads(ctx, store.HubFilter{}); err != nil || len(channels) != 0 {
		t.Fatalf("private story feed appeared in Hub: %v", err)
	}
	if hits, err := c.Store.Search(ctx, "sunset", 10); err != nil || len(hits) != 0 {
		t.Fatalf("private story caption appeared in search: %v", err)
	}
	if items, err := c.Store.ListItems(ctx, convID, 0, 10); err != nil || len(items) != 0 {
		t.Fatalf("private story appeared through a stale chat route: %v", err)
	}
	redact := &event.Content{Parsed: &event.RedactionEventContent{Redacts: first.EventID}}
	if _, err := author.SendMessage(ctx, room, event.EventRedaction, redact, extra); err != nil || changes != 3 || sink.changed != 0 {
		t.Fatalf("story deletion leaked or failed to refresh: %v", err)
	}

	// A similar portal on another connector and an ordinary WhatsApp broadcast stay chats.
	other := New("instagram", "instagram", c.Store, c.Blobs, nil, c.Log)
	if other.isStoryRoom(RoomIDFor("instagram", key)) || c.isStoryRoom(RoomIDFor("whatsapp", networkid.PortalKey{ID: "another@broadcast", Receiver: "fixture"})) {
		t.Fatal("a similarly named portal was reclassified as a story")
	}
	real := RoomIDFor("whatsapp", networkid.PortalKey{ID: "another@broadcast", Receiver: "fixture"})
	if _, err := author.SendMessage(ctx, real, event.EventMessage, post, nil); err != nil ||
		len(sink.added) != 1 || !sink.notified[0] {
		t.Fatalf("ordinary broadcasts stopped being chats: %v", err)
	}
	if c.isStoryRoom(id.RoomID("!status@broadcast:most.local")) {
		t.Fatal("a non-canonical Matrix room was accepted")
	}
}
