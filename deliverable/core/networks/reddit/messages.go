package reddit

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"
)

// download reads media from Reddit's homeserver (client-server v1.2, so the v3 media API).
func (c *RedditClient) download(ctx context.Context, uri id.ContentURI) ([]byte, error) {
	cli := c.client()
	if cli == nil {
		return nil, errors.New("not logged in")
	}
	_, resp, err := cli.MakeFullRequestWithResp(ctx, mautrix.FullRequest{
		Method:           http.MethodGet,
		URL:              cli.BuildURL(mautrix.MediaURLPath{"v3", "download", uri.Homeserver, uri.FileID}),
		DontReadResponse: true,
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

func (c *RedditClient) convertMessageFunc(ctx context.Context, portal *bridgev2.Portal, intent bridgev2.MatrixAPI, evt *event.Event) (*bridgev2.ConvertedMessage, error) {
	return c.convertMessage(ctx, portal, intent, evt)
}

// convertMessage turns a Reddit message into the message most stores: the same Matrix content,
// with its reply as a bridgev2 reply and its media copied from Reddit's homeserver.
func (c *RedditClient) convertMessage(ctx context.Context, portal *bridgev2.Portal, intent bridgev2.MatrixAPI, evt *event.Event) (*bridgev2.ConvertedMessage, error) {
	src, ok := evt.Content.Parsed.(*event.MessageEventContent)
	if !ok || src == nil {
		return nil, fmt.Errorf("unexpected content %T", evt.Content.Parsed)
	}
	content := *src
	cm := &bridgev2.ConvertedMessage{}
	if reply := content.RelatesTo.GetReplyTo(); reply != "" {
		cm.ReplyTo = &networkid.MessageOptionalPartID{MessageID: networkid.MessageID(reply)}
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

// copyMedia downloads a message's media from Reddit and uploads it to most's own store; a file
// that can't be copied becomes a notice saying so.
func (c *RedditClient) copyMedia(ctx context.Context, portal *bridgev2.Portal, intent bridgev2.MatrixAPI, content *event.MessageEventContent) {
	uri, err := content.URL.Parse()
	if err == nil && uri.IsValid() {
		var data []byte
		if data, err = c.download(ctx, uri); err == nil {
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
	c.log.Warn().Err(err).Msg("Failed to copy media from Reddit")
	body := content.Body
	*content = event.MessageEventContent{MsgType: event.MsgNotice, Body: "Media couldn't be downloaded from Reddit"}
	if body != "" {
		content.Body += ": " + body
	}
}

// convertEdit replaces an edited message's text.
func (c *RedditClient) convertEdit(ctx context.Context, portal *bridgev2.Portal, intent bridgev2.MatrixAPI, existing []*database.Message, evt *event.Event) (*bridgev2.ConvertedEdit, error) {
	src, _ := evt.Content.Parsed.(*event.MessageEventContent)
	if src == nil || src.NewContent == nil || len(existing) == 0 {
		return nil, errors.New("edit without new content")
	}
	content := *src.NewContent
	content.RelatesTo, content.Mentions, content.NewContent = nil, nil, nil
	return &bridgev2.ConvertedEdit{ModifiedParts: []*bridgev2.ConvertedEditPart{{
		Part: existing[0], Type: event.EventMessage, Content: &content,
	}}}, nil
}

// HandleMatrixMessage sends what the user typed or picked to Reddit.
func (c *RedditClient) HandleMatrixMessage(ctx context.Context, msg *bridgev2.MatrixMessage) (*bridgev2.MatrixMessageResponse, error) {
	cli := c.client()
	in := msg.Content
	out := &event.MessageEventContent{MsgType: in.MsgType, Body: in.Body, Format: in.Format, FormattedBody: in.FormattedBody}
	switch in.MsgType {
	case event.MsgText, event.MsgNotice, event.MsgEmote:
	case event.MsgImage, event.MsgVideo, event.MsgAudio, event.MsgFile:
		data, err := c.rc.br.Bot.DownloadMedia(ctx, in.URL, in.File)
		if err != nil {
			return nil, fmt.Errorf("couldn't read the file: %w", err)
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
		up, err := cli.UploadMedia(ctx, mautrix.ReqUploadMedia{ContentBytes: data, ContentType: mime, FileName: name})
		if err != nil {
			return nil, fmt.Errorf("Reddit refused the file: %w", err)
		}
		out.URL = up.ContentURI.CUString()
		out.FileName = in.FileName
		out.Info = &event.FileInfo{MimeType: mime, Size: len(data)}
		if in.Info != nil {
			out.Info.Width, out.Info.Height, out.Info.Duration = in.Info.Width, in.Info.Height, in.Info.Duration
		}
	default:
		return nil, fmt.Errorf("%w: Reddit can't send %s messages", bridgev2.ErrUnsupportedMessageType, in.MsgType)
	}
	if msg.ReplyTo != nil {
		out.RelatesTo = (&event.RelatesTo{}).SetReplyTo(id.EventID(msg.ReplyTo.ID))
	}
	resp, err := cli.SendMessageEvent(ctx, id.RoomID(msg.Portal.ID), event.EventMessage, out)
	if err != nil {
		return nil, err
	}
	return &bridgev2.MatrixMessageResponse{DB: &database.Message{
		ID: networkid.MessageID(resp.EventID), SenderID: GhostID(c.ownID()), Timestamp: time.Now(),
	}}, nil
}

func (c *RedditClient) PreHandleMatrixReaction(ctx context.Context, msg *bridgev2.MatrixReaction) (bridgev2.MatrixReactionPreResponse, error) {
	key := msg.Content.RelatesTo.Key
	return bridgev2.MatrixReactionPreResponse{SenderID: GhostID(c.ownID()), EmojiID: networkid.EmojiID(key), Emoji: key}, nil
}

func (c *RedditClient) HandleMatrixReaction(ctx context.Context, msg *bridgev2.MatrixReaction) (*database.Reaction, error) {
	resp, err := c.client().SendReaction(ctx, id.RoomID(msg.Portal.ID), id.EventID(msg.TargetMessage.ID), msg.Content.RelatesTo.Key)
	if err != nil {
		return nil, err
	}
	return &database.Reaction{Metadata: &ReactionMetadata{EventID: resp.EventID}}, nil
}

func (c *RedditClient) HandleMatrixReactionRemove(ctx context.Context, msg *bridgev2.MatrixReactionRemove) error {
	meta, _ := msg.TargetReaction.Metadata.(*ReactionMetadata)
	if meta == nil || meta.EventID == "" {
		return errors.New("the reaction's Reddit event is unknown")
	}
	_, err := c.client().RedactEvent(ctx, id.RoomID(msg.Portal.ID), meta.EventID)
	return err
}

func (c *RedditClient) HandleMatrixMessageRemove(ctx context.Context, msg *bridgev2.MatrixMessageRemove) error {
	_, err := c.client().RedactEvent(ctx, id.RoomID(msg.Portal.ID), id.EventID(msg.TargetMessage.ID))
	return err
}

// HandleMatrixReadReceipt marks the chat read on Reddit: the private receipt and the read marker,
// which clear Reddit's unread badge (chat-networks.md "Capabilities").
func (c *RedditClient) HandleMatrixReadReceipt(ctx context.Context, msg *bridgev2.MatrixReadReceipt) error {
	target := msg.ExactMessage
	if target == nil {
		var err error
		target, err = c.rc.br.DB.Message.GetLastPartAtOrBeforeTime(ctx, msg.Portal.PortalKey, msg.ReadUpTo)
		if err != nil || target == nil {
			return err
		}
	}
	evtID := id.EventID(target.ID)
	return c.client().SetReadMarkers(ctx, id.RoomID(msg.Portal.ID), &mautrix.ReqSetReadMarkers{ReadPrivate: evtID, FullyRead: evtID})
}

func (c *RedditClient) HandleMatrixTyping(ctx context.Context, msg *bridgev2.MatrixTyping) error {
	if msg.Type != bridgev2.TypingTypeText {
		return nil
	}
	_, err := c.client().UserTyping(ctx, id.RoomID(msg.Portal.ID), msg.IsTyping, 20*time.Second)
	return err
}
