package api

import (
	"context"
	"sync/atomic"
	"time"

	"most/core/sources/exports"
)

// Provider archive imports stop only when a transfer makes no progress, not after a fixed time.
var (
	providerArchiveIdle  = 90 * time.Second
	providerArchiveLimit = 30 * time.Minute
)

type progressWatch struct {
	last    atomic.Int64
	held    atomic.Int32
	stalled atomic.Bool
}

// watchProgress cancels the returned context after idle without progress, or after limit overall.
func watchProgress(parent context.Context, idle, limit time.Duration) (context.Context, *progressWatch, context.CancelFunc) {
	w := &progressWatch{}
	w.touch()
	ctx, cancel := context.WithTimeout(parent, limit)
	ctx = exports.WithProgress(ctx, w.touch)
	go func() {
		tick := time.NewTicker(max(idle/8, 10*time.Millisecond))
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				if w.held.Load() == 0 && time.Since(time.Unix(0, w.last.Load())) > idle {
					w.stalled.Store(true)
					cancel()
					return
				}
			}
		}
	}()
	return ctx, w, cancel
}

func (w *progressWatch) touch() { w.last.Store(time.Now().UnixNano()) }

// hold suspends stall detection for local work, such as a store transaction, that reports no bytes.
func (w *progressWatch) hold() func() {
	w.held.Add(1)
	return func() {
		w.touch()
		w.held.Add(-1)
	}
}

// Stalled reports that the watch, or the overall limit, cancelled the import.
func (w *progressWatch) Stalled(ctx context.Context) bool {
	return w.stalled.Load() || ctx.Err() == context.DeadlineExceeded
}
