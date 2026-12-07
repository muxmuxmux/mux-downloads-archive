package api

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"

	"most/core/networks"
)

// fakeLive records what a share sends, standing in for a network's live location sender.
// Fictional points only (location-sharing.md "Privacy and safety").
type fakeLive struct {
	mu                     sync.Mutex
	starts, updates, stops []string
	durations              []time.Duration
	failStop               bool
}

func (f *fakeLive) sender(untilStopped bool) *networks.LiveSender {
	return &networks.LiveSender{
		UntilStopped: untilStopped,
		Start: func(_ context.Context, _ *bridgev2.UserLogin, p networkid.PortalKey, _, _ float64, d time.Duration) (networkid.MessageID, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.starts = append(f.starts, string(p.ID))
			f.durations = append(f.durations, d)
			return networkid.MessageID("msg-" + string(p.ID)), nil
		},
		Update: func(_ context.Context, _ *bridgev2.UserLogin, _ networkid.PortalKey, m networkid.MessageID, _, _ float64) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.updates = append(f.updates, string(m))
			return nil
		},
		Stop: func(_ context.Context, _ *bridgev2.UserLogin, _ networkid.PortalKey, m networkid.MessageID) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.failStop {
				return context.DeadlineExceeded
			}
			f.stops = append(f.stops, string(m))
			return nil
		},
	}
}

func (f *fakeLive) count() (int, int, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.starts), len(f.updates), len(f.stops)
}

// liveTestCore is a core whose telegram and matrix senders are fakes, as the real registry
// declares them: Telegram keeps a live location until stopped, Matrix does not.
func liveTestCore(t *testing.T) (*Core, map[string]*fakeLive) {
	t.Helper()
	c, _ := newBareCore(t)
	fakes := map[string]*fakeLive{"telegram": {}, "matrix": {}}
	senders := map[string]*networks.LiveSender{"telegram": fakes["telegram"].sender(true), "matrix": fakes["matrix"].sender(false)}
	c.liveLoc.senderOf = func(n string) *networks.LiveSender { return senders[n] }
	c.liveLoc.loginOf = func(string, string) *bridgev2.UserLogin { return &bridgev2.UserLogin{} }
	return c, fakes
}

func liveTo(network string, conv int64, portal string) liveTarget {
	return liveTarget{ConversationID: conv, Network: network, NetworkName: network, AccountID: network + ":1",
		Portal: networkid.PortalKey{ID: networkid.PortalID(portal)}}
}

func TestLiveSendRegistryMatchesCapabilities(t *testing.T) {
	if s := networks.LiveSenderOf("telegram"); s == nil || !s.UntilStopped {
		t.Fatal("Telegram sends live locations, until stopped too")
	}
	// Matrix builds only with the goolm tag (networks/matrix.go).
	if s := networks.LiveSenderOf("matrix"); s != nil && s.UntilStopped {
		t.Fatal("Matrix sends live locations, always with an end")
	}
	for _, n := range []string{"whatsapp", "messenger", "instagram", "signal", "gmessages", "discord", "slack"} {
		if networks.LiveSenderOf(n) != nil {
			t.Fatalf("%s must not send live locations", n)
		}
	}
}

// Each network: start, a due update, Stop sends the network's stop once and forgets the record.
func TestLiveShareLifecyclePerNetwork(t *testing.T) {
	for _, network := range []string{"telegram", "matrix"} {
		t.Run(network, func(t *testing.T) {
			c, fakes := liveTestCore(t)
			info, err := c.beginLiveShare(liveTo(network, 7, "room-a"), 45.0, -75.0, time.Hour)
			if err != nil {
				t.Fatal(err)
			}
			if info.UntilTS == 0 || info.Network != network || info.ConversationID != 7 {
				t.Fatalf("info %+v", info)
			}
			if recs := c.leftoverLiveShares(); len(recs) != 1 {
				t.Fatalf("running share recorded: %d", len(recs))
			}
			// Too soon and too close: not sent. Then the heartbeat is due.
			if sent, err := c.updateLiveShare(info.ID, 45.0001, -75.0); err != nil || sent {
				t.Fatalf("early update sent=%v err=%v", sent, err)
			}
			c.liveLoc.mu.Lock()
			c.liveLoc.shares[info.ID].sent = time.Now().Add(-liveHeartbeat)
			c.liveLoc.mu.Unlock()
			if sent, err := c.updateLiveShare(info.ID, 45.0001, -75.0); err != nil || !sent {
				t.Fatalf("heartbeat sent=%v err=%v", sent, err)
			}
			if err := c.stopLiveShare(info.ID); err != nil {
				t.Fatal(err)
			}
			_ = c.stopLiveShare(info.ID) // a second Stop sends nothing
			if st, up, sp := fakes[network].count(); st != 1 || up != 1 || sp != 1 {
				t.Fatalf("starts %d updates %d stops %d", st, up, sp)
			}
			if len(c.listLiveShares()) != 0 || len(c.leftoverLiveShares()) != 0 {
				t.Fatal("a stopped share is forgotten and its record removed")
			}
			if _, err := c.updateLiveShare(info.ID, 45.1, -75.1); err == nil {
				t.Fatal("an update after Stop is refused")
			}
		})
	}
}

func TestLiveShareUntilStoppedOnlyWhereTheNetworkKeepsOne(t *testing.T) {
	c, fakes := liveTestCore(t)
	info, err := c.beginLiveShare(liveTo("telegram", 1, "tg"), 45, -75, 0)
	if err != nil {
		t.Fatal(err)
	}
	if info.UntilTS != 0 || fakes["telegram"].durations[0] != 0 {
		t.Fatalf("until stopped has no end: %+v", info)
	}
	if len(c.listLiveShares()) != 1 {
		t.Fatal("an until-stopped share stays listed")
	}
	if _, err := c.beginLiveShare(liveTo("matrix", 2, "mx"), 45, -75, 0); err == nil {
		t.Fatal("Matrix takes no share without an end")
	}
	for _, d := range []time.Duration{-time.Second, liveMaxDuration + time.Second} {
		if _, err := c.beginLiveShare(liveTo("telegram", 3, "tg3"), 45, -75, d); err == nil {
			t.Fatalf("duration %v refused", d)
		}
	}
	if _, err := c.beginLiveShare(liveTo("telegram", 3, "tg3"), 0, 0, time.Hour); err == nil {
		t.Fatal("0,0 is not a location")
	}
	if _, err := c.beginLiveShare(liveTo("whatsapp", 4, "wa"), 45, -75, time.Hour); err == nil {
		t.Fatal("WhatsApp sends no live location")
	}
}

// At its end a share is forgotten without a stop: the network ends it at the same period.
func TestLiveShareExpiry(t *testing.T) {
	c, fakes := liveTestCore(t)
	info, err := c.beginLiveShare(liveTo("telegram", 1, "tg"), 45, -75, 40*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for len(c.leftoverLiveShares()) > 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if len(c.listLiveShares()) != 0 || len(c.leftoverLiveShares()) != 0 {
		t.Fatal("an ended share is forgotten")
	}
	if _, err := c.updateLiveShare(info.ID, 45.1, -75.1); err == nil {
		t.Fatal("an ended share takes no update")
	}
	if _, _, stops := fakes["telegram"].count(); stops != 0 {
		t.Fatal("expiry sends no stop of its own")
	}
}

// Several shares run at once; deleting one chat or removing one account stops only theirs.
func TestLiveSharesStopWithTheirChatOrAccount(t *testing.T) {
	c, fakes := liveTestCore(t)
	a, _ := c.beginLiveShare(liveTo("telegram", 1, "tg-a"), 45, -75, time.Hour)
	_, _ = c.beginLiveShare(liveTo("telegram", 2, "tg-b"), 45, -75, 0)
	_, _ = c.beginLiveShare(liveTo("matrix", 3, "mx-c"), 45, -75, time.Hour)
	if n := len(c.listLiveShares()); n != 3 {
		t.Fatalf("three shares run: %d", n)
	}
	_ = c.stopLiveSharesWhere(func(s *liveShare) bool { return s.ConversationID == 2 })
	if n := len(c.listLiveShares()); n != 2 {
		t.Fatalf("the deleted chat's share stopped: %d left", n)
	}
	_ = c.stopLiveSharesWhere(func(s *liveShare) bool { return s.accountID == "matrix:1" })
	left := c.listLiveShares()
	if len(left) != 1 || left[0].ID != a.ID {
		t.Fatalf("only the first Telegram share is left: %+v", left)
	}
	if _, _, stops := fakes["telegram"].count(); stops != 1 {
		t.Fatalf("telegram stops %d", stops)
	}
	if _, _, stops := fakes["matrix"].count(); stops != 1 {
		t.Fatalf("matrix stops %d", stops)
	}
}

// A share recorded by a previous run is stopped once its account connects, never resumed; one
// whose stop fails stays recorded for the next start.
func TestLeftoverLiveSharesStopped(t *testing.T) {
	c, fakes := liveTestCore(t)
	ctx := context.Background()
	rec := func(network, msg string) string {
		b, _ := json.Marshal(liveShareRecord{Network: network, AccountID: network + ":1", PortalID: "room", Msg: msg, ConversationID: 1})
		return string(b)
	}
	_ = c.Store.SetPref(ctx, liveShareScope, "live-old-1", rec("telegram", "tg-msg"))
	_ = c.Store.SetPref(ctx, liveShareScope, "live-old-2", rec("matrix", "mx-msg"))
	_ = c.Store.SetPref(ctx, liveShareScope, "live-old-3", rec("whatsapp", "wa-msg")) // no sender any more
	_ = c.Store.SetPref(ctx, liveShareScope, "live-bad", "{")

	connected := false
	c.liveLoc.loginOf = func(string, string) *bridgev2.UserLogin {
		if !connected {
			return nil
		}
		return &bridgev2.UserLogin{}
	}
	fakes["matrix"].failStop = true
	oldPoll, oldGive := liveLeftoverPoll, liveLeftoverGiveUp
	liveLeftoverPoll, liveLeftoverGiveUp = 5*time.Millisecond, 60*time.Millisecond
	defer func() { liveLeftoverPoll, liveLeftoverGiveUp = oldPoll, oldGive }()

	left := c.leftoverLiveShares()
	if len(left) != 3 {
		t.Fatalf("three readable leftovers: %d", len(left))
	}
	go func() { time.Sleep(15 * time.Millisecond); connected = true }()
	c.stopLeftoverLiveShares(left)

	if fakes["telegram"].stops[0] != "tg-msg" {
		t.Fatalf("telegram stop sent: %v", fakes["telegram"].stops)
	}
	if st, up, _ := fakes["telegram"].count(); st != 0 || up != 0 {
		t.Fatal("a leftover is never resumed")
	}
	remaining := c.leftoverLiveShares()
	if _, ok := remaining["live-old-2"]; !ok || len(remaining) != 1 {
		t.Fatalf("only the share whose stop failed stays recorded: %v", remaining)
	}
	if len(c.listLiveShares()) != 0 {
		t.Fatal("no leftover becomes a running share")
	}
}

func TestLiveDueCadence(t *testing.T) {
	now := time.Now()
	cases := []struct {
		since time.Duration
		moved float64
		due   bool
	}{
		{10 * time.Second, 500, false}, // moving, but sooner than 30 s
		{30 * time.Second, 25, true},   // moving: every 30 s after 25 m
		{4 * time.Minute, 10, false},   // still, before the heartbeat
		{5 * time.Minute, 0, true},     // still: the 5-minute heartbeat
	}
	for _, tc := range cases {
		if got := liveDue(now, now.Add(-tc.since), tc.moved); got != tc.due {
			t.Errorf("since %v moved %v: due %v, want %v", tc.since, tc.moved, got, tc.due)
		}
	}
}

// Only the user's Share tap starts a share: no mux assistant tool, reply rule, MCP tool or tool
// broker route names the live.* methods (safety.md, location-sharing.md "Privacy and safety").
func TestNoAutomationStartsALiveShare(t *testing.T) {
	for _, dir := range []string{"../muxai", "../mcpserver", "../muxrules", "../toolbroker", "../autoreply", "../muxfollowup", "../phonetools"} {
		files, _ := filepath.Glob(filepath.Join(dir, "*.go"))
		for _, f := range files {
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			for _, m := range []string{`"live.start"`, `"live.update"`, "startLiveShare", "beginLiveShare"} {
				if strings.Contains(string(b), m) {
					t.Errorf("%s names %s", f, m)
				}
			}
		}
	}
}
