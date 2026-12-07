package gmail

import (
	"sync/atomic"
	"testing"
	"time"

	"most/core/sources/gmail/gmailtest"
)

// A server without IMAP IDLE is checked at the interval the core gives, read again for each wait.
func TestServerWithoutIdleIsPolled(t *testing.T) {
	h := newHarness(t, "")
	h.f.NoIdle = true
	var asked atomic.Int32
	h.acc.opts.PollInterval = func() time.Duration {
		asked.Add(1)
		return 50 * time.Millisecond
	}
	h.f.Add(&gmailtest.Msg{ThrID: 1, Labels: []string{`\Inbox`}, Raw: mkMail("nadja@example.com", me, "", "Plans", "p1@example.com", "", "Hi")})
	h.run()
	h.waitSync()
	a := h.conv(1)
	h.f.Add(&gmailtest.Msg{ThrID: 1, Labels: []string{`\Inbox`}, Raw: mkMail("nadja@example.com", me, "", "Re: Plans", "p2@example.com", "p1@example.com", "See you")})
	waitFor(t, "polled message", func() bool { return len(h.items(a.ID)) == 2 })
	if asked.Load() < 2 {
		t.Fatalf("poll interval read %d times", asked.Load())
	}
	select {
	case <-h.f.Idling:
		t.Fatal("IDLE was started on a server without it")
	default:
	}
}
