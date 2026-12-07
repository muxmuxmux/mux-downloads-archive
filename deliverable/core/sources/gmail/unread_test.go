package gmail

import (
	"context"
	"testing"

	"github.com/emersion/go-imap"
)

func TestMarkUnreadSurvivesOlderServerReadAndReopen(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t, "")
	message := &meta{uid: 21, thrid: "5", msgid: "5", messageID: "fixture@example.com", labels: []string{inboxLabel}}
	convID, err := h.acc.storeMessage(ctx, message, mkMail("alice@example.com", me, "", "Example", message.messageID, "", "Hello"), false, true, 7)
	if err != nil {
		t.Fatal(err)
	}
	item := h.items(convID)[0]
	if err = h.acc.MarkThreadSeen(ctx, convID); err != nil {
		t.Fatal(err)
	}
	// The provider started sending the old read just before the user tapped Mark unread.
	h.acc.inFlight, h.acc.pending = h.acc.pending, nil
	if err = h.acc.Action(ctx, convID, item.ID, ActionUnread, ""); err != nil {
		t.Fatal(err)
	}
	check := func(a *Account, seen bool, unread int) {
		t.Helper()
		msg, err := h.st.GetItem(ctx, item.ID)
		if err != nil {
			t.Fatal(err)
		}
		p, err := DecodePayload(msg.Payload)
		if err != nil || p.Seen != seen {
			t.Fatalf("seen = %v, want %v; %v", p.Seen, seen, err)
		}
		c, err := a.opts.Store.GetConversation(ctx, convID)
		if err != nil || c.UnreadCount != unread {
			t.Fatalf("unread = %d, want %d; %v", c.UnreadCount, unread, err)
		}
	}
	apply := func(a *Account, flags ...string) {
		t.Helper()
		message.flags = flags
		touched := map[int64]bool{}
		if err = a.applyFlags(ctx, []*meta{message}, 7, touched); err != nil {
			t.Fatal(err)
		}
		if err = a.finishConversations(ctx, touched); err != nil {
			t.Fatal(err)
		}
	}
	apply(h.acc, imap.SeenFlag)
	check(h.acc, false, 1)

	// Reconnecting loses the in-memory queue. The explicit anchor still wins over a late read.
	a := New(h.acc.opts)
	apply(a, imap.SeenFlag)
	check(a, false, 1)
	if err = a.MarkThreadSeen(ctx, convID); err != nil {
		t.Fatal(err)
	}
	// The provider still hasn't applied the new open's read.
	apply(a)
	check(a, true, 0)
	anchor, err := h.st.UnreadStart(ctx, convID)
	if err != nil || anchor != "" {
		t.Fatalf("reopening did not consume the mark: %v", err)
	}
}
