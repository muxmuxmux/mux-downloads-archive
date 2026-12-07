package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"most/core/sources/kdeconnect"
	"most/core/store"
)

func (c *Core) kdeChatSendIdentity(conv *store.Conversation) (*kdeconnect.Inbox, string) {
	inbox := &kdeconnect.Inbox{Store: c.Store, AccountID: conv.AccountID, Sink: (*sink)(c)}
	deviceID, valid := inbox.DeviceOfConversation(conv.NativeID)
	if !valid {
		return nil, ""
	}
	k := &c.kdeconnect
	k.mu.Lock()
	defer k.mu.Unlock()
	c.kdeconnectLoadLocked()
	for _, peer := range k.cfg.Trusted {
		if peer.ID == deviceID && len(peer.Cert) != 0 {
			return inbox, kdeconnect.CertFingerprint(peer.Cert)
		}
	}
	return inbox, ""
}

func (c *Core) sendKDEPing(deviceID string) error {
	status := c.kdeconnectStatus()
	for _, d := range status.Devices {
		if d.ID != deviceID || !d.Paired {
			continue
		}
		in := &kdeconnect.Inbox{AccountID: status.AccountID, Store: c.Store, Sink: (*sink)(c)}
		convID, err := in.Conversation(c.ctx, d)
		if err != nil {
			return err
		}
		conv, err := c.Store.GetConversation(c.ctx, convID)
		if err != nil {
			return err
		}
		content := kdeconnect.NoticeContent(kdeconnect.PingText(""))
		content.Ping = true
		_, err = c.sendKDEShare(conv, "", content, "", in, d.Fingerprint)
		return err
	}
	return errors.New("the original device is not paired")
}

func (c *Core) sendDirectKDEText(conv *store.Conversation, profileID, text string) (*store.Item, error) {
	return c.sendDirectKDEShare(conv, profileID, kdeconnect.TextContent(text), "")
}

func (c *Core) sendDirectKDEMedia(conv *store.Conversation, p *mediaParams) (*store.Item, error) {
	if err := c.chatSendAccess(conv, chatSendProfile(p.ProfileID)); err != nil {
		return nil, err
	}
	st, err := os.Stat(p.Path)
	if err != nil {
		return nil, fmt.Errorf("the file cannot be read: %w", err)
	} else if !st.Mode().IsRegular() || st.Size() == 0 {
		return nil, errors.New("the file is empty")
	}
	hash, err := c.copyIntoBlobs(p.Path)
	if err != nil {
		return nil, err
	}
	name := strings.TrimSpace(p.Name)
	if name == "" {
		name = filepath.Base(p.Path)
	}
	return c.sendDirectKDEShare(conv, p.ProfileID, kdeconnect.FileContent(name, string(c.blobs.URI(hash)), st.Size()), hash)
}

func (c *Core) sendDirectKDEShare(conv *store.Conversation, profileID string, content kdeconnect.Content, hash string) (*store.Item, error) {
	inbox, fingerprint := c.kdeChatSendIdentity(conv)
	if inbox == nil {
		return nil, errors.New("this conversation is not a KDE Connect device")
	}
	return c.sendKDEShare(conv, profileID, content, hash, inbox, fingerprint)
}

func (c *Core) sendKDEShare(conv *store.Conversation, profileID string, content kdeconnect.Content, hash string, inbox *kdeconnect.Inbox, fingerprint string) (*store.Item, error) {
	return c.sendKDEShareContext(c.ctx, conv, profileID, content, hash, inbox, fingerprint)
}

func (c *Core) sendKDEShareContext(ctx context.Context, conv *store.Conversation, profileID string, content kdeconnect.Content, hash string, inbox *kdeconnect.Inbox, fingerprint string) (*store.Item, error) {
	if fingerprint != "" {
		ctx = store.WithChatSend(ctx, store.ChatSendRoute{
			ProfileID: chatSendProfile(profileID), NativeID: conv.NativeID, Network: conv.Network, TargetKey: fingerprint,
		})
	}
	it, err := inbox.Outgoing(ctx, conv.ID, content, hash, "pending", "")
	if err != nil {
		return nil, err
	}
	node, d, routeErr := c.kdeChatSendTarget(conv, fingerprint)
	if routeErr != nil {
		c.setChatSendStatus(it.NativeID, "failed", routeErr.Error())
	} else {
		c.dispatchKDEShare(node, d, content, it)
	}
	return c.Store.GetItem(c.ctx, it.ID)
}

func (c *Core) kdeChatSendTarget(conv *store.Conversation, fingerprint string) (*kdeconnect.Node, kdeconnect.Device, error) {
	if fingerprint == "" {
		return nil, kdeconnect.Device{}, errors.New("The original device is not paired")
	}
	node, _, d, err := c.kdeconnectTarget(conv)
	if err != nil {
		return nil, d, err
	}
	if d.Fingerprint != fingerprint {
		return nil, d, errors.New("The original device pairing changed")
	}
	return node, d, nil
}

func (c *Core) retryDirectKDESend(conv *store.Conversation, item *store.Item, fingerprint string) error {
	node, d, err := c.kdeChatSendTarget(conv, fingerprint)
	if err != nil {
		c.setChatSendStatus(item.NativeID, "failed", err.Error())
		return nil
	}
	var content kdeconnect.Content
	if err = json.Unmarshal(item.Payload, &content); err != nil {
		return errors.New("the saved share could not be read")
	}
	inbox := &kdeconnect.Inbox{AccountID: conv.AccountID}
	nativeID := inbox.NewItemID()
	claimed, err := c.claimChatSendRetry(item, nativeID)
	if err == nil && claimed {
		copy := *item
		copy.NativeID = nativeID
		c.dispatchKDEShare(node, d, content, &copy)
	}
	return err
}

func (c *Core) dispatchKDEShare(node *kdeconnect.Node, d kdeconnect.Device, content kdeconnect.Content, it *store.Item) {
	finish := func(err error) {
		switch {
		case err == nil:
			c.setChatSendStatus(it.NativeID, "sent", "")
		case errors.Is(err, kdeconnect.ErrShareNotSent):
			c.setChatSendStatus(it.NativeID, "failed", err.Error())
		default:
			c.setChatSendStatus(it.NativeID, "uncertain", "Delivery could not be confirmed")
		}
	}
	if content.Ping {
		finish(node.PingTo(d.ID, d.Fingerprint, ""))
		return
	}
	if it.BlobRef == "" {
		finish(node.SendTextTo(d.ID, d.Fingerprint, content.Body))
		return
	}
	path, err := c.blobs.PathFor(c.blobs.URI(it.BlobRef))
	if err != nil || content.Info == nil || content.FileName == "" {
		c.setChatSendStatus(it.NativeID, "failed", "The saved attachment is unavailable")
		return
	}
	go func() {
		f, err := os.Open(path)
		if err != nil {
			c.setChatSendStatus(it.NativeID, "failed", "The saved attachment is unavailable")
			return
		}
		defer f.Close()
		delivered, err := node.SendFileConfirmed(d.ID, d.Fingerprint, content.FileName, int64(content.Info.Size), time.UnixMilli(it.TS), f)
		if err == nil && delivered {
			// The device took the whole payload (kdeconnect.md "What the user sees").
			c.setChatSendStatus(it.NativeID, "delivered", "")
			return
		}
		finish(err)
	}()
}
