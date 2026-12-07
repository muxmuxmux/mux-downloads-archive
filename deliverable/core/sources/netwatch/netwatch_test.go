package netwatch

import (
	"sync/atomic"
	"testing"
	"time"
)

func TestDebouncerGathersABurst(t *testing.T) {
	var calls atomic.Int32
	d := &debouncer{fn: func() { calls.Add(1) }}
	for i := 0; i < 5; i++ {
		d.signal()
	}
	time.Sleep(Settle + 200*time.Millisecond)
	if calls.Load() != 1 {
		t.Fatalf("%d changes for one burst", calls.Load())
	}
	d.signal()
	d.stop()
	time.Sleep(Settle + 100*time.Millisecond)
	if calls.Load() != 1 {
		t.Fatal("a stopped watcher reported a change")
	}
}
