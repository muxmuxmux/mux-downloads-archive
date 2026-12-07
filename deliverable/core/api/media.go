package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"most/core/localmx"
	"most/core/muxai"
	"most/core/store"
)

// Sending media, locations, contact cards and calendar events (chat-networks.md "Sending media").

// MediaKind is one kind of file the network takes, with its limits.
type MediaKind struct {
	// MimeTypes maps each accepted file type ("image/jpeg", "image/*") to its support level: 2 full,
	// 1 converted; rejected types are left out.
	MimeTypes         map[string]int `json:"mime_types"`
	Caption           bool           `json:"caption"`
	MaxCaptionLength  int            `json:"max_caption_length,omitempty"`
	RejectedMimeTypes []string       `json:"rejected_mime_types,omitempty"`
	MaxSize           int64          `json:"max_size,omitempty"`
	MaxDurationS      int64          `json:"max_duration_s,omitempty"`
	// rejected are the file types bridgev2 would refuse.
	rejected map[string]bool
}

// rejects reports whether mime is a refused type, matching it the way bridgev2 does: exactly,
// without parameters, then as "type/*".
func (k *MediaKind) rejects(mime string) bool {
	if mime == "" {
		return false
	}
	plain := strings.TrimSpace(strings.SplitN(mime, ";", 2)[0])
	for _, m := range []string{mime, plain, strings.SplitN(plain, "/", 2)[0] + "/*"} {
		if _, ok := k.MimeTypes[m]; ok {
			return false
		} else if k.rejected[m] {
			return true
		}
	}
	return false
}

// MediaFeatures lists the kinds a conversation's network takes; a missing kind is not offered.
type MediaFeatures struct {
	Kinds    map[string]*MediaKind `json:"kinds"`
	Location bool                  `json:"location"`
	// LiveLocation is whether Share live location is offered (location-sharing.md "Sending").
	LiveLocation bool `json:"live_location,omitempty"`
	// LiveLocationUntilStopped is whether Until I stop is offered: the network keeps a live
	// location with no end.
	LiveLocationUntilStopped bool `json:"live_location_until_stopped,omitempty"`
}

// mediaKinds maps the UI's kinds to bridgev2's capability message types.
var mediaKinds = map[string]event.CapabilityMsgType{
	"image": event.MsgImage, "video": event.MsgVideo, "gif": event.CapMsgGIF, "voice": event.CapMsgVoice,
	"audio": event.MsgAudio, "file": event.MsgFile, "sticker": event.CapMsgSticker,
}

func mediaFeatures(caps *event.RoomFeatures) *MediaFeatures {
	if caps == nil {
		return &MediaFeatures{Kinds: map[string]*MediaKind{}}
	}
	mf := &MediaFeatures{Kinds: map[string]*MediaKind{}, Location: caps.LocationMessage.Partial()}
	for kind, capType := range mediaKinds {
		ff := caps.File[capType]
		if ff == nil {
			continue
		}
		k := &MediaKind{MimeTypes: map[string]int{}, rejected: map[string]bool{}, Caption: !ff.Caption.Reject() && ff.Caption > event.CapLevelUnsupported, MaxSize: ff.MaxSize, MaxCaptionLength: ff.MaxCaptionLength}
		if ff.MaxDuration != nil {
			k.MaxDurationS = int64(ff.MaxDuration.Seconds())
		}
		for mime, level := range ff.MimeTypes {
			if level > event.CapLevelUnsupported {
				k.MimeTypes[mime] = int(level)
			} else if level.Reject() {
				k.rejected[mime] = true
			}
		}
		if len(k.MimeTypes) > 0 {
			mf.Kinds[kind] = k
		}
	}
	return mf
}

// offersAny reports whether the list has anything the composer can offer.
func (mf *MediaFeatures) offersAny() bool {
	return mf != nil && (len(mf.Kinds) > 0 || mf.Location)
}

// dmMediaOf is what a network takes in a 1:1 through one login, for a chat that does not exist yet
// or whose own features list nothing (chat-networks.md "Sending media"): the room features of one
// of the login's existing 1:1s, else the connector's 1:1 features for an empty DM portal. Nil when
// neither says anything.
func (c *Core) dmMediaOf(h *bridgeHandle, login *bridgev2.UserLogin) *MediaFeatures {
	if h == nil || h.br == nil || login == nil || login.Client == nil {
		return nil
	}
	key := string(h.br.ID) + "\x00" + string(login.ID)
	if v, ok := c.dmMedia.Load(key); ok {
		return v.(*MediaFeatures)
	}
	portals, _ := h.br.GetAllPortals(c.ctx)
	empty := &bridgev2.Portal{Portal: &database.Portal{
		BridgeID: h.br.ID, PortalKey: networkid.PortalKey{Receiver: login.ID}, RoomType: database.RoomTypeDM,
	}, Bridge: h.br}
	if mt := h.br.Network.GetDBMetaTypes().Portal; mt != nil {
		empty.Metadata = mt()
	}
	mf := dmMediaFrom(c.ctx, login.Client, login.ID, portals, empty)
	if mf != nil {
		c.dmMedia.Store(key, mf)
	}
	return mf
}

// dmMediaFrom is the media of the first of a login's 1:1 portals whose room features list any,
// else of the empty DM portal; nil when none lists anything.
func dmMediaFrom(ctx context.Context, client bridgev2.NetworkAPI, loginID networkid.UserLoginID, portals []*bridgev2.Portal, empty *bridgev2.Portal) *MediaFeatures {
	for _, p := range portals {
		if p == nil || p.Portal == nil || p.RoomType != database.RoomTypeDM || (p.Receiver != "" && p.Receiver != loginID) {
			continue
		}
		if m := mediaFeatures(roomCaps(ctx, client, p)); m.offersAny() {
			return m
		}
	}
	if empty != nil {
		if m := mediaFeatures(roomCaps(ctx, client, empty)); m.offersAny() {
			return m
		}
	}
	return nil
}

// roomCaps asks the connector for a portal's room features; a connector that fails on a portal it
// did not expect answers nothing rather than taking the core down.
func roomCaps(ctx context.Context, client bridgev2.NetworkAPI, p *bridgev2.Portal) (caps *event.RoomFeatures) {
	defer func() {
		if recover() != nil {
			caps = nil
		}
	}()
	return client.GetCapabilities(ctx, p)
}

// mediaParams is one file the user picked or recorded.
type mediaParams struct {
	ConversationID int64  `json:"conversation_id"`
	ProfileID      string `json:"profile_id"`
	Kind           string `json:"kind"`
	Path           string `json:"path"`
	Mime           string `json:"mime"`
	Name           string `json:"name"`
	Caption        string `json:"caption"`
	ReplyTo        string `json:"reply_to"`
	Width          int    `json:"width"`
	Height         int    `json:"height"`
	DurationMS     int    `json:"duration_ms"`
	Waveform       []int  `json:"waveform"`
}

// mediaContent builds the Matrix content of a file message; url is filled in once it is stored.
func mediaContent(p *mediaParams, size int64) (*event.MessageEventContent, bool, error) {
	name := strings.TrimSpace(p.Name)
	if name == "" {
		name = "file"
	}
	info := &event.FileInfo{MimeType: p.Mime, Size: int(size), Width: p.Width, Height: p.Height, Duration: p.DurationMS}
	content := &event.MessageEventContent{Body: name, Info: info}
	if caption := strings.TrimSpace(p.Caption); caption != "" && p.Kind != "voice" && p.Kind != "sticker" {
		content.Body, content.FileName = caption, name
	}
	sticker := false
	switch p.Kind {
	case "image":
		content.MsgType = event.MsgImage
	case "video":
		content.MsgType = event.MsgVideo
	case "gif":
		if strings.HasPrefix(p.Mime, "video/") {
			content.MsgType = event.MsgVideo
			info.MauGIF = true
		} else {
			content.MsgType = event.MsgImage
		}
	case "voice":
		content.MsgType = event.MsgAudio
		content.MSC3245Voice = &event.MSC3245Voice{}
		waveform := p.Waveform
		if waveform == nil {
			waveform = []int{}
		}
		content.MSC1767Audio = &event.MSC1767Audio{Duration: p.DurationMS, Waveform: waveform}
		content.Body = voiceNoteBody(p.Mime)
	case "audio":
		content.MsgType = event.MsgAudio
	case "file":
		content.MsgType = event.MsgFile
		if content.FileName == "" {
			content.FileName = name
		}
	case "sticker":
		sticker = true
	default:
		return nil, false, fmt.Errorf("unknown media kind %q", p.Kind)
	}
	return content, sticker, nil
}

// voiceNoteBody names a recorded voice note by its container: AAC in MP4 where the chat takes only
// that (chat-networks.md "Sending media"), Ogg Opus otherwise.
func voiceNoteBody(mime string) string {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(mime)), "audio/mp4") {
		return "Voice message.m4a"
	}
	return "Voice message.ogg"
}

// checkMedia applies bridgev2's own checks before anything is stored, so a file the network would
// reject gets a plain error instead of a failed message.
func checkMedia(f *Features, p *mediaParams, size int64, hasCaption bool) error {
	if f.Media == nil {
		return errors.New("this chat does not take files")
	}
	k := f.Media.Kinds[p.Kind]
	if k == nil {
		return fmt.Errorf("this chat does not take %s", kindLabel(p.Kind))
	}
	if k.rejects(p.Mime) {
		return fmt.Errorf("this chat does not take %s files as %s", p.Mime, kindLabel(p.Kind))
	}
	if k.MaxSize > 0 && size > k.MaxSize {
		return fmt.Errorf("%.1f MB is larger than the maximum of %.1f MB", float64(size)/1e6, float64(k.MaxSize)/1e6)
	}
	if k.MaxDurationS > 0 && int64(p.DurationMS) > k.MaxDurationS*1000 {
		return fmt.Errorf("this chat takes %s up to %d seconds long", kindLabel(p.Kind), k.MaxDurationS)
	}
	if hasCaption && !k.Caption {
		return errors.New("this chat does not take captions on " + kindLabel(p.Kind))
	}
	return nil
}

func kindLabel(kind string) string {
	switch kind {
	case "image":
		return "photos"
	case "gif":
		return "GIFs"
	case "voice":
		return "voice notes"
	case "sticker":
		return "stickers"
	case "audio":
		return "audio files"
	case "video":
		return "videos"
	default:
		return "files"
	}
}

// sendMedia stores the picked file as a blob and sends it.
func (c *Core) sendMedia(p *mediaParams) (*store.Item, error) {
	if conv, err := c.Store.GetConversation(c.ctx, p.ConversationID); err == nil && muxAIConversation(conv) {
		// An attachment for the mux assistant: quoted data, never sent anywhere but its provider (mux-ai.md "Attachments").
		return c.muxAIAttach(conv, p)
	}
	if conv, err := c.Store.GetConversation(c.ctx, p.ConversationID); err == nil && localsendConversation(conv) {
		// A file to a LocalSend device, on the user's Send in its thread (localsend.md "Sending").
		_, items, err := c.localsendSendToChat(conv.ID, "", "", []localsendOutFile{{Path: p.Path, Mime: p.Mime, Name: p.Name}}, p.Caption, chatSendProfile(p.ProfileID))
		if err != nil {
			return nil, err
		}
		return items[0], nil
	}
	if conv, err := c.Store.GetConversation(c.ctx, p.ConversationID); err == nil && kdeconnectConversation(conv) {
		// A file share, only on the user's Send (kdeconnect.md).
		return c.sendDirectKDEMedia(conv, p)
	}
	conv, err := c.chatConversation(p.ConversationID)
	if err != nil {
		return nil, err
	}
	st, err := os.Stat(p.Path)
	if err != nil {
		return nil, fmt.Errorf("the file cannot be read: %w", err)
	} else if !st.Mode().IsRegular() || st.Size() == 0 {
		return nil, errors.New("the file is empty")
	}
	content, sticker, err := mediaContent(p, st.Size())
	if err != nil {
		return nil, err
	}
	f, err := c.features(p.ConversationID)
	if err != nil {
		return nil, err
	}
	if f.Media != nil || f.UnavailableReason == "" {
		if err = checkMedia(f, p, st.Size(), content.FileName != "" && content.Body != content.FileName); err != nil {
			return nil, err
		}
	}
	hash, err := c.copyIntoBlobs(p.Path)
	if err != nil {
		return nil, err
	}
	content.URL = c.blobs.URI(hash)
	if p.ReplyTo != "" && f.Reply {
		content.RelatesTo = (&event.RelatesTo{}).SetReplyTo(id.EventID(p.ReplyTo))
	}
	return c.sendDirectBridgeEvent(conv, p.ProfileID, localmx.MessageEvent(id.RoomID(conv.NativeID), content, sticker))
}

// copyIntoBlobs copies the app's file into the blob store; the app keeps (and deletes) its own copy.
func (c *Core) copyIntoBlobs(path string) (string, error) {
	in, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer in.Close()
	tmp, err := c.blobs.TempFile()
	if err != nil {
		return "", err
	}
	if _, err = io.Copy(tmp, in); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return "", err
	}
	if err = tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return "", err
	}
	return c.blobs.PutFile(tmp.Name())
}

// sendLocation sends a point; name is an optional label.
func (c *Core) sendLocation(convID int64, lat, lng float64, name string, accuracyM float64) (*store.Item, error) {
	if lat < -90 || lat > 90 || lng < -180 || lng > 180 || (lat == 0 && lng == 0) {
		return nil, errors.New("not a valid location")
	}
	if conv, err := c.Store.GetConversation(c.ctx, convID); err == nil && muxAIConversation(conv) {
		return c.muxAILocation(conv, store.EverythingProfile, muxai.Location{Lat: lat, Lon: lng, AccuracyM: accuracyM, Label: strings.TrimSpace(name)})
	}
	conv, err := c.chatConversation(convID)
	if err != nil {
		return nil, err
	}
	f, err := c.features(convID)
	if err != nil {
		return nil, err
	} else if f.Media == nil || !f.Media.Location {
		return nil, errors.New("this chat does not take locations")
	}
	geo := "geo:" + strconv.FormatFloat(lat, 'f', 6, 64) + "," + strconv.FormatFloat(lng, 'f', 6, 64)
	body := strings.TrimSpace(name)
	if body == "" {
		body = "Location"
	}
	content := &event.MessageEventContent{MsgType: event.MsgLocation, Body: body, GeoURI: geo}
	return c.sendChatEvent(conv, localmx.MessageEvent(id.RoomID(conv.NativeID), content, false))
}

// recentStickers lists stickers and GIFs the user received or sent, newest first, one per file.
func (c *Core) recentStickers(limit int) ([]*store.Item, error) {
	if limit <= 0 || limit > 100 {
		limit = 48
	}
	return c.Store.RecentStickerItems(c.ctx, limit, time.Now().Add(-365*24*time.Hour).UnixMilli())
}

// handleMedia routes the media methods; ok is false for any other method.
func (c *Core) handleMedia(method string, params json.RawMessage) (result any, ok bool, err error) {
	switch method {
	case "channel.send_media":
		p, err := parse[mediaParams](params)
		if err != nil {
			return nil, true, err
		}
		res, err := c.sendMedia(&p)
		return res, true, err
	case "channel.send_location":
		p, err := parse[struct {
			ConversationID int64   `json:"conversation_id"`
			Lat            float64 `json:"lat"`
			Lng            float64 `json:"lng"`
			Name           string  `json:"name"`
			AccuracyM      float64 `json:"accuracy_m"`
		}](params)
		if err != nil {
			return nil, true, err
		}
		res, err := c.sendLocation(p.ConversationID, p.Lat, p.Lng, p.Name, p.AccuracyM)
		return res, true, err
	case "media.recent_stickers":
		p, err := parse[struct {
			Limit int `json:"limit"`
		}](params)
		if err != nil {
			return nil, true, err
		}
		res, err := c.recentStickers(p.Limit)
		return res, true, err
	}
	return nil, false, nil
}
