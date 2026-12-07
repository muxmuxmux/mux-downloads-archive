package gmail

import (
	"bytes"
	"testing"
	"time"

	"most/core/store"
)

func TestPersonMultiEmailMIMEIncludesSharedBodyAndAttachment(t *testing.T) {
	a := &Account{opts: Options{Address: "sender@example.com"}}
	data := []byte("%PDF-1.7\nfixture")
	out, err := a.buildMessageWithAttachment([]Address{{Addr: "recipient@example.com"}}, nil, "Email only", "", nil,
		"Shared message", time.Unix(100, 0), &store.PersonMultiSendAttachment{
			Kind: "file", Mime: "application/pdf", Name: "fixture.pdf", Size: int64(len(data)),
		}, data)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := Parse(out.Raw)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Subject != "Email only" || parsed.PlainText != "Shared message" || len(out.Attachments) != 1 ||
		out.Attachments[0].Name != "fixture.pdf" || out.Attachments[0].Type != "application/pdf" {
		t.Fatalf("wrong message: %+v", parsed)
	}
	var part bytes.Buffer
	if err := ExtractPart(out.Raw, out.Attachments[0].Part, &part, 1024); err != nil || !bytes.Equal(part.Bytes(), data) {
		t.Fatalf("shared attachment changed: %q, %v", part.Bytes(), err)
	}
}
