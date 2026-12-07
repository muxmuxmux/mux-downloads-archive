//go:build !no_whatsapp

package networks

import (
	"testing"
	"time"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

// A live location update on a broadcast JID other than status@broadcast is read, with the sender's
// IDs; the start in its chat, statuses and the user's own are left to the connector. Fictional
// numbers and points only.
func TestWhatsAppLiveUpdate(t *testing.T) {
	alice := types.NewJID("16135550101", types.DefaultUserServer)
	aliceLID := types.NewJID("90001", types.HiddenUserServer)
	msg := func(chat types.JID, fromMe bool, point bool) *events.Message {
		ll := &waE2E.LiveLocationMessage{SequenceNumber: proto.Int64(3)}
		if point {
			ll.DegreesLatitude, ll.DegreesLongitude = proto.Float64(48.145), proto.Float64(17.109)
		}
		return &events.Message{
			Info: types.MessageInfo{MessageSource: types.MessageSource{Chat: chat, Sender: aliceLID, SenderAlt: alice, IsFromMe: fromMe, IsGroup: true},
				Timestamp: time.Unix(1000, 0)},
			Message: &waE2E.Message{LiveLocationMessage: ll},
		}
	}
	broadcast := types.NewJID("location", types.BroadcastServer)
	e, ok := whatsAppLiveUpdate(msg(broadcast, false, true))
	if !ok || e.Lat != 48.145 || e.Lng != 17.109 || e.MessageID != "" || len(e.SenderIDs) != 2 || !e.Updated.Equal(time.Unix(1000, 0)) {
		t.Fatalf("update = %+v, %v", e, ok)
	}
	for name, m := range map[string]*events.Message{
		"start in its chat": msg(alice, false, true),
		"status":            msg(types.StatusBroadcastJID, false, true),
		"own":               msg(broadcast, true, true),
		"no point":          msg(broadcast, false, false),
		"text":              {Info: types.MessageInfo{MessageSource: types.MessageSource{Chat: broadcast, Sender: alice}}, Message: &waE2E.Message{Conversation: proto.String("hi")}},
	} {
		if _, ok := whatsAppLiveUpdate(m); ok {
			t.Errorf("%s read as a live update", name)
		}
	}
}
