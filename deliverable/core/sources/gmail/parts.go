package gmail

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/emersion/go-message"
)

// AttachmentPart is one attachment with its IMAP part number (email.md, Attachments).
type AttachmentPart struct {
	Part      string `json:"part"`
	Name      string `json:"name,omitempty"`
	Type      string `json:"type"`
	Size      int64  `json:"size"`
	ContentID string `json:"content_id,omitempty"`
}

// ErrTooLarge is returned for an attachment over the download limit.
var ErrTooLarge = errors.New("the attachment is too large to open here")

// walkParts calls fn for every leaf part with its IMAP part number ("1", "2.1", …).
func walkParts(raw []byte, fn func(part string, e *message.Entity) error) error {
	top, err := message.Read(bytes.NewReader(raw))
	if top == nil {
		return err
	}
	var walk func(e *message.Entity, path []int) error
	walk = func(e *message.Entity, path []int) error {
		if mr := e.MultipartReader(); mr != nil {
			for i := 1; ; i++ {
				p, err := mr.NextPart()
				if errors.Is(err, io.EOF) {
					return nil
				} else if err != nil {
					return nil // a truncated or malformed tail: keep what was read
				}
				if err = walk(p, append(append([]int(nil), path...), i)); err != nil {
					return err
				}
			}
		}
		if len(path) == 0 {
			path = []int{1} // the body of a single-part message is part 1
		}
		parts := make([]string, len(path))
		for i, n := range path {
			parts[i] = strconv.Itoa(n)
		}
		return fn(strings.Join(parts, "."), e)
	}
	return walk(top, nil)
}

// ListAttachments lists a message's attachments. Text bodies are not attachments, and neither are
// images the HTML shows through cid: unless the message marks them as attachments.
func ListAttachments(raw []byte, html string) []AttachmentPart {
	out := []AttachmentPart{}
	_ = walkParts(raw, func(part string, e *message.Entity) error {
		ct, ctParams, _ := e.Header.ContentType()
		ct = strings.ToLower(ct)
		disp, dispParams, _ := e.Header.ContentDisposition()
		disp = strings.ToLower(disp)
		name := dispParams["filename"]
		if name == "" {
			name = ctParams["name"]
		}
		cid := strings.Trim(strings.TrimSpace(e.Header.Get("Content-Id")), "<>")
		if disp != "attachment" {
			if name == "" && (ct == "" || strings.HasPrefix(ct, "text/") || strings.HasPrefix(ct, "multipart/")) {
				return nil // a body part
			}
			if cid != "" && strings.Contains(html, "cid:"+cid) {
				return nil // shown inline in the HTML
			}
		}
		n, _ := io.Copy(io.Discard, e.Body)
		if ct == "" {
			ct = "application/octet-stream"
		}
		out = append(out, AttachmentPart{Part: part, Name: name, Type: ct, Size: n, ContentID: cid})
		return nil
	})
	return out
}

// errFound stops the walk once the part was written.
var errFound = errors.New("found")

// ExtractPart writes one part's decoded content from the raw message, up to limit bytes.
func ExtractPart(raw []byte, part string, w io.Writer, limit int64) error {
	err := walkParts(raw, func(p string, e *message.Entity) error {
		if p != part {
			return nil
		}
		if err := copyLimited(w, e.Body, limit); err != nil {
			return err
		}
		return errFound
	})
	if errors.Is(err, errFound) {
		return nil
	} else if err != nil {
		return err
	}
	return fmt.Errorf("the email has no part %s", part)
}

// DecodePart decodes a part fetched on its own: its MIME header and its still-encoded body.
func DecodePart(mimeHeader []byte, body io.Reader, w io.Writer, limit int64) error {
	if len(bytes.TrimSpace(mimeHeader)) == 0 {
		mimeHeader = []byte("Content-Type: application/octet-stream\r\n")
	}
	if !bytes.HasSuffix(mimeHeader, []byte("\r\n\r\n")) {
		mimeHeader = append(bytes.TrimRight(mimeHeader, "\r\n"), "\r\n\r\n"...)
	}
	e, err := message.Read(io.MultiReader(bytes.NewReader(mimeHeader), body))
	if e == nil {
		return err
	}
	return copyLimited(w, e.Body, limit)
}

func copyLimited(w io.Writer, r io.Reader, limit int64) error {
	n, err := io.Copy(w, io.LimitReader(r, limit+1))
	if err != nil {
		return err
	}
	if n > limit {
		return ErrTooLarge
	}
	return nil
}
