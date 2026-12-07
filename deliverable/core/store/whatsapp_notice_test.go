package store

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"testing"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

func whatsappNoticePayload(t *testing.T, msgType string, wire []byte) json.RawMessage {
	t.Helper()
	payload, err := json.Marshal(map[string]string{
		"msgtype": msgType,
		"body":    unknownWhatsAppNotice,
		"fi.mau.whatsapp.unsupported_message_data": base64.StdEncoding.EncodeToString(wire),
	})
	if err != nil {
		t.Fatal(err)
	}
	return payload
}

func whatsappExampleWire(t *testing.T, m *waE2E.Message) []byte {
	t.Helper()
	data, err := proto.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestWhatsAppMetadataNoticeNeedsExactEnvelope(t *testing.T) {
	contextOnly := whatsappExampleWire(t, &waE2E.Message{MessageContextInfo: &waE2E.MessageContextInfo{DeviceListMetadataVersion: proto.Int32(2)}})
	associated := whatsappExampleWire(t, &waE2E.Message{MessageContextInfo: &waE2E.MessageContextInfo{
		MessageAssociation: &waE2E.MessageAssociation{AssociationType: waE2E.MessageAssociation_MEDIA_ALBUM.Enum()},
	}})
	album := whatsappExampleWire(t, &waE2E.Message{AlbumMessage: &waE2E.AlbumMessage{ExpectedImageCount: proto.Uint32(2)}})
	other := protowire.AppendVarint(protowire.AppendTag(append([]byte(nil), contextOnly...), 150, protowire.VarintType), 1)
	for _, c := range []struct {
		name, msgType, account string
		wire                   []byte
		want                   bool
	}{
		{"context only", "m.notice", "whatsapp:fixture", contextOnly, true},
		{"album association", "m.notice", "whatsapp:fixture", associated, false},
		{"album container", "m.notice", "whatsapp:fixture", album, false},
		{"more wire fields", "m.notice", "whatsapp:fixture", other, false},
		{"malformed context", "m.notice", "whatsapp:fixture", contextOnly[:len(contextOnly)-1], false},
		{"missing evidence", "m.notice", "whatsapp:fixture", nil, false},
		{"regular text", "m.text", "whatsapp:fixture", contextOnly, false},
		{"different network", "m.notice", "signal:fixture", contextOnly, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			item := &Item{AccountID: c.account, Kind: "message", EventType: "m.room.message", Summary: unknownWhatsAppNotice,
				Payload: whatsappNoticePayload(t, c.msgType, c.wire)}
			if got := isWhatsAppMetadataNotice(item); got != c.want {
				t.Fatalf("metadata classification = %t, want %t", got, c.want)
			}
		})
	}
}

func TestWhatsAppUnavailableNoticeKeepsItsReactionsAndNeighborMedia(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	const acct = "whatsapp:fixture"
	if err := s.UpsertAccount(ctx, &Account{ID: acct, Kind: "chat", Network: "whatsapp"}); err != nil {
		t.Fatal(err)
	}
	room, _, err := s.EnsureConversation(ctx, "!fixture:most.local", acct, "group")
	if err != nil {
		t.Fatal(err)
	}
	put := func(it *Item) {
		t.Helper()
		it.ConversationID, it.AccountID, it.Kind = room, acct, "message"
		if inserted, err := s.InsertItem(ctx, it, false); !inserted || err != nil {
			t.Fatalf("insert fixture: %t, %v", inserted, err)
		}
	}
	wire := whatsappExampleWire(t, &waE2E.Message{MessageContextInfo: &waE2E.MessageContextInfo{}})
	payload := whatsappNoticePayload(t, "m.notice", wire)
	put(&Item{NativeID: "$metadata", FromMe: true, EventType: "m.room.message", TS: 100, Summary: unknownWhatsAppNotice, Payload: payload})
	for i, id := range []string{"$reactionOne", "$reactionTwo", "$reactionThree"} {
		put(&Item{NativeID: id, EventType: "m.reaction", TS: int64(200 + i), RelatesTo: "$metadata", RelationType: "reaction", Summary: "👍"})
	}
	for _, id := range []string{"$photoOne", "$photoTwo", "$photoThree"} {
		put(&Item{NativeID: id, FromMe: true, EventType: "m.room.message", TS: 300, Summary: "Photo", BlobRef: id,
			Payload: json.RawMessage(`{"msgtype":"m.image","body":"photo.jpg"}`)})
	}
	page, err := s.ChannelTimeline(ctx, room, TimelineQuery{})
	if err != nil || len(page) != 4 {
		t.Fatalf("timeline length = %d, error = %v", len(page), err)
	}
	notice := page[0]
	if notice.NativeID != "$metadata" || notice.TS != 100 || notice.Summary != "WhatsApp message unavailable" ||
		string(notice.Payload) != string(payload) || len(notice.Reactions) != 1 || notice.Reactions[0].Count != 3 {
		t.Fatalf("metadata-only notice changed identity, content or reactions: %+v", notice)
	}
	for _, photo := range page[1:] {
		if photo.Summary != "Photo" || photo.BlobRef != photo.NativeID || len(photo.Reactions) != 0 {
			t.Fatalf("neighbor photo changed: %+v", photo)
		}
	}
	stored, err := s.ItemByNativeID(ctx, "$metadata")
	if err != nil || stored == nil || stored.Summary != unknownWhatsAppNotice || string(stored.Payload) != string(payload) {
		t.Fatalf("changed underlying item: %+v, %v", stored, err)
	}
}
