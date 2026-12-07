//go:build goolm

package matrix

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/crypto/attachment"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"
)

// PendingBody is the placeholder of a message whose room key has not arrived. localmx stores an
// event with UndecryptableMarker as a pending item (matrix.md "Messages waiting for their key").
const (
	PendingBody         = "Waiting for this message's key"
	UndecryptableMarker = "io.most.undecryptable"
)

// download reads media from the homeserver: the authenticated media API (v1.11), else the legacy
// one for older servers. An encrypted file is decrypted.
func (c *MatrixClient) download(ctx context.Context, uri id.ContentURI, file *event.EncryptedFileInfo) ([]byte, error) {
	cli := c.cli
	if cli == nil {
		return nil, errors.New("not logged in")
	}
	read := func(path mautrix.PrefixableURLPath) ([]byte, error) {
		_, resp, err := cli.MakeFullRequestWithResp(ctx, mautrix.FullRequest{
			Method: http.MethodGet, URL: cli.BuildURL(path), DontReadResponse: true,
		})
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		data, err := io.ReadAll(io.LimitReader(resp.Body, maxMedia+1))
		if err != nil {
			return nil, err
		}
		if len(data) > maxMedia {
			return nil, errors.New("media is too large")
		}
		return data, nil
	}
	data, err := read(mautrix.ClientURLPath{"v1", "media", "download", uri.Homeserver, uri.FileID})
	var httpErr mautrix.HTTPError
	if errors.As(err, &httpErr) && httpErr.IsStatus(http.StatusNotFound) || errors.Is(err, mautrix.MUnrecognized) {
		data, err = read(mautrix.MediaURLPath{"v3", "download", uri.Homeserver, uri.FileID})
	}
	if err != nil {
		return nil, err
	}
	if file != nil {
		if data, err = file.DecryptInPlaceReturn(data); err != nil {
			return nil, fmt.Errorf("couldn't decrypt the file: %w", err)
		}
	}
	return data, nil
}

func (c *MatrixClient) convertMessageFunc(ctx context.Context, portal *bridgev2.Portal, intent bridgev2.MatrixAPI, evt *event.Event) (*bridgev2.ConvertedMessage, error) {
	return c.convertMessage(ctx, portal, intent, evt)
}

// placeholder is the pending message stored for an event that can't be decrypted yet; its metadata
// keeps the encrypted event for a later try.
func placeholder(evt *event.Event) *bridgev2.ConvertedMessage {
	meta := &MessageMetadata{}
	if enc, _ := evt.Content.Parsed.(*event.EncryptedEventContent); enc != nil {
		meta.SessionID = enc.SessionID
	}
	meta.Encrypted, _ = json.Marshal(evt)
	return &bridgev2.ConvertedMessage{Parts: []*bridgev2.ConvertedMessagePart{{
		Type:       event.EventMessage,
		Content:    &event.MessageEventContent{MsgType: event.MsgNotice, Body: PendingBody},
		Extra:      map[string]any{UndecryptableMarker: true},
		DBMetadata: meta,
	}}}
}

// convertMessage turns a Matrix message into the message most stores: the same content, with its
// reply as a bridgev2 reply and its media copied (and decrypted) from the homeserver.
func (c *MatrixClient) convertMessage(ctx context.Context, portal *bridgev2.Portal, intent bridgev2.MatrixAPI, evt *event.Event) (*bridgev2.ConvertedMessage, error) {
	if evt.Type.Type == event.EventEncrypted.Type {
		return placeholder(evt), nil
	}
	if isPollStart(evt.Type.Type) || isPollRelation(evt.Type.Type) {
		return c.pollMessage(ctx, portal, evt), nil
	}
	src, ok := evt.Content.Parsed.(*event.MessageEventContent)
	if !ok || src == nil {
		return nil, fmt.Errorf("unexpected content %T", evt.Content.Parsed)
	}
	content := *src
	cm := &bridgev2.ConvertedMessage{}
	if reply := content.RelatesTo.GetReplyTo(); reply != "" && !content.RelatesTo.IsFallingBack {
		cm.ReplyTo = &networkid.MessageOptionalPartID{MessageID: networkid.MessageID(reply)}
	}
	if thread := content.RelatesTo.GetThreadParent(); thread != "" {
		root := networkid.MessageID(thread)
		cm.ThreadRoot = &root
		if cm.ReplyTo == nil {
			cm.ReplyTo = &networkid.MessageOptionalPartID{MessageID: root}
		}
	}
	if cm.ReplyTo != nil {
		content.RemoveReplyFallback()
		if content.Format != event.FormatHTML {
			content.Body = event.TrimReplyFallbackText(content.Body)
		}
	}
	content.RelatesTo = nil
	content.Mentions = nil
	content.NewContent = nil
	if evt.Type.Type == event.EventSticker.Type {
		content.MsgType = event.MsgImage
	}
	switch content.MsgType {
	case event.MsgImage, event.MsgVideo, event.MsgAudio, event.MsgFile:
		c.copyMedia(ctx, portal, intent, &content)
	case "":
		content.MsgType = event.MsgText
	}
	cm.Parts = []*bridgev2.ConvertedMessagePart{{Type: event.EventMessage, Content: &content}}
	return cm, nil
}

// copyMedia downloads a message's media and uploads it to most's own store; a file that can't be
// copied becomes a notice saying so.
func (c *MatrixClient) copyMedia(ctx context.Context, portal *bridgev2.Portal, intent bridgev2.MatrixAPI, content *event.MessageEventContent) {
	address := content.URL
	if content.File != nil {
		address = content.File.URL
	}
	uri, err := address.Parse()
	if err == nil && uri.IsValid() {
		var data []byte
		if data, err = c.download(ctx, uri, content.File); err == nil {
			mime := ""
			if content.Info != nil {
				mime = content.Info.MimeType
			}
			if mime == "" {
				mime = http.DetectContentType(data)
			}
			name := content.FileName
			if name == "" {
				name = content.Body
			}
			var url id.ContentURIString
			var file *event.EncryptedFileInfo
			if url, file, err = intent.UploadMedia(ctx, portal.MXID, data, name, mime); err == nil {
				content.URL, content.File = url, file
				if content.Info == nil {
					content.Info = &event.FileInfo{}
				}
				content.Info.MimeType = mime
				content.Info.Size = len(data)
				content.Info.ThumbnailURL, content.Info.ThumbnailFile, content.Info.ThumbnailInfo = "", nil, nil
				return
			}
		}
	} else if err == nil {
		err = errors.New("no media address")
	}
	c.log.Warn().Err(err).Msg("Failed to copy media from the homeserver")
	body := content.Body
	*content = event.MessageEventContent{MsgType: event.MsgNotice, Body: "Media couldn't be downloaded from the homeserver"}
	if body != "" {
		content.Body += ": " + body
	}
}

// convertEdit replaces an edited message's content.
func (c *MatrixClient) convertEdit(ctx context.Context, portal *bridgev2.Portal, intent bridgev2.MatrixAPI, existing []*database.Message, evt *event.Event) (*bridgev2.ConvertedEdit, error) {
	src, _ := evt.Content.Parsed.(*event.MessageEventContent)
	if src == nil || src.NewContent == nil || len(existing) == 0 {
		return nil, errors.New("edit without new content")
	}
	content := *src.NewContent
	content.RelatesTo, content.Mentions, content.NewContent = nil, nil, nil
	switch content.MsgType {
	case event.MsgImage, event.MsgVideo, event.MsgAudio, event.MsgFile:
		c.copyMedia(ctx, portal, intent, &content)
	}
	return &bridgev2.ConvertedEdit{ModifiedParts: []*bridgev2.ConvertedEditPart{{
		Part: existing[0], Type: event.EventMessage, Content: &content,
	}}}, nil
}

// convertLateDecrypt replaces a placeholder with the message once its key arrived; the edit is not
// shown as an edit, and the placeholder's encrypted copy is dropped.
func (c *MatrixClient) convertLateDecrypt(ctx context.Context, portal *bridgev2.Portal, intent bridgev2.MatrixAPI, existing []*database.Message, evt *event.Event) (*bridgev2.ConvertedEdit, error) {
	if len(existing) == 0 {
		return nil, errors.New("no placeholder")
	}
	if isPollStart(evt.Type.Type) {
		// An edit snapshot of the poll: its own type, with the poll as m.new_content.
		existing[0].Metadata = &MessageMetadata{}
		return &bridgev2.ConvertedEdit{ModifiedParts: []*bridgev2.ConvertedEditPart{pollEditPart(existing[0], evt.Type.Type,
			contentMap(evt), map[string]any{"com.beeper.dont_render_edited": true})}}, nil
	}
	cm, err := c.convertMessage(ctx, portal, intent, evt)
	if err != nil {
		return nil, err
	}
	existing[0].Metadata = &MessageMetadata{}
	part := cm.Parts[0]
	return &bridgev2.ConvertedEdit{ModifiedParts: []*bridgev2.ConvertedEditPart{{
		Part: existing[0], Type: part.Type, Content: part.Content, Extra: part.Extra,
		TopLevelExtra: map[string]any{"com.beeper.dont_render_edited": true},
	}}}, nil
}

// HandleMatrixMessage sends what the user typed or picked; in an encrypted room the message and its
// file are encrypted.
func (c *MatrixClient) HandleMatrixMessage(ctx context.Context, msg *bridgev2.MatrixMessage) (*bridgev2.MatrixMessageResponse, error) {
	roomID := id.RoomID(msg.Portal.ID)
	encrypted, err := c.prepareSend(ctx, roomID)
	if err != nil {
		return nil, err
	}
	in := msg.Content
	out := &event.MessageEventContent{MsgType: in.MsgType, Body: in.Body, Format: in.Format, FormattedBody: in.FormattedBody}
	switch in.MsgType {
	case event.MsgText, event.MsgNotice, event.MsgEmote:
	case event.MsgImage, event.MsgVideo, event.MsgAudio, event.MsgFile:
		if err = c.uploadFile(ctx, in, out, encrypted); err != nil {
			return nil, err
		}
	case event.MsgLocation:
		if _, _, ok := parseGeo(in.GeoURI); !ok {
			return nil, fmt.Errorf("%w: not a valid location", bridgev2.ErrUnsupportedMessageType)
		}
		out.GeoURI = in.GeoURI
	default:
		return nil, fmt.Errorf("%w: Matrix can't send %s messages", bridgev2.ErrUnsupportedMessageType, in.MsgType)
	}
	if msg.ReplyTo != nil {
		out.RelatesTo = (&event.RelatesTo{}).SetReplyTo(id.EventID(msg.ReplyTo.ID))
	}
	resp, err := c.cli.SendMessageEvent(ctx, roomID, event.EventMessage, out)
	if err != nil {
		return nil, sendError(ctx, err)
	}
	return &bridgev2.MatrixMessageResponse{DB: &database.Message{
		ID: networkid.MessageID(resp.EventID), SenderID: GhostID(c.ownID()), Timestamp: time.Now(),
	}}, nil
}

// uploadFile uploads a file the user picked, encrypted when the room is.
func (c *MatrixClient) uploadFile(ctx context.Context, in, out *event.MessageEventContent, encrypted bool) error {
	data, err := c.mc.br.Bot.DownloadMedia(ctx, in.URL, in.File)
	if err != nil {
		return fmt.Errorf("couldn't read the file: %w", err)
	}
	if len(data) > maxMedia {
		return errors.New("the file is larger than 100 MB")
	}
	mime := ""
	if in.Info != nil {
		mime = in.Info.MimeType
	}
	if mime == "" {
		mime = http.DetectContentType(data)
	}
	name := in.FileName
	if name == "" {
		name = in.Body
	}
	uploadType := mime
	var file *attachment.EncryptedFile
	if encrypted {
		file = attachment.NewEncryptedFile()
		file.EncryptInPlace(data)
		uploadType = "application/octet-stream"
	}
	up, err := c.cli.UploadMedia(ctx, mautrix.ReqUploadMedia{ContentBytes: data, ContentType: uploadType, FileName: name})
	if err != nil {
		return fmt.Errorf("the homeserver refused the file: %w", err)
	}
	if file != nil {
		out.File = &event.EncryptedFileInfo{EncryptedFile: *file, URL: up.ContentURI.CUString()}
	} else {
		out.URL = up.ContentURI.CUString()
	}
	out.FileName = in.FileName
	out.Info = &event.FileInfo{MimeType: mime, Size: len(data)}
	if in.Info != nil {
		out.Info.Width, out.Info.Height, out.Info.Duration = in.Info.Width, in.Info.Height, in.Info.Duration
	}
	return nil
}

// HandleMatrixEdit sends an edit of the user's own message (m.replace).
func (c *MatrixClient) HandleMatrixEdit(ctx context.Context, msg *bridgev2.MatrixEdit) error {
	roomID := id.RoomID(msg.Portal.ID)
	if _, err := c.prepareSend(ctx, roomID); err != nil {
		return err
	}
	in := msg.Content
	out := &event.MessageEventContent{MsgType: in.MsgType, Body: in.Body, Format: in.Format, FormattedBody: in.FormattedBody}
	if out.MsgType == "" {
		out.MsgType = event.MsgText
	}
	out.SetEdit(id.EventID(msg.EditTarget.ID))
	_, err := c.cli.SendMessageEvent(ctx, roomID, event.EventMessage, out)
	return sendError(ctx, err)
}

// errCantPost is a message the room's power levels refuse (matrix.md "Messages").
var errCantPost = errors.New("you can't post in this room: its admins don't allow you to send messages")

// sendError is what the user sees for a message the homeserver refused; the server's own words go
// to the log.
func sendError(ctx context.Context, err error) error {
	if errors.Is(err, mautrix.MForbidden) {
		zerolog.Ctx(ctx).Debug().Err(err).Msg("The homeserver refused the message")
		return errCantPost
	}
	return err
}

func (c *MatrixClient) PreHandleMatrixReaction(ctx context.Context, msg *bridgev2.MatrixReaction) (bridgev2.MatrixReactionPreResponse, error) {
	key := msg.Content.RelatesTo.Key
	return bridgev2.MatrixReactionPreResponse{SenderID: GhostID(c.ownID()), EmojiID: networkid.EmojiID(key), Emoji: key}, nil
}

func (c *MatrixClient) HandleMatrixReaction(ctx context.Context, msg *bridgev2.MatrixReaction) (*database.Reaction, error) {
	resp, err := c.cli.SendReaction(ctx, id.RoomID(msg.Portal.ID), id.EventID(msg.TargetMessage.ID), msg.Content.RelatesTo.Key)
	if err != nil {
		return nil, err
	}
	return &database.Reaction{Metadata: &ReactionMetadata{EventID: resp.EventID}}, nil
}

func (c *MatrixClient) HandleMatrixReactionRemove(ctx context.Context, msg *bridgev2.MatrixReactionRemove) error {
	meta, _ := msg.TargetReaction.Metadata.(*ReactionMetadata)
	if meta == nil || meta.EventID == "" {
		return errors.New("the reaction's Matrix event is unknown")
	}
	_, err := c.cli.RedactEvent(ctx, id.RoomID(msg.Portal.ID), meta.EventID)
	return err
}

func (c *MatrixClient) HandleMatrixMessageRemove(ctx context.Context, msg *bridgev2.MatrixMessageRemove) error {
	_, err := c.cli.RedactEvent(ctx, id.RoomID(msg.Portal.ID), id.EventID(msg.TargetMessage.ID))
	return err
}

// HandleMatrixReadReceipt marks the chat read: a public receipt, or a private one with Private read
// receipts on, and the read marker (matrix.md "Messages").
func (c *MatrixClient) HandleMatrixReadReceipt(ctx context.Context, msg *bridgev2.MatrixReadReceipt) error {
	target := msg.ExactMessage
	if target == nil {
		var err error
		target, err = c.mc.br.DB.Message.GetLastPartAtOrBeforeTime(ctx, msg.Portal.PortalKey, msg.ReadUpTo)
		if err != nil || target == nil {
			return err
		}
	}
	evtID := id.EventID(target.ID)
	markers := &mautrix.ReqSetReadMarkers{FullyRead: evtID}
	if c.mc.PrivateReceipts {
		markers.ReadPrivate = evtID
	} else {
		markers.Read = evtID
	}
	return c.cli.SetReadMarkers(ctx, id.RoomID(msg.Portal.ID), markers)
}

func (c *MatrixClient) HandleMatrixTyping(ctx context.Context, msg *bridgev2.MatrixTyping) error {
	if msg.Type != bridgev2.TypingTypeText {
		return nil
	}
	_, err := c.cli.UserTyping(ctx, id.RoomID(msg.Portal.ID), msg.IsTyping, 20*time.Second)
	return err
}
