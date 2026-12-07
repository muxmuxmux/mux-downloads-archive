package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"os"
	"path/filepath"
	"strings"

	"most/core/muxai"
	"most/core/store"
)

// Attachments in the mux assistant conversation (mux-ai.md "Attachments"): photos, files and
// locations the user picks in the composer. Each is stored as the user's quoted data; a caption
// is the user's instruction and starts a turn. Nothing is attached automatically.

// muxAIMedia is what the mux assistant composer offers: photos and files of any type, and a
// one-time location. No voice notes, stickers, GIFs or live location.
func muxAIMedia() *MediaFeatures {
	kind := func() *MediaKind { return &MediaKind{MimeTypes: map[string]int{}, Caption: true} }
	return &MediaFeatures{Kinds: map[string]*MediaKind{"image": kind(), "file": kind()}, Location: true}
}

func (c *Core) muxAIBusy() bool {
	c.muxai.mu.Lock()
	defer c.muxai.mu.Unlock()
	return c.muxai.running != nil
}

// muxAIAttach stores a picked photo or file as an attachment.
func (c *Core) muxAIAttach(conv *store.Conversation, p *mediaParams) (*store.Item, error) {
	if p.Kind != muxai.AttachImage && p.Kind != muxai.AttachFile {
		return nil, fmt.Errorf("mux takes photos and files, not %s", kindLabel(p.Kind))
	}
	st, err := os.Stat(p.Path)
	if err != nil {
		return nil, fmt.Errorf("the file cannot be read: %w", err)
	} else if !st.Mode().IsRegular() || st.Size() == 0 {
		return nil, errors.New("the file is empty")
	}
	if c.blobs == nil {
		return nil, errors.New("files cannot be stored on this device")
	}
	name := strings.TrimSpace(p.Name)
	if name == "" {
		name = filepath.Base(p.Path)
	}
	mt := strings.TrimSpace(p.Mime)
	if mt == "" {
		mt = mime.TypeByExtension(filepath.Ext(name))
	}
	att := &muxai.Attachment{Kind: p.Kind, Name: name, Mime: mt, Size: st.Size(), Width: p.Width, Height: p.Height}
	return c.muxAIStoreAttachment(conv, chatSendProfile(p.ProfileID), att, p.Caption, func() error {
		hash, err := c.copyIntoBlobs(p.Path)
		att.Blob = hash
		return err
	})
}

// muxAILocation stores a shared point as an attachment.
func (c *Core) muxAILocation(conv *store.Conversation, profileID string, loc muxai.Location) (*store.Item, error) {
	att := &muxai.Attachment{Kind: muxai.AttachLocation, Name: loc.Label, Location: &loc}
	return c.muxAIStoreAttachment(conv, profileID, att, "", nil)
}

// muxAIStoreAttachment checks the conversation, stores the attachment (after persist copies its
// file), adds the visible note when the selected account's model cannot read it, then submits a
// non-empty caption as the user's instruction.
func (c *Core) muxAIStoreAttachment(conv *store.Conversation, profileID string, att *muxai.Attachment, caption string,
	persist func() error) (*store.Item, error) {
	if err := c.chatSendAccess(conv, profileID); err != nil {
		return nil, err
	}
	h, err := c.muxAIHistory()
	if err != nil {
		return nil, err
	}
	if conv.ID != h.ConvID {
		return nil, errors.New("not the mux assistant conversation")
	}
	if c.muxAIBusy() {
		return nil, errors.New("mux is still replying; stop it or wait")
	}
	caption = strings.TrimSpace(caption)
	if caption != "" {
		// Nothing is stored when the caption's turn could not start.
		if _, _, _, err := c.muxAISelected(); err != nil {
			return nil, err
		}
	}
	_, provider, selErr := c.muxAISelectedAdapter()
	if persist != nil {
		if err := persist(); err != nil {
			return nil, err
		}
	}
	it := muxai.Item{ID: "u_" + newMuxAIRandom(), Kind: muxai.KindUser, Trust: muxai.TrustQuotedData, Attachment: att}
	if err := h.Append(c.ctx, it); err != nil {
		return nil, err
	}
	stored, err := c.muxAIStoredItem(it.ID)
	if err != nil {
		return nil, err
	}
	if selErr == nil {
		if note := muxai.AttachmentNote(muxai.SupportFor(muxai.CapsOf(provider), *att), *att); note != "" {
			card := muxai.Item{ID: "note_" + newMuxAIRandom(), Kind: muxai.KindCard, Trust: muxai.TrustHostCard, Text: note}
			card.Result, _ = json.Marshal(map[string]string{"card": "attachment_note", "attachment": it.ID})
			if err := h.Append(c.ctx, card); err != nil {
				return nil, err
			}
		}
	}
	if caption != "" {
		if _, err := c.muxAISubmit(conv, profileID, caption); err != nil {
			return stored, err
		}
	}
	return stored, nil
}

// muxAILoadAttachment reads up to limit bytes of an attachment's stored file for one request.
func (c *Core) muxAILoadAttachment(_ context.Context, a muxai.Attachment, limit int64) ([]byte, error) {
	if c.blobs == nil || a.Blob == "" {
		return nil, errors.New("the file is not stored")
	}
	path, err := c.blobs.PathFor(c.blobs.URI(a.Blob))
	if err != nil {
		return nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, limit))
}
