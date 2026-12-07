package gmail

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/client"
)

// AttachmentSource is the exact native mailbox and UID generation used to read the original.
type AttachmentSource struct {
	Mailbox     string `json:"mailbox"`
	UID         uint32 `json:"uid"`
	UIDValidity uint32 `json:"uid_validity"`
}

// FetchStoredPart uses the attachment's saved mailbox, independent of the Inbox UID used by
// thread actions. Only old rows may use the historical All Mail/Inbox route.
func (a *Account) FetchStoredPart(ctx context.Context, payload *Payload, part string, w io.Writer, limit int64) error {
	if payload == nil {
		return errors.New("the attachment has no saved email")
	}
	var wireSize int64
	if payload.CompactMIME {
		found := false
		for _, descriptor := range payload.Attachments {
			if descriptor.Deferred && descriptor.Part == part {
				found, wireSize = true, descriptor.WireSize
				break
			}
		}
		if !found {
			return errors.New("the original attachment section is unavailable")
		}
	}
	if src := payload.AttachmentSource; src != nil {
		if src.UID == 0 || src.UIDValidity == 0 || src.Mailbox == "" || len(src.Mailbox) > 1024 ||
			strings.ContainsAny(src.Mailbox, "\r\n\x00") {
			return errors.New("the attachment has no verified mailbox location")
		}
		return a.fetchPart(ctx, *src, part, w, limit, wireSize)
	}
	if payload.CompactMIME {
		return errors.New("the attachment has no verified mailbox location")
	}
	return a.FetchPart(ctx, payload.UID, payload.UIDValidity, part, w, limit)
}

// FetchPart downloads the part of a legacy email stored with only the default mailbox UID.
func (a *Account) FetchPart(ctx context.Context, uid, validity uint32, part string, w io.Writer, limit int64) error {
	return a.fetchPart(ctx, AttachmentSource{UID: uid, UIDValidity: validity}, part, w, limit, 0)
}

func (a *Account) fetchPart(ctx context.Context, source AttachmentSource, part string, w io.Writer, limit, wireSize int64) error {
	if a.opts.Provider.Network == POP3Network {
		return errors.New("this attachment is not in the locally cached POP3 message")
	}
	if source.UID == 0 {
		return errors.New("this email is not on the server yet")
	}
	path := partPath(part)
	if path == nil {
		return errors.New("invalid attachment section")
	}
	if limit < 0 || limit > (math.MaxInt32-4096)/4 || wireSize > encodedAttachmentLimit(limit, "") {
		return ErrTooLarge
	}
	c, err := dialAccountIMAP(ctx, a.opts)
	if err != nil {
		return fmt.Errorf("could not reach %s: %w", a.opts.Provider.Name, err)
	}
	defer func() { _ = c.Logout() }()
	c.Timeout = 5 * time.Minute
	stop := context.AfterFunc(ctx, func() { _ = c.Terminate() })
	defer stop()
	if err = a.opts.Auth.LoginIMAP(c); err != nil {
		return fmt.Errorf("mail login: %w", err)
	}
	box := source.Mailbox
	if box == "" {
		boxes, err := a.listMailboxes(c)
		if err != nil {
			return err
		}
		box = boxes.all
	}
	mb, err := c.Select(box, true)
	if err != nil {
		return fmt.Errorf("select attachment mailbox: %w", err)
	}
	if source.UIDValidity != 0 && mb.UidValidity != source.UIDValidity {
		return errors.New("the mailbox was renumbered and the saved attachment location expired")
	}
	mimeSec := bodyPrefix(imap.BodyPartName{Specifier: imap.MIMESpecifier, Path: path}, maxHeaderBytes+1)
	msg, err := fetchOneUID(c, source.UID, []imap.FetchItem{mimeSec.FetchItem()})
	if err != nil {
		return fmt.Errorf("fetch part header: %w", err)
	}
	if msg == nil {
		return fmt.Errorf("the email is no longer in that %s mailbox", a.opts.Provider.Name)
	}
	var header []byte
	if lit := msg.GetBody(mimeSec); lit != nil {
		if lit.Len() > maxHeaderBytes {
			return errors.New("the attachment MIME header exceeds the limit")
		}
		header, err = io.ReadAll(io.LimitReader(lit, maxHeaderBytes))
		if err != nil {
			return err
		}
	}
	if source.Mailbox != "" && len(header) == 0 {
		return errors.New("the server did not return the attachment MIME header")
	}
	var encoding string
	for _, field := range headerFields(header) {
		if strings.EqualFold(field.name, "Content-Transfer-Encoding") {
			encoding = strings.ToLower(field.value)
			break
		}
	}
	maxWire := encodedAttachmentLimit(limit, encoding)
	if wireSize > maxWire {
		return ErrTooLarge
	}
	if wireSize > 0 {
		maxWire = wireSize
	}
	body := &imapAttachmentReader{
		client: c, uid: source.UID, path: path, limit: int(maxWire), expected: int(wireSize),
	}
	if err = DecodePart(header, body, w, limit); err != nil {
		return err
	}
	// Verify the encoded end as well if a transfer decoder stopped reading at padding.
	_, err = io.Copy(io.Discard, body)
	return err
}

func encodedAttachmentLimit(decoded int64, encoding string) int64 {
	switch encoding {
	case "7bit", "8bit", "binary":
		return decoded
	case "base64":
		// Standard base64 with MIME line wrapping has less than 1.4x expansion.
		return decoded + decoded/2 + 1024
	default:
		// Quoted-printable can use three bytes per octet plus soft line wraps.
		return decoded*4 + 4096
	}
}

// go-imap materializes each literal before exposing it. Partial requests bound memory even for
// a large valid attachment. An extra byte distinguishes a complete part at the limit from a prefix.
const attachmentWireChunk = 2 << 20

type imapAttachmentReader struct {
	client   *client.Client
	uid      uint32
	path     []int
	limit    int
	expected int
	offset   int
	chunk    imap.Literal
	ended    bool
}

func (r *imapAttachmentReader) Read(p []byte) (int, error) {
	for {
		if r.chunk != nil {
			n, err := r.chunk.Read(p)
			if n > 0 || !errors.Is(err, io.EOF) {
				return n, err
			}
			r.chunk = nil
		}
		if r.ended {
			return 0, io.EOF
		}
		count := min(attachmentWireChunk, r.limit-r.offset+1)
		section := &imap.BodySectionName{
			BodyPartName: imap.BodyPartName{Path: r.path}, Peek: true, Partial: []int{r.offset, count},
		}
		msg, err := fetchOneUID(r.client, r.uid, []imap.FetchItem{section.FetchItem()})
		if err != nil {
			return 0, err
		}
		if msg == nil || msg.GetBody(section) == nil {
			return 0, errors.New("the server did not return the original attachment section")
		}
		r.chunk = msg.GetBody(section)
		got := r.chunk.Len()
		if got > count || r.offset+got > r.limit {
			return 0, ErrTooLarge
		}
		r.offset += got
		r.ended = got < count
		if r.ended && r.expected > 0 && r.offset != r.expected {
			return 0, io.ErrUnexpectedEOF
		}
	}
}

func partPath(part string) []int {
	if len(part) == 0 || len(part) > 256 {
		return nil
	}
	segments := strings.Split(part, ".")
	if len(segments) > maxMIMEDepth {
		return nil
	}
	var out []int
	for _, segment := range segments {
		n, err := strconv.Atoi(segment)
		if err != nil || n < 1 || strconv.Itoa(n) != segment {
			return nil
		}
		out = append(out, n)
	}
	return out
}
