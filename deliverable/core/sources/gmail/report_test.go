package gmail

import (
	"context"
	"slices"
	"testing"

	"most/core/sources/gmail/gmailtest"
)

func TestReportOutlookArchiveKeepsTheLocalMessage(t *testing.T) {
	ctx := context.Background()
	h := newOutlookHarness(t, "127.0.0.1:1", nil)
	uid := h.f.Add(&gmailtest.Msg{Raw: mkMail("alice@example.com", outlookMe, "", "Picnic", "report@example.com", "", "Saturday?")})
	h.run()
	h.waitSync()
	conv := h.convOf("report@example.com")
	it := h.items(conv.ID)[0]
	p, err := DecodePayload(it.Payload)
	if err != nil {
		t.Fatal(err)
	}
	if opts := h.acc.ReportMailActions(ctx, it, p); !opts.Archive || opts.Spam || opts.SpamIncludesArchive {
		t.Fatalf("invalid Outlook report options: %+v", opts)
	}
	old := *p
	old.UIDValidity++
	if opts := h.acc.ReportMailActions(ctx, it, &old); opts.Archive || opts.Spam || opts.SpamIncludesArchive {
		t.Fatal("a changed mailbox validity still offered report moves")
	}
	applied, _, err := h.acc.ApplyReportMailAction(ctx, it, ActionArchive)
	if err != nil || !applied || !slices.Contains(h.f.Moved(), itoa(uid)+" Archive") {
		t.Fatalf("archive not confirmed: %v", err)
	}
	items := h.items(conv.ID)
	if len(items) != 1 {
		t.Fatal("archive deleted the stored message")
	}
	current, err := DecodePayload(items[0].Payload)
	if err != nil || current.UID != 0 || slices.Contains(current.Labels, inboxLabel) {
		t.Fatal("archive kept the Inbox route")
	}
	if applied, _, err = h.acc.ApplyReportMailAction(ctx, it, ActionArchive); applied || err == nil || len(h.f.Moved()) != 1 {
		t.Fatal("archive reissued a move for a message that left the mailbox")
	}
}
