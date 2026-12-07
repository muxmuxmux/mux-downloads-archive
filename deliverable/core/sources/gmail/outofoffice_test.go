package gmail

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type aboutSink struct {
	*testSink
	changed atomic.Int32
}

func (s *aboutSink) ProfileAboutChanged() { s.changed.Add(1) }

func autoMail(headers, from, subject, msgID, inReplyTo, date, body string) []byte {
	var b strings.Builder
	fmt.Fprintf(&b, "From: %s\r\nTo: %s\r\nSubject: %s\r\nMessage-ID: <%s>\r\nDate: %s\r\n", from, me, subject, msgID, date)
	if inReplyTo != "" {
		fmt.Fprintf(&b, "In-Reply-To: <%s>\r\nReferences: <%s>\r\n", inReplyTo, inReplyTo)
	}
	b.WriteString(headers)
	b.WriteString("MIME-Version: 1.0\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n")
	b.WriteString(strings.ReplaceAll(body, "\n", "\r\n"))
	return []byte(b.String())
}

func TestAutoReplyIsSilentAndSetsOutOfOffice(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t, "")
	sink := &aboutSink{testSink: h.sink}
	h.acc.opts.Sink = sink
	defer func(prev func() time.Time) { oooNow = prev }(oooNow)
	oooNow = func() time.Time { return time.Date(2026, time.November, 16, 12, 0, 0, 0, time.UTC) }

	store := func(uid uint32, id string, raw []byte) *Payload {
		t.Helper()
		m := &meta{uid: uid, thrid: id, msgid: id, messageID: id + "@example.com", labels: []string{inboxLabel}}
		convID, err := h.acc.storeMessage(ctx, m, raw, false, false, 7)
		if err != nil {
			t.Fatal(err)
		}
		for _, it := range h.items(convID) {
			if strings.Contains(it.NativeID, id+"@example.com") {
				p, err := DecodePayload(it.Payload)
				if err != nil {
					t.Fatal(err)
				}
				if notify := sink.notified[it.NativeID]; notify == p.AutoReply {
					t.Fatalf("%s: notify=%v with auto_reply=%v", id, notify, p.AutoReply)
				}
				return p
			}
		}
		t.Fatalf("%s was not stored", id)
		return nil
	}
	about := func() (body string, updated, expires int64) {
		t.Helper()
		err := h.st.DB.QueryRowContext(ctx, `SELECT b.body, b.updated_ts, b.expires_ts FROM most_profile_about b
			JOIN most_identity i ON i.id = b.identity_id WHERE i.network = ? AND i.native_id = 'alice@example.com'`, Network).
			Scan(&body, &updated, &expires)
		if err != nil {
			t.Fatal(err)
		}
		return
	}

	p := store(31, "ooo1", autoMail("Auto-Submitted: auto-replied\r\nX-Auto-Response-Suppress: All\r\n",
		"Alice <alice@example.com>", "Automatic reply: Lunch", "ooo1", "lunch@example.com",
		"Mon, 16 Nov 2026 10:00:00 +0000", "I am out of the office until December 12 with limited access to email."))
	if !p.AutoReply {
		t.Fatal("the auto-reply was not marked")
	}
	body, updated, expires := about()
	sent := time.Date(2026, time.November, 16, 10, 0, 0, 0, time.UTC)
	if body != "Out of office until Dec 12" || updated != sent.UnixMilli() ||
		expires != time.Date(2026, time.December, 13, 0, 0, 0, 0, time.UTC).UnixMilli() {
		t.Fatalf("status = %q updated=%d expires=%d", body, updated, expires)
	}
	if sink.changed.Load() != 1 {
		t.Fatalf("profile.about.changed published %d times", sink.changed.Load())
	}

	// A normal email afterwards notifies and leaves the status to lapse at its expiry.
	if p = store(32, "normal1", autoMail("", "Alice <alice@example.com>", "Re: Lunch", "normal1", "ooo1@example.com",
		"Mon, 16 Nov 2026 11:00:00 +0000", "Sending this from my phone while away.")); p.AutoReply {
		t.Fatal("a normal reply was marked as an auto-reply")
	}
	if body2, _, expires2 := about(); body2 != body || expires2 != expires {
		t.Fatalf("a normal email changed the status to %q", body2)
	}

	// A human subject that only looks like an auto-reply is ordinary mail.
	if p = store(33, "plans1", autoMail("", "Alice <alice@example.com>", "Out of office plans", "plans1", "",
		"Mon, 16 Nov 2026 11:30:00 +0000", "Shall we plan the team offsite?")); p.AutoReply {
		t.Fatal("a human subject was flagged as an auto-reply")
	}

	// A stale notice naming a past date is silent but sets no status.
	if p = store(34, "ooo-stale", autoMail("X-Autoreply: yes\r\n", "Bob <bob@example.com>", "Out of Office", "ooo-stale", "",
		"Mon, 16 Nov 2026 11:45:00 +0000", "I was on leave until November 2, 2026.")); !p.AutoReply {
		t.Fatal("X-Autoreply was not marked")
	}
	var n int
	if err := h.st.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM most_profile_about b JOIN most_identity i ON i.id = b.identity_id
		WHERE i.native_id = 'bob@example.com'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("stale out-of-office notice kept %d statuses: %v", n, err)
	}
}

func TestOwnAutoReplyIsNotMarked(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t, "")
	m := &meta{uid: 41, thrid: "own", msgid: "own", messageID: "own@example.com", labels: []string{`\Sent`}}
	convID, err := h.acc.storeMessage(ctx, m, autoMail("Auto-Submitted: auto-replied\r\n", me, "Automatic reply: Lunch", "own",
		"lunch@example.com", "Mon, 16 Nov 2026 10:00:00 +0000", "I am out of the office until December 12."), false, false, 7)
	if err != nil {
		t.Fatal(err)
	}
	p, err := DecodePayload(h.items(convID)[0].Payload)
	if err != nil || p.AutoReply {
		t.Fatalf("the user's own auto-reply was marked: %v", err)
	}
	var n int
	if err = h.st.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM most_profile_about`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("the user's own auto-reply set %d statuses: %v", n, err)
	}
}
