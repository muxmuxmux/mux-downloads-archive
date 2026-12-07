//go:build !no_whatsapp

package localmx

import (
	"context"
	"strconv"
	"testing"
	"time"

	whatsapp "go.mau.fi/mautrix-whatsapp/pkg/connector"
	"go.mau.fi/mautrix-whatsapp/pkg/waid"
	"go.mau.fi/whatsmeow"
	waBinary "go.mau.fi/whatsmeow/binary"
	waStore "go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/event"

	"most/core/graph"
	"most/core/store"
)

func TestWhatsAppStatusDeliveredAfterReconnectKeepsProviderTimestamp(t *testing.T) {
	ctx := context.Background()
	c, sink := newTestConnector(t)
	account := AccountID("whatsapp", "fixture")
	if err := c.Store.UpsertAccount(ctx, &store.Account{ID: account, Network: "whatsapp", Kind: "chat"}); err != nil {
		t.Fatal(err)
	}
	own := types.NewJID("16135550100", types.DefaultUserServer)
	sender := types.NewJID("16135550101", types.DefaultUserServer)
	client := whatsmeow.NewClient(&waStore.Device{ID: &own}, nil)
	now := time.Unix(1_800_000_000, 0)
	posted := now.Add(-23 * time.Hour)
	// Queue-drained Status stanzas use the normal inbound parser. Decryption is represented
	// by the resulting event here. The bridge's timestamp wrapper is the one used on ingress.
	info, err := client.DangerousInternals().ParseMessageInfo(&waBinary.Node{Tag: "status", Attrs: waBinary.Attrs{
		"from": types.StatusBroadcastJID, "participant": sender, "id": "fixture-delayed-status", "t": strconv.FormatInt(posted.Unix(), 10),
	}})
	if err != nil {
		t.Fatal(err)
	}
	inbound := &events.Message{Info: *info}
	wrapped := whatsapp.MessageInfoWrapper{Info: inbound.Info}
	if inbound.Info.Chat != types.StatusBroadcastJID || inbound.Info.Sender != sender || inbound.Info.IsFromMe || !wrapped.GetTimestamp().Equal(posted) {
		t.Fatal("delayed Status lost its source or posting time at the linked-device ingress")
	}
	room := RoomIDFor("whatsapp", networkid.PortalKey{ID: waid.MakePortalID(inbound.Info.Chat), Receiver: "fixture"})
	if _, err := c.BotIntent().CreateRoom(ctx, &mautrix.ReqCreateRoom{BeeperLocalRoomID: room}); err != nil {
		t.Fatal(err)
	}
	author := c.GhostIntent(waid.MakeUserID(inbound.Info.Sender))
	content := &event.Content{Parsed: &event.MessageEventContent{MsgType: event.MsgText, Body: "Fictional reconnect Status"}}
	response, err := author.SendMessage(ctx, room, event.EventMessage, content, &bridgev2.MatrixSendExtra{
		Timestamp: wrapped.GetTimestamp(), MessageMeta: &database.Message{
			ID: waid.MakeMessageID(inbound.Info.Chat, inbound.Info.Sender, inbound.Info.ID),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	post, err := c.Store.ItemByNativeID(ctx, string(response.EventID))
	if err != nil || post == nil || post.Kind != store.KindStory || post.SenderIdentityID == nil ||
		post.TS != posted.UnixMilli() || len(sink.added) != 0 {
		t.Fatalf("delayed Status did not reach the private story feed with its original timestamp: %v", err)
	}
	person, err := c.Store.DB.ExecContext(ctx, "INSERT INTO most_person (display_name) VALUES ('Alice')")
	if err != nil {
		t.Fatal(err)
	}
	personID, err := person.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Store.DB.ExecContext(ctx, "INSERT INTO most_person_identity (person_id, identity_id, source) VALUES (?, ?, 'auto')",
		personID, *post.SenderIdentityID); err != nil {
		t.Fatal(err)
	}
	g, err := graph.New(t.TempDir(), c.Store.DB)
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	g.Now = func() time.Time { return now }
	active, err := g.PersonStories(ctx, personID)
	expiry := posted.Add(24 * time.Hour)
	if err != nil || len(active) != 1 || active[0].Expire != expiry.UnixMilli() {
		t.Fatalf("reconnect reset the provider expiry: %+v, %v", active, err)
	}
	now = expiry
	active, err = g.PersonStories(ctx, personID)
	if err != nil || len(active) != 0 {
		t.Fatalf("Status still visible at provider expiry: %+v, %v", active, err)
	}
}
