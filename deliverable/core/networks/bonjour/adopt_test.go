package bonjour

import (
	"io"
	"net"
	"testing"
)

// TestAdoptAfterStopClosesStream: a stream accepted after Bonjour stopped is closed, not kept.
func TestAdoptAfterStopClosesStream(t *testing.T) {
	r := &runtime{streams: map[string]*stream{}}
	pipe := func() *stream {
		a, b := net.Pipe()
		t.Cleanup(func() { _ = b.Close() })
		go func() { _, _ = io.Copy(io.Discard, b) }()
		return &stream{conn: a, peer: "Alice", done: make(chan struct{})}
	}
	live := pipe()
	if !r.adopt(live) || r.streams["alice"] != live || live.closed.Load() {
		t.Fatal("a stream accepted while running is kept open")
	}
	r.mu.Lock()
	r.streams, r.stopped = map[string]*stream{}, true
	r.mu.Unlock()
	late := pipe()
	if r.adopt(late) {
		t.Fatal("a stream accepted after stop was adopted")
	}
	if !late.closed.Load() || len(r.streams) != 0 {
		t.Fatal("a stream accepted after stop is left open")
	}
}
