// Package netwatch reports network changes as events, without polling (localsend.md and
// kdeconnect.md "Self-healing"). On macOS it reads the routing socket; Android reports its Wi-Fi
// changes from the app instead, so there it is unsupported.
package netwatch

import (
	"errors"
	"sync"
	"time"
)

// ErrUnsupported: the platform has no watcher here.
var ErrUnsupported = errors.New("netwatch: unsupported on this platform")

// Settle is how long a burst of routing messages is gathered into one change.
const Settle = 500 * time.Millisecond

// Watcher delivers changes until closed.
type Watcher struct {
	once  sync.Once
	close func() error
}

// NewWatcher wraps another source of network events, such as a test's, as a Watcher.
func NewWatcher(close func() error) *Watcher { return &Watcher{close: close} }

// Close stops the watcher; no change is reported afterwards.
func (w *Watcher) Close() error {
	var err error
	w.once.Do(func() { err = w.close() })
	return err
}

// debouncer calls fn once per burst of signals. Its timer exists only after a signal.
type debouncer struct {
	mu     sync.Mutex
	t      *time.Timer
	fn     func()
	closed bool
}

func (d *debouncer) signal() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return
	}
	if d.t != nil {
		d.t.Stop()
	}
	d.t = time.AfterFunc(Settle, func() {
		d.mu.Lock()
		closed := d.closed
		d.t = nil
		d.mu.Unlock()
		if !closed {
			d.fn()
		}
	})
}

func (d *debouncer) stop() {
	d.mu.Lock()
	d.closed = true
	if d.t != nil {
		d.t.Stop()
		d.t = nil
	}
	d.mu.Unlock()
}
