package api

import (
	"context"
	"errors"
	"strconv"

	"most/core/outbound"
	"most/core/sources/kdeconnect"
	"most/core/store"
)

func (c *Core) readyPersonMultiDevice(ctx context.Context, conv *store.Conversation, lane *store.BroadcastRecipient) (*nearbyContactProfile, error) {
	device, err := c.readNearbyContactProfile(ctx, conv.ID, lane.ProfileID, false)
	if err != nil {
		return nil, err
	}
	if device == nil || !device.MarkedSelf || lane.PersonID == nil || device.PersonID != *lane.PersonID ||
		strconv.FormatInt(device.IdentityID, 10) != lane.ThreadKey {
		return nil, errPersonMultiSendUnavailable
	}
	if kdeconnectConversation(conv) {
		if _, _, err := c.kdeChatSendTarget(conv, device.Fingerprint); err != nil {
			return nil, outbound.ErrOffline
		}
	} else {
		peer, inbox := c.localsendPeer()
		if peer == nil || inbox == nil || inbox.AccountID != conv.AccountID {
			return nil, outbound.ErrOffline
		}
		if _, ok := peer.Device(device.Fingerprint); !ok {
			return nil, outbound.ErrOffline
		}
	}
	return device, nil
}

// Native connectors save the same pending source item as single Send. The runner binds that
// item to the reviewed lane and uses its eventual connector status for delivery and retry.
func (c *Core) sendPersonMultiDevice(ctx context.Context, conv *store.Conversation, lane *store.BroadcastRecipient, payload *store.PersonMultiSendPayload) error {
	device, err := c.readyPersonMultiDevice(ctx, conv, lane)
	if err != nil {
		return err
	}
	var attachment *store.PersonMultiSendAttachment
	var hash string
	if payload != nil && payload.Attachment != nil {
		attachment = payload.Attachment
		if int64(len(payload.Bytes)) != attachment.Size {
			return errors.New("the saved attachment is no longer available")
		}
		features, err := c.features(conv.ID)
		if err != nil {
			return err
		}
		if err := personMultiCheckAttachment(personMultiRouteMedia(conv, features.Media), attachment, lane.Text); err != nil {
			return err
		}
		hash, err = c.blobs.Put(payload.Bytes)
		if err != nil {
			return err
		}
	}
	if kdeconnectConversation(conv) {
		inbox := &kdeconnect.Inbox{AccountID: conv.AccountID, Store: c.Store, Sink: (*sink)(c)}
		content := kdeconnect.TextContent(lane.Text)
		if attachment != nil {
			content = kdeconnect.FileContent(attachment.Name, string(c.blobs.URI(hash)), attachment.Size)
		}
		_, err := c.sendKDEShareContext(ctx, conv, lane.ProfileID, content, hash, inbox, device.Fingerprint)
		return err
	}
	var files []localsendOutFile
	if attachment != nil {
		path, err := c.blobs.PathFor(c.blobs.URI(hash))
		if err != nil {
			return err
		}
		files = []localsendOutFile{{Path: path, Mime: attachment.Mime, Name: attachment.Name}}
	}
	_, _, err = c.localsendSendToChatContext(ctx, conv.ID, device.Fingerprint, "", files, lane.Text, lane.ProfileID)
	return err
}
