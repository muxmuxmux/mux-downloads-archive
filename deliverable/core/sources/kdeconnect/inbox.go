package kdeconnect

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"mime"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"most/core/localmx"
	"most/core/people"
	"most/core/sources"
	"most/core/store"
)

// Network is the network ID of the KDE Connect account, its devices' identities and conversations.
const Network = "kdeconnect"

// AccountID is the account of most's KDE Connect device.
func AccountID(deviceID string) string { return Network + ":" + deviceID }

// Inbox writes what paired devices send into the store (kdeconnect.md "What the user sees"): each
// paired device is one DM.
type Inbox struct {
	identityMu sync.Mutex
	AccountID  string
	Store      *store.Store
	Sink       sources.Sink
}

// ConversationID is the native ID of a device's conversation.
func (in *Inbox) ConversationID(deviceID string) string { return in.AccountID + "/dev/" + deviceID }

// DeviceOfConversation returns the device ID of a conversation's native ID.
func (in *Inbox) DeviceOfConversation(nativeID string) (string, bool) {
	id, ok := strings.CutPrefix(nativeID, in.AccountID+"/dev/")
	return id, ok && ValidDeviceID(id)
}

// NewItemID is a fresh item native ID.
func (in *Inbox) NewItemID() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return in.AccountID + "/" + hex.EncodeToString(b)
}

// Identity returns a device's identity, keyed by its device ID, named after the device, with its
// certificate's fingerprint as a key.
func (in *Inbox) Identity(ctx context.Context, d Device) (int64, error) {
	in.identityMu.Lock()
	defer in.identityMu.Unlock()
	st := in.Store
	id, err := in.pinnedIdentity(ctx, d)
	if err != nil {
		return 0, err
	}
	ident, err := st.GetIdentity(ctx, id)
	if err != nil {
		return 0, err
	}
	if ident != nil && ident.DisplayName != d.Name && d.Name != "" {
		if err = st.SetIdentityName(ctx, id, d.Name); err != nil {
			return 0, err
		}
		_ = people.RefreshName(ctx, st, id, d.Name)
	}
	if d.Paired {
		if err := st.SetIdentityDeviceType(ctx, id, d.Type); err != nil {
			return 0, err
		}
	}
	_, err = people.Resolve(ctx, st, id)
	return id, err
}

// pinnedIdentity preserves an existing exact identity and keeps a replacement pin separate.
func (in *Inbox) pinnedIdentity(ctx context.Context, d Device) (int64, error) {
	id, _, err := in.Store.EnsureIdentity(ctx, Network, d.ID, "")
	if err != nil || d.Fingerprint == "" {
		return id, err
	}
	keys, err := in.Store.IdentityKeys(ctx, id)
	if err != nil {
		return 0, err
	}
	for _, key := range keys {
		if key[0] == Network && key[1] != d.Fingerprint {
			id, _, err = in.Store.EnsureIdentity(ctx, Network, d.ID+"/"+d.Fingerprint, "")
			break
		}
	}
	if err != nil {
		return 0, err
	}
	if err := in.Store.AddIdentityKey(ctx, id, Network, d.Fingerprint); err != nil {
		return 0, err
	}
	return id, nil
}

// Conversation returns a device's DM, linked to its person and titled with its name.
func (in *Inbox) Conversation(ctx context.Context, d Device) (int64, error) {
	st := in.Store
	convID, _, err := st.EnsureConversation(ctx, in.ConversationID(d.ID), in.AccountID, "dm")
	if err != nil {
		return 0, err
	}
	identID, err := in.Identity(ctx, d)
	if err != nil {
		return 0, err
	}
	if err = st.AddConversationIdentity(ctx, convID, identID); err != nil {
		return 0, err
	}
	participants, err := st.ConversationIdentities(ctx, convID)
	if err != nil {
		return 0, err
	}
	for _, previous := range participants {
		if previous != identID {
			if err := st.RemoveConversationIdentity(ctx, convID, previous); err != nil {
				return 0, err
			}
		}
	}
	personID, _, _, err := st.PersonOfIdentity(ctx, identID)
	if err != nil {
		return 0, err
	}
	if err = st.SetConversationThreadPerson(ctx, convID, personID); err != nil {
		return 0, err
	}
	if conv, err := st.GetConversation(ctx, convID); err == nil && conv != nil && conv.Title != d.Name && d.Name != "" {
		_ = st.SetConversationTitle(ctx, convID, d.Name)
		if in.Sink != nil {
			in.Sink.ConversationChanged(ctx, convID)
		}
	}
	return convID, nil
}

// Content is the Matrix-shaped content of an item.
type Content struct {
	Ping     bool      `json:"mux_ping,omitempty"`
	MsgType  string    `json:"msgtype"`
	Body     string    `json:"body"`
	FileName string    `json:"filename,omitempty"`
	URL      string    `json:"url,omitempty"`
	Info     *FileInfo `json:"info,omitempty"`
}

// FileInfo is a file's type and size.
type FileInfo struct {
	MimeType string `json:"mimetype,omitempty"`
	Size     int64  `json:"size,omitempty"`
}

// TextContent is a text message.
func TextContent(text string) Content { return Content{MsgType: "m.text", Body: text} }

// NoticeContent is a ping, a notification or a refused file.
func NoticeContent(text string) Content { return Content{MsgType: "m.notice", Body: text} }

// FileContent is a stored file, a photo, video or audio by its type.
func FileContent(name, uri string, size int64) Content {
	mt := mime.TypeByExtension(strings.ToLower(filepath.Ext(name)))
	msgType := "m.file"
	switch {
	case strings.HasPrefix(mt, "image/"):
		msgType = "m.image"
	case strings.HasPrefix(mt, "video/"):
		msgType = "m.video"
	case strings.HasPrefix(mt, "audio/"):
		msgType = "m.audio"
	}
	if mt == "" {
		mt = "application/octet-stream"
	}
	c := Content{MsgType: msgType, Body: name, URL: uri, Info: &FileInfo{MimeType: mt, Size: size}}
	if msgType == "m.file" {
		c.FileName = name
	}
	return c
}

func (in *Inbox) item(convID int64, c Content, blobHash string, ts time.Time) *store.Item {
	raw, _ := json.Marshal(c)
	summary := c.Body
	if m, ok := localmx.MapEvent("m.room.message", raw, ""); ok {
		summary = m.Summary
	}
	return &store.Item{AccountID: in.AccountID, ConversationID: convID, Kind: "message", NativeID: in.NewItemID(),
		EventType: "m.room.message", TS: ts.UnixMilli(), Summary: summary, Payload: raw, BlobRef: blobHash}
}

// Incoming stores what a device sent; notify is false for silent notifications.
func (in *Inbox) Incoming(ctx context.Context, d Device, c Content, blobHash string, notify bool) (*store.Item, error) {
	convID, err := in.Conversation(ctx, d)
	if err != nil {
		return nil, err
	}
	sender, err := in.Identity(ctx, d)
	if err != nil {
		return nil, err
	}
	it := in.item(convID, c, blobHash, time.Now())
	it.SenderIdentityID = &sender
	inserted, err := in.Store.InsertItem(ctx, it, true)
	if err != nil || !inserted {
		return nil, err
	}
	_ = in.Store.AddItemIdentity(ctx, it.ID, sender, "from")
	if in.Sink != nil {
		in.Sink.ItemAdded(ctx, it, notify)
		in.Sink.ConversationChanged(ctx, convID)
	}
	return it, nil
}

// Outgoing stores the user's own message or file with its first send status.
func (in *Inbox) Outgoing(ctx context.Context, convID int64, c Content, blobHash, status, errMsg string) (*store.Item, error) {
	it := in.item(convID, c, blobHash, time.Now())
	it.FromMe, it.SendStatus, it.SendError = true, status, errMsg
	if _, err := in.Store.InsertItem(ctx, it, false); err != nil {
		return nil, err
	}
	if in.Sink != nil {
		in.Sink.ItemAdded(ctx, it, false)
		in.Sink.ConversationChanged(ctx, convID)
	}
	return it, nil
}

// SetStatus records a file's send status once the transfer ends.
func (in *Inbox) SetStatus(ctx context.Context, nativeID, status, errMsg string) {
	convID, err := in.Store.SetItemSendStatus(ctx, nativeID, status, errMsg)
	if err == nil && convID != 0 && in.Sink != nil {
		in.Sink.ItemChanged(ctx, convID, nativeID)
	}
}

// NotificationText is how a computer's notification reads: "<app>: <title>" and its body.
func NotificationText(n NotificationBody) string {
	title := strings.TrimSpace(n.Title)
	if title == "" {
		title = strings.TrimSpace(n.Ticker)
	}
	head := strings.TrimSpace(n.AppName)
	switch {
	case head != "" && title != "":
		head += ": " + title
	case title != "":
		head = title
	}
	if body := strings.TrimSpace(n.Text); body != "" && body != title {
		if head == "" {
			return body
		}
		return head + "\n" + body
	}
	return head
}

// PingText is how a ping reads.
func PingText(message string) string {
	if m := strings.TrimSpace(message); m != "" {
		return "Ping: " + m
	}
	return "Ping"
}
