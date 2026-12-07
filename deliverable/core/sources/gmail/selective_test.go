package gmail

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"most/core/sources/gmail/gmailtest"
)

func largeSelectiveMail(from, to, msgID string, pdfSize int) (*gmailtest.Msg, []byte) {
	const html = `<p>See the invoice <img src="cid:logo1"></p>`
	const inline = "c21hbGwgcG5n"
	const cal = "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nEND:VCALENDAR"
	pdf := append([]byte("%PDF-1.4 fixture"), bytes.Repeat([]byte("x"), pdfSize)...)
	encoded := base64.StdEncoding.EncodeToString(pdf)
	raw := "From: " + from + "\r\nTo: " + to + "\r\nSubject: Invoice\r\nMessage-ID: <" + msgID + ">\r\n" +
		"Authentication-Results: mx.example.com; dmarc=pass header.from=example.com\r\n" +
		"List-Unsubscribe: <https://example.com/preferences>\r\n" +
		"MIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=outer\r\n\r\n" +
		"--outer\r\nContent-Type: multipart/related; boundary=inner\r\n\r\n" +
		"--inner\r\nContent-Type: text/html; charset=utf-8\r\n\r\n" + html + "\r\n" +
		"--inner\r\nContent-Type: image/png\r\nContent-ID: <logo1>\r\nContent-Transfer-Encoding: base64\r\n\r\n" + inline + "\r\n" +
		"--inner--\r\n" +
		"--outer\r\nContent-Type: multipart/mixed; boundary=files\r\n\r\n" +
		"--files\r\nContent-Type: application/pdf; name=invoice.pdf\r\nContent-Disposition: attachment; filename=invoice.pdf\r\n" +
		"Content-Transfer-Encoding: base64\r\n\r\n" + encoded + "\r\n" +
		"--files\r\nContent-Type: text/calendar; charset=utf-8\r\n\r\n" + cal + "\r\n" +
		"--files--\r\n--outer--\r\n"
	structure := fmt.Sprintf(`((("TEXT" "HTML" ("CHARSET" "utf-8") NIL NIL "7BIT" %d 1 NIL NIL NIL)
	("IMAGE" "PNG" NIL "<logo1>" NIL "BASE64" %d NIL ("INLINE" NIL) NIL) "RELATED" ("BOUNDARY" "inner") NIL NIL)
	(("APPLICATION" "PDF" ("NAME" "invoice.pdf") NIL NIL "BASE64" %d NIL ("ATTACHMENT" ("FILENAME" "invoice.pdf")) NIL)
	("TEXT" "CALENDAR" ("CHARSET" "utf-8") NIL NIL "7BIT" %d 3 NIL NIL NIL) "MIXED" ("BOUNDARY" "files") NIL NIL)
	"MIXED" ("BOUNDARY" "outer") NIL NIL)`, len(html), len(inline), len(encoded), len(cal))
	structure = strings.Join(strings.Fields(structure), " ")
	return &gmailtest.Msg{Raw: []byte(raw), BodyStructure: structure, ThrID: 3, Labels: []string{`\Inbox`}}, pdf
}

func TestSelectiveIMAPKeepsPreviewAndDefersOriginalParts(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name string
		sent bool
	}{
		{name: "Gmail"},
		{name: "Outlook Sent", sent: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const id = "selective@example.com"
			var h *harness
			var mail *gmailtest.Msg
			var pdf []byte
			var uid uint32
			if tc.sent {
				h = newOutlookHarness(t, "", nil)
				mail, pdf = largeSelectiveMail(outlookMe, "recipient@example.com", id, attachmentWireChunk)
				uid = h.f.AddSent(mail)
			} else {
				h = newHarness(t, "")
				mail, pdf = largeSelectiveMail("sender@example.com", me, id, maxOriginalWire)
				uid = h.f.Add(mail)
			}
			h.run()
			h.waitSync()
			it, err := h.st.ItemByNativeID(ctx, h.acc.itemNativeID(id, ""))
			if err != nil || it == nil {
				t.Fatalf("missing synced email: %v", err)
			}
			p, err := DecodePayload(it.Payload)
			if err != nil {
				t.Fatal(err)
			}
			if !p.CompactMIME || p.Truncated || !p.HasHTML || !p.Calendar || p.MessageID != id ||
				!strings.Contains(p.Text, "See the invoice") || p.Auth == nil || p.Auth.DMARC != "pass" {
				t.Fatalf("selective preview lost mail content or headers: %+v", p)
			}
			if len(p.Attachments) != 1 || p.Attachments[0].Name != "invoice.pdf" ||
				p.Attachments[0].Part != "2.1" || p.Attachments[0].Type != "application/pdf" ||
				!p.Attachments[0].Deferred || p.Attachments[0].WireSize <= maxOriginalWire || p.Attachments[0].Size != 0 {
				t.Fatalf("wrong original attachment descriptors: %+v", p.Attachments)
			}
			if p.AttachmentSource == nil || p.AttachmentSource.UID != uid ||
				tc.sent && (p.AttachmentSource.Mailbox != "Sent Items" || p.AttachmentSource.UIDValidity != 5 || p.UID != 0) {
				t.Fatalf("wrong original mailbox or action UID: %+v, %d", p.AttachmentSource, p.UID)
			}
			for _, item := range h.f.FetchItems() {
				if strings.Contains(item, "BODY.PEEK[2.1") || strings.Contains(item, "BODY.PEEK[]") {
					t.Fatalf("sync downloaded the original attachment: %s", item)
				}
			}
			if !slices.Contains(h.f.FetchItems(), "BODYSTRUCTURE") {
				t.Fatal("sync skipped MIME structure")
			}
			b := h.acc.opts.Blobs.(*memBlobs)
			b.mu.Lock()
			preview := b.m[it.BlobRef]
			b.mu.Unlock()
			rendered, err := Render(preview, false)
			if err != nil || !strings.Contains(rendered.HTML, "data:image/png;base64,") ||
				len(preview) > 16<<10 || !bytes.Contains(preview, []byte("List-Unsubscribe:")) {
				t.Fatalf("preview lost inline image or original headers: %v", err)
			}
			var result bytes.Buffer
			fetches := h.f.PartFetches()
			wireSize := p.Attachments[0].WireSize
			p.Attachments[0].WireSize = 5 << 20
			if err = h.acc.FetchStoredPart(ctx, p, "2.1", &result, 1<<20); !errors.Is(err, ErrTooLarge) || h.f.PartFetches() != fetches {
				t.Fatalf("known oversized attachment reached IMAP: %v", err)
			}
			p.Attachments[0].WireSize = wireSize
			if err = h.acc.FetchStoredPart(ctx, p, "1.2", &result, 1<<20); err == nil || h.f.PartFetches() != fetches {
				t.Fatalf("an inline preview part was exposed as an attachment: %v", err)
			}
			p.AttachmentSource.UIDValidity++
			if err = h.acc.FetchStoredPart(ctx, p, "2.1", &result, 1<<20); err == nil || h.f.PartFetches() != fetches {
				t.Fatalf("attachment fetched after the mailbox generation changed: %v", err)
			}
			p.AttachmentSource.UIDValidity--
			if err = h.acc.FetchStoredPart(ctx, p, "2.1", &result, 4<<20); err != nil || !bytes.Equal(result.Bytes(), pdf) {
				t.Fatalf("explicit download failed: got %d bytes, %v", result.Len(), err)
			}
			if got := h.f.FetchItems(); slices.Contains(got, "BODY.PEEK[2.1]") {
				t.Fatal("explicit download requested an unbounded attachment literal")
			} else if tc.sent && !slices.ContainsFunc(got, func(item string) bool {
				return strings.HasPrefix(item, fmt.Sprintf("BODY.PEEK[2.1]<%d.", attachmentWireChunk))
			}) {
				t.Fatal("large attachment did not use a second bounded data chunk")
			}
		})
	}
}

func TestMissingStructureNeverFallsBackToAttachmentBytes(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t, "")
	const id = "missing-structure@example.com"
	mail, _ := largeSelectiveMail("sender@example.com", me, id, maxOriginalWire)
	mail.BodyStructure = ""
	h.f.Add(mail)
	h.run()
	h.waitSync()
	it, err := h.st.ItemByNativeID(ctx, h.acc.itemNativeID(id, ""))
	if err != nil || it == nil {
		t.Fatalf("no header-only email: %v", err)
	}
	p, err := DecodePayload(it.Payload)
	if err != nil || !p.CompactMIME || !p.Truncated || p.Subject != "Invoice" || len(p.Attachments) != 0 {
		t.Fatalf("unavailable structure didn't degrade to a header-only item: %+v, %v", p, err)
	}
	if h.f.PartFetches() != 0 || slices.ContainsFunc(h.f.FetchItems(), func(s string) bool {
		return strings.Contains(s, "BODY.PEEK[TEXT]") || strings.Contains(s, "BODY.PEEK[]")
	}) {
		t.Fatal("an unknown structure pulled an arbitrary original body prefix")
	}
}
