package gmail

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"strings"
	"testing"

	"most/core/sources/gmail/gmailtest"
)

var pdfBytes = []byte("%PDF-1.4 fake pdf body " + strings.Repeat("x", 300))

// attachmentMail has an HTML body with a cid: logo, a PDF attachment and an image that is both inline
// and marked as an attachment.
func attachmentMail() []byte {
	b64 := func(b []byte) string { return base64.StdEncoding.EncodeToString(b) }
	return []byte("From: Nadja <nadja@example.com>\r\nTo: " + me + "\r\nSubject: Invoice\r\nMessage-ID: <att1@example.com>\r\n" +
		"MIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=outer\r\n\r\n" +
		"--outer\r\nContent-Type: multipart/related; boundary=inner\r\n\r\n" +
		"--inner\r\nContent-Type: text/html; charset=utf-8\r\n\r\n<p>See the invoice <img src=\"cid:logo1\"> <img src=\"cid:photo1\"></p>\r\n" +
		"--inner\r\nContent-Type: image/png\r\nContent-ID: <logo1>\r\nContent-Transfer-Encoding: base64\r\n\r\n" + b64([]byte("PNGLOGO")) + "\r\n" +
		"--inner--\r\n" +
		"--outer\r\nContent-Type: application/pdf; name=\"invoice.pdf\"\r\nContent-Disposition: attachment; filename=\"invoice.pdf\"\r\nContent-Transfer-Encoding: base64\r\n\r\n" + b64(pdfBytes) + "\r\n" +
		"--outer\r\nContent-Type: image/jpeg\r\nContent-ID: <photo1>\r\nContent-Disposition: attachment; filename=\"photo.jpg\"\r\nContent-Transfer-Encoding: base64\r\n\r\n" + b64([]byte("JPEGDATA")) + "\r\n" +
		"--outer--\r\n")
}

func TestAttachmentsListAndExtract(t *testing.T) {
	raw := attachmentMail()
	p, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Attachments) != 2 || p.Attachments[0].Name != "invoice.pdf" || p.Attachments[0].Part != "2" ||
		p.Attachments[1].Name != "photo.jpg" || p.Attachments[1].Part != "3" || p.Attachments[0].Size != int64(len(pdfBytes)) {
		t.Fatalf("attachments %+v (the inline-only logo must not be listed)", p.Attachments)
	}
	var buf bytes.Buffer
	if err = ExtractPart(raw, "2", &buf, 1<<20); err != nil || !bytes.Equal(buf.Bytes(), pdfBytes) {
		t.Fatalf("extract: %v %q", err, buf.String())
	}
	buf.Reset()
	if err = ExtractPart(raw, "2", &buf, 10); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("limit: %v", err)
	}
	if err = ExtractPart(raw, "9", &buf, 1<<20); err == nil {
		t.Fatal("a missing part is found")
	}
}

func TestFetchPartOverIMAP(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t, "")
	uid := h.f.Add(&gmailtest.Msg{ThrID: 3, Labels: []string{`\Inbox`}, Raw: attachmentMail()})
	h.run()
	h.waitSync()
	var buf bytes.Buffer
	if err := h.acc.FetchPart(ctx, uid, 7, "2", &buf, 1<<20); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(buf.Bytes(), pdfBytes) {
		t.Fatalf("fetched %q", buf.String())
	}
	if h.f.PartFetches() != 2 { // the part's MIME header and its body, nothing else
		t.Fatalf("part fetches %d", h.f.PartFetches())
	}
	if err := h.acc.FetchPart(ctx, uid, 99, "2", &buf, 1<<20); err == nil {
		t.Fatal("a renumbered mailbox is accepted")
	}
}
