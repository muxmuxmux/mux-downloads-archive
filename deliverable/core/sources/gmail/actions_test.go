package gmail

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"most/core/sources/gmail/gmailtest"
)

func TestEmailActions(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t, "")
	f := h.f
	u1 := f.Add(&gmailtest.Msg{ThrID: 1, Labels: []string{`\Inbox`}, Raw: mkMail("nadja@example.com", me, "", "Plans", "p1@example.com", "", "First")})
	u2 := f.Add(&gmailtest.Msg{ThrID: 1, Labels: []string{`\Inbox`}, Raw: mkMail("nadja@example.com", me, "", "Re: Plans", "p2@example.com", "p1@example.com", "Second")})
	u3 := f.Add(&gmailtest.Msg{ThrID: 2, Labels: []string{`\Inbox`}, Raw: mkMail("spam@example.com", me, "", "WIN", "s1@example.com", "", "Prize")})
	h.run()
	h.waitSync()
	if got := h.acc.Labels(); strings.Join(got, ",") != "Family trips,Work" {
		t.Fatalf("labels %v", got)
	}
	conv := h.conv(1).ID
	items := h.items(conv)
	act := func(itemID int64, action, label string) {
		t.Helper()
		if err := h.acc.Action(ctx, conv, itemID, action, label); err != nil {
			t.Fatalf("%s: %v", action, err)
		}
	}
	has := func(list []string, v string) bool { return slices.Contains(list, v) }

	act(0, ActionArchive, "")
	if !h.conv(1).Archived {
		t.Fatal("archive is not applied locally")
	}
	waitFor(t, "archive on Gmail", func() bool { return !has(f.LabelsOf(u1), `\Inbox`) && !has(f.LabelsOf(u2), `\Inbox`) })
	act(0, ActionInbox, "")
	waitFor(t, "back in the inbox", func() bool { return has(f.LabelsOf(u1), `\Inbox`) && !h.conv(1).Archived })

	act(0, ActionRead, "")
	waitFor(t, "read on Gmail", func() bool { return has(f.FlagsOf(u1), `\Seen`) && has(f.FlagsOf(u2), `\Seen`) })
	act(0, ActionUnread, "")
	if h.conv(1).UnreadCount != 1 {
		t.Fatalf("unread %d", h.conv(1).UnreadCount)
	}
	waitFor(t, "latest unread on Gmail", func() bool { return !has(f.FlagsOf(u2), `\Seen`) && has(f.FlagsOf(u1), `\Seen`) })

	act(items[0].ID, ActionStar, "")
	waitFor(t, "star on Gmail", func() bool { return has(f.FlagsOf(u1), `\Flagged`) && !has(f.FlagsOf(u2), `\Flagged`) })
	if it, _ := h.st.GetItem(ctx, items[0].ID); it != nil {
		if p, _ := DecodePayload(it.Payload); !p.Starred {
			t.Fatal("star not stored")
		}
	}
	act(0, ActionUnstar, "")
	waitFor(t, "unstar on Gmail", func() bool { return !has(f.FlagsOf(u1), `\Flagged`) })

	act(0, ActionLabel, "Family trips")
	waitFor(t, "label with a space", func() bool { return has(f.LabelsOf(u1), "Family trips") })
	act(0, ActionUnlabel, "Family trips")
	waitFor(t, "label removed", func() bool { return !has(f.LabelsOf(u2), "Family trips") })
	act(0, ActionMoveToLabel, "Work")
	waitFor(t, "move to label", func() bool { return has(f.LabelsOf(u1), "Work") && !has(f.LabelsOf(u1), `\Inbox`) })
	if err := h.acc.Action(ctx, conv, 0, ActionLabel, "Nope"); err == nil {
		t.Fatal("an unknown label is accepted")
	}

	act(items[0].ID, ActionDelete, "")
	if n := len(h.items(conv)); n != 1 {
		t.Fatalf("deleted message kept locally: %d", n)
	}
	waitFor(t, "moved to Trash", func() bool { return slices.Contains(f.Moved(), fmt.Sprintf("%d [Gmail]/Trash", u1)) })

	spamConv := h.conv(2).ID
	if err := h.acc.Action(ctx, spamConv, 0, ActionSpam, ""); err != nil {
		t.Fatal(err)
	}
	if c, _ := h.st.GetConversation(ctx, spamConv); c != nil {
		t.Fatal("the spam thread is still there")
	}
	waitFor(t, "moved to Spam", func() bool { return slices.Contains(f.Moved(), fmt.Sprintf("%d [Gmail]/Spam", u3)) })
	// The server's EXPUNGE for our own moves does not bring anything back.
	time.Sleep(300 * time.Millisecond)
	if n := len(h.items(conv)); n != 1 {
		t.Fatalf("items after expunge: %d", n)
	}
}

func TestDeletionsOnTheServer(t *testing.T) {
	h := newHarness(t, "")
	f := h.f
	a1 := f.Add(&gmailtest.Msg{ThrID: 1, Labels: []string{`\Inbox`}, Raw: mkMail("nadja@example.com", me, "", "One", "d1@example.com", "", "1")})
	f.Add(&gmailtest.Msg{ThrID: 1, Labels: []string{`\Inbox`}, Raw: mkMail("nadja@example.com", me, "", "Re: One", "d2@example.com", "d1@example.com", "2")})
	b1 := f.Add(&gmailtest.Msg{ThrID: 2, Labels: []string{`\Inbox`}, Raw: mkMail("x@example.com", me, "", "Two", "d3@example.com", "", "3")})
	h.run()
	h.waitSync()
	conv1, conv2 := h.conv(1).ID, h.conv(2).ID
	<-f.Idling
	f.Expunge(a1)
	waitFor(t, "expunged message removed", func() bool { return len(h.items(conv1)) == 1 })
	<-f.Idling
	f.Expunge(b1)
	waitFor(t, "emptied thread removed", func() bool {
		c, _ := h.st.GetConversation(context.Background(), conv2)
		return c == nil
	})
}

func TestWakeChecksTheConnection(t *testing.T) {
	old := wakeAnswer
	wakeAnswer = 300 * time.Millisecond
	defer func() { wakeAnswer = old }()
	h := newHarness(t, "")
	h.f.Add(&gmailtest.Msg{ThrID: 1, Labels: []string{`\Inbox`}, Raw: mkMail("nadja@example.com", me, "", "Hi", "w1@example.com", "", "hi")})
	h.run()
	h.waitSync()
	<-h.f.Idling
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if checked, reset := h.acc.Wake(ctx); !checked || reset {
		t.Fatalf("healthy connection: checked=%v reset=%v", checked, reset)
	}
	idling := func() bool {
		h.acc.mu.Lock()
		defer h.acc.mu.Unlock()
		return !h.acc.busy
	}
	waitFor(t, "idle again", idling)
	time.Sleep(100 * time.Millisecond)
	waitFor(t, "idle again", idling)
	before := h.f.Logins()
	h.f.Stall(true)
	if checked, reset := h.acc.Wake(ctx); !checked || !reset {
		t.Fatalf("dead connection: checked=%v reset=%v", checked, reset)
	}
	h.f.Stall(false)
	// The account is in its reconnect wait; a second wake makes it reconnect at once.
	waitFor(t, "reconnect", func() bool {
		h.acc.Wake(ctx)
		return h.f.Logins() > before
	})
}

func TestUnreadCountsOnlyInboxThreadsAndOldFlagsRefresh(t *testing.T) {
	h := newHarness(t, "")
	f := h.f
	old := time.Now().Add(-60 * 24 * time.Hour)
	oldUID := f.Add(&gmailtest.Msg{ThrID: 1, Labels: []string{`\Inbox`}, Date: old, Raw: mkMail("nadja@example.com", me, "", "Old", "o1@example.com", "", "From two months ago")})
	f.Add(&gmailtest.Msg{ThrID: 2, Labels: []string{"Lists"}, Raw: mkMail("list@example.com", me, "", "Digest", "l1@example.com", "", "Filtered past the inbox")})
	h.run()
	h.waitSync()
	if c := h.conv(1); c.UnreadCount != 1 || c.Archived {
		t.Fatalf("inbox thread %+v", c)
	}
	// Unseen but never in the Inbox: not unread, as in Gmail.
	if c := h.conv(2); c.UnreadCount != 0 || !c.Archived {
		t.Fatalf("filtered thread %+v", c)
	}
	// Read elsewhere while most was not listening, older than the 30-day window: the refresh of
	// every stored message on the next connection catches it.
	f.SetFlagsQuietly(oldUID, `\Seen`)
	f.Drop()
	waitFor(t, "old message read", func() bool { return h.conv(1).UnreadCount == 0 })
}
