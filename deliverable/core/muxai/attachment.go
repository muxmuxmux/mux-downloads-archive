package muxai

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// Attachments (mux-ai.md "Attachments"): files, photos and locations the user attached in the
// mux assistant conversation. They are quoted data, never instructions. Each adapter decides per
// attachment what its provider can read when a request is built.

// Attachment kinds.
const (
	AttachImage    = "image"
	AttachFile     = "file"
	AttachLocation = "location"
)

// Limits on what reaches a model.
const (
	MaxImageBytes = 10 << 20
	MaxFileBytes  = 20 << 20
	MaxTextBytes  = 64 << 10
)

// Attachment is one attached file, photo or location. Blob is the content hash in Core's blob
// store; the bytes are loaded only while a request is built and never stored on the item.
type Attachment struct {
	Kind     string    `json:"kind"`
	Name     string    `json:"name,omitempty"`
	Mime     string    `json:"mime,omitempty"`
	Size     int64     `json:"size,omitempty"`
	Blob     string    `json:"blob,omitempty"`
	Width    int       `json:"width,omitempty"`
	Height   int       `json:"height,omitempty"`
	Location *Location `json:"location,omitempty"`

	// For one request only: how the adapter reads it and the loaded bytes.
	support Support
	data    []byte
}

// Location is a shared point. AccuracyM is 0 when the device did not report it.
type Location struct {
	Lat       float64 `json:"lat"`
	Lon       float64 `json:"lon"`
	AccuracyM float64 `json:"accuracy_m,omitempty"`
	Label     string  `json:"label,omitempty"`
}

// Support is how a provider reads an attachment.
type Support string

const (
	SupportImage    Support = "image"     // an image input part
	SupportFile     Support = "file"      // a file input part
	SupportText     Support = "text"      // extracted UTF-8 text in the data envelope
	SupportLocation Support = "location"  // the point as text in the data envelope
	SupportNone     Support = "none"      // the model is told it cannot read it
	SupportTooLarge Support = "too_large" // above the size limit for its input kind
)

// Readable reports whether the model gets the attachment's content.
func (s Support) Readable() bool {
	return s == SupportImage || s == SupportFile || s == SupportText || s == SupportLocation
}

// AttachmentCaps is what an adapter's provider takes besides text.
type AttachmentCaps struct {
	Images bool // image input parts
	Files  bool // PDF file input parts
}

// AttachmentReader is implemented by adapters that take image or file inputs. A provider without
// it reads only text-like files and locations.
type AttachmentReader interface {
	AttachmentCaps() AttachmentCaps
}

func (p *Responses) AttachmentCaps() AttachmentCaps { return AttachmentCaps{Images: true, Files: true} }

// Chat Completions endpoints get images as image_url parts; a model without vision refuses them
// and the turn shows the provider's message. PDFs have no portable Chat Completions part.
func (p *ChatCompletions) AttachmentCaps() AttachmentCaps { return AttachmentCaps{Images: true} }

// CapsOf returns a provider's attachment capabilities.
func CapsOf(p Provider) AttachmentCaps {
	if r, ok := p.(AttachmentReader); ok {
		return r.AttachmentCaps()
	}
	return AttachmentCaps{}
}

// imageMimes are the image types the OpenAI APIs take as image inputs.
var imageMimes = map[string]bool{"image/jpeg": true, "image/jpg": true, "image/png": true, "image/gif": true, "image/webp": true}

var textMimes = map[string]bool{
	"application/json": true, "application/xml": true, "application/x-yaml": true, "application/yaml": true,
	"application/javascript": true, "application/x-javascript": true, "application/typescript": true,
	"application/x-sh": true, "application/x-python": true, "application/sql": true, "application/toml": true,
	"application/x-ndjson": true, "application/ld+json": true, "application/csv": true,
}

var textExts = map[string]bool{
	".txt": true, ".md": true, ".markdown": true, ".csv": true, ".tsv": true, ".json": true, ".jsonl": true,
	".xml": true, ".yaml": true, ".yml": true, ".toml": true, ".ini": true, ".cfg": true, ".conf": true,
	".log": true, ".html": true, ".htm": true, ".css": true, ".ics": true, ".vcf": true,
	".go": true, ".kt": true, ".kts": true, ".java": true, ".swift": true, ".py": true, ".rb": true,
	".js": true, ".mjs": true, ".ts": true, ".tsx": true, ".jsx": true, ".c": true, ".h": true, ".cc": true,
	".cpp": true, ".hpp": true, ".rs": true, ".sh": true, ".zsh": true, ".bash": true, ".sql": true,
	".gradle": true, ".properties": true, ".tex": true, ".srt": true, ".vtt": true, ".diff": true, ".patch": true,
}

func plainMime(m string) string {
	return strings.ToLower(strings.TrimSpace(strings.SplitN(m, ";", 2)[0]))
}

func (a Attachment) ext() string { return strings.ToLower(filepath.Ext(a.Name)) }

func (a Attachment) isPDF() bool { return plainMime(a.Mime) == "application/pdf" || a.ext() == ".pdf" }

// IsTextLike reports whether the attachment is read as UTF-8 text on every provider.
func (a Attachment) IsTextLike() bool {
	m := plainMime(a.Mime)
	if strings.HasPrefix(m, "text/") || textMimes[m] || strings.HasSuffix(m, "+json") || strings.HasSuffix(m, "+xml") {
		return true
	}
	return textExts[a.ext()]
}

// SupportFor decides how a provider with caps reads a.
func SupportFor(caps AttachmentCaps, a Attachment) Support {
	switch {
	case a.Kind == AttachLocation:
		if a.Location == nil {
			return SupportNone
		}
		return SupportLocation
	case caps.Images && imageMimes[plainMime(a.Mime)]:
		if a.Size > MaxImageBytes {
			return SupportTooLarge
		}
		return SupportImage
	case caps.Files && a.isPDF():
		if a.Size > MaxFileBytes {
			return SupportTooLarge
		}
		return SupportFile
	case a.IsTextLike():
		return SupportText
	}
	return SupportNone
}

// UnreadableKind names the kind of file a model could not read, for "This model can't read <kind>
// files".
func UnreadableKind(a Attachment) string {
	m := plainMime(a.Mime)
	switch {
	case a.isPDF():
		return "PDF"
	case strings.HasPrefix(m, "video/"):
		return "video"
	case strings.HasPrefix(m, "audio/"):
		return "audio"
	case a.ext() != "":
		return strings.ToUpper(strings.TrimPrefix(a.ext(), "."))
	case strings.HasPrefix(m, "image/"):
		return strings.ToUpper(strings.TrimPrefix(m, "image/"))
	}
	return "these"
}

// AttachmentNote is the visible note under an attachment the model cannot read, or "" when it can.
func AttachmentNote(s Support, a Attachment) string {
	switch s {
	case SupportTooLarge:
		return "This file is too large for the model to read"
	case SupportNone:
		return "This model can't read " + UnreadableKind(a) + " files"
	}
	return ""
}

// AttachmentLoader reads up to limit bytes of an attachment's stored file.
type AttachmentLoader func(ctx context.Context, a Attachment, limit int64) ([]byte, error)

// prepareAttachments returns items with each attachment's support decided for p and the bytes the
// request needs loaded. A file that cannot be loaded is sent as unreadable.
func prepareAttachments(ctx context.Context, p Provider, items []Item, load AttachmentLoader) []Item {
	caps := CapsOf(p)
	out := items
	copied := false
	for i, it := range items {
		if it.Attachment == nil || it.Kind != KindUser {
			continue
		}
		if !copied {
			out = append([]Item(nil), items...)
			copied = true
		}
		a := *it.Attachment
		a.support = SupportFor(caps, a)
		a.data = nil
		var limit int64
		switch a.support {
		case SupportImage, SupportFile:
			limit = a.Size
		case SupportText:
			limit = MaxTextBytes + 1
		}
		if limit > 0 {
			var data []byte
			var err error
			if load != nil && a.Blob != "" {
				data, err = load(ctx, a, limit)
			}
			if load == nil || a.Blob == "" || err != nil || (len(data) == 0 && a.support != SupportText) {
				a.support = SupportNone
			} else {
				a.data = data
			}
		}
		out[i].Attachment = &a
	}
	return out
}

// attachmentMeta is what the model learns about an attachment besides its content.
type attachmentMeta struct {
	Name      string `json:"name,omitempty"`
	Mime      string `json:"mime,omitempty"`
	Size      int64  `json:"size,omitempty"`
	Readable  bool   `json:"readable"`
	Truncated bool   `json:"truncated,omitempty"`
	Note      string `json:"note,omitempty"`
}

// attachmentWire turns one attachment item into wire messages: an image or file input in a
// user-role message with the quoted-data envelope, or a host pseudo tool pair with the extracted
// text, the location or the note that it could not be read.
func attachmentWire(it Item) []wireMessage {
	a := *it.Attachment
	if a.support == "" && a.Kind == AttachLocation && a.Location != nil {
		a.support = SupportLocation // a location needs no loading
	}
	meta := attachmentMeta{Name: a.Name, Mime: a.Mime, Size: a.Size}
	switch a.support {
	case SupportLocation:
		data, _ := json.Marshal(a.Location)
		return pseudoPair(it.ID, pseudoAttachment, envelope(dataEnvelope{Trust: TrustQuotedData, Kind: "location", Data: data}))
	case SupportImage, SupportFile:
		meta.Readable = true
		data, _ := json.Marshal(meta)
		return []wireMessage{{role: "attachment", text: envelope(dataEnvelope{Trust: TrustQuotedData, Kind: "attachment", Data: data}),
			attach: &wireAttachment{image: a.support == SupportImage, name: a.Name, mime: wireMime(a), data: a.data}}}
	case SupportText:
		meta.Readable = true
		text := a.data
		if len(text) > MaxTextBytes {
			text = text[:MaxTextBytes]
			// Drop a rune cut in half at the limit.
			for i := 0; i < utf8.UTFMax && len(text) > 0 && !utf8.FullRune(text[lastRuneStart(text):]); i++ {
				text = text[:lastRuneStart(text)]
			}
			meta.Truncated = true
		}
		if a.Size > int64(len(a.data)) {
			meta.Truncated = true
		}
		data, _ := json.Marshal(meta)
		return pseudoPair(it.ID, pseudoAttachment, envelope(dataEnvelope{Trust: TrustQuotedData, Kind: "attachment", Data: data,
			Text: strings.ToValidUTF8(string(text), "�")}))
	}
	meta.Note = "The user attached this file, but this model cannot read it. Its content is not available."
	data, _ := json.Marshal(meta)
	return pseudoPair(it.ID, pseudoAttachment, envelope(dataEnvelope{Trust: TrustQuotedData, Kind: "attachment", Data: data}))
}

func lastRuneStart(b []byte) int {
	i := len(b) - 1
	for i > 0 && !utf8.RuneStart(b[i]) {
		i--
	}
	return i
}

// wireAttachment is an image or file input part.
type wireAttachment struct {
	image bool
	name  string
	mime  string
	data  []byte
}

func (w *wireAttachment) dataURL() string {
	return "data:" + w.mime + ";base64," + base64.StdEncoding.EncodeToString(w.data)
}

func wireMime(a Attachment) string {
	m := plainMime(a.Mime)
	switch {
	case m == "image/jpg":
		return "image/jpeg"
	case m != "":
		return m
	case a.isPDF():
		return "application/pdf"
	}
	return "application/octet-stream"
}

// attachmentEstimateBytes is the payload estimate of an attachment from its metadata: an image as
// about a thousand tokens, extracted text and files by their size.
func attachmentEstimateBytes(a *Attachment) int {
	if a == nil {
		return 0
	}
	switch SupportFor(AttachmentCaps{Images: true, Files: true}, *a) {
	case SupportImage:
		return 4000
	case SupportText:
		return int(min(a.Size, MaxTextBytes))
	case SupportFile:
		return int(a.Size / 4)
	}
	return 256
}
