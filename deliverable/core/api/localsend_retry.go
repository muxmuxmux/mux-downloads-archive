package api

import (
	"encoding/json"
	"errors"

	"maunium.net/go/mautrix/event"

	"most/core/sources/localsend"
	"most/core/store"
)

func (c *Core) retryLocalSend(conv *store.Conversation, item *store.Item, fingerprint string) error {
	peer, in := c.localsendPeer()
	if peer == nil || in == nil || conv.AccountID != in.AccountID {
		c.setChatSendStatus(item.NativeID, "failed", "LocalSend is off")
		return nil
	}
	original, ok := in.DeviceOf(conv.NativeID)
	if !ok || fingerprint != original {
		return errors.New("the original LocalSend route is unavailable")
	}
	dev, ok := peer.Device(fingerprint)
	if !ok {
		c.setChatSendStatus(item.NativeID, "failed", "The original device is not nearby")
		return nil
	}
	var content event.MessageEventContent
	if err := json.Unmarshal(item.Payload, &content); err != nil {
		return errors.New("the saved message could not be read")
	}
	var file localsend.OutFile
	if content.MsgType == event.MsgText && item.BlobRef == "" {
		file = localsend.OutFile{ID: "text", Name: "message.txt", Mime: "text/plain", Text: &content.Body}
	} else {
		path, err := c.blobs.PathFor(c.blobs.URI(item.BlobRef))
		if err != nil || content.FileName == "" || content.Info == nil {
			c.setChatSendStatus(item.NativeID, "failed", "The saved attachment is unavailable")
			return nil
		}
		file = localsend.OutFile{ID: "1", Name: content.FileName, Mime: content.Info.MimeType, Path: path}
	}
	sendID := randomHex(8)
	nativeID := in.ItemID(sendID, file.ID)
	claimed, err := c.claimChatSendRetry(item, nativeID)
	if err != nil || !claimed {
		return err
	}
	s := &localsendSend{device: dev, items: map[string]string{file.ID: nativeID},
		files: []localsend.OutFile{file}, pin: make(chan string, 1),
		info: LocalSendTransfer{ID: sendID, ConversationID: conv.ID, Fingerprint: dev.Fingerprint, Alias: dev.Alias, State: "queued"}}
	if _, err = c.localsendEnqueue(peer, in, s); err != nil {
		c.setChatSendStatus(nativeID, "failed", "LocalSend is off")
	}
	return nil
}
