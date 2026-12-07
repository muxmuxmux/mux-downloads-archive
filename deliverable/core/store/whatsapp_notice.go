package store

import (
	"encoding/base64"
	"encoding/json"
	"strings"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

const (
	unknownWhatsAppNotice = "Unknown message type, please view it on the WhatsApp app"
	whatsAppContextField  = 35 // waE2E.Message.messageContextInfo
)

func isWhatsAppMetadataNotice(it *Item) bool {
	if it.Summary != unknownWhatsAppNotice || it.Kind != "message" || it.EventType != "m.room.message" ||
		it.BlobRef != "" || !strings.HasPrefix(it.AccountID, "whatsapp:") {
		return false
	}
	var payload struct {
		Type string `json:"msgtype"`
		Data string `json:"fi.mau.whatsapp.unsupported_message_data"`
	}
	if json.Unmarshal(it.Payload, &payload) != nil || payload.Type != "m.notice" || len(payload.Data) >= 16*1024 {
		return false
	}
	wire, err := base64.StdEncoding.Strict().DecodeString(payload.Data)
	if err != nil {
		return false
	}
	field, wireType, tagLen := protowire.ConsumeTag(wire)
	if tagLen < 0 || field != whatsAppContextField || wireType != protowire.BytesType {
		return false
	}
	contextBytes, fieldLen := protowire.ConsumeBytes(wire[tagLen:])
	if fieldLen < 0 || tagLen+fieldLen != len(wire) {
		return false
	}
	var metadata waE2E.MessageContextInfo
	return (proto.UnmarshalOptions{RecursionLimit: 16}).Unmarshal(contextBytes, &metadata) == nil &&
		metadata.MessageAssociation == nil
}
