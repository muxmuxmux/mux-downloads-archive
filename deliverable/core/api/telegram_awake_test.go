package api

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

// The awake ticker pings at its cadence while the core runs and stops with it.
func TestAwakeTickerPingsAtItsCadenceAndStops(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var n atomic.Int32
	done := make(chan struct{})
	go func() { runAwakeTicker(ctx, 20*time.Millisecond, func() { n.Add(1) }); close(done) }()
	time.Sleep(110 * time.Millisecond)
	cancel()
	<-done
	got := n.Load()
	if got < 3 || got > 6 {
		t.Fatalf("%d pings in 110 ms at 20 ms", got)
	}
	time.Sleep(60 * time.Millisecond)
	if n.Load() != got {
		t.Fatal("pinged after the core stopped")
	}
}

// Without a running Telegram bridge there is nothing to ping, and nothing fails.
func TestPingAwakeWithoutTelegram(t *testing.T) {
	c, _ := newBareCore(t)
	if n := c.pingAwake("telegram"); n != 0 {
		t.Fatalf("pinged %d connections without Telegram", n)
	}
}

func TestTelegramAwakeCadenceIsUnderTheIdleTimeout(t *testing.T) {
	if telegramAwakeEvery >= 115*time.Second || telegramAwakeEvery < time.Minute {
		t.Fatalf("telegramAwakeEvery = %v", telegramAwakeEvery)
	}
}
