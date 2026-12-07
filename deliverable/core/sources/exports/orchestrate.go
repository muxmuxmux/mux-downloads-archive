package exports

import (
	"context"
	"errors"
	"time"
)

type ReadyState string

const (
	ReadyNeedsSignIn ReadyState = "sign_in"
	ReadyBrowser     ReadyState = "browser"
	ReadyStarted     ReadyState = "started"
)

var ErrManual = errors.New("Open the export in the provider browser")

// Ready is a provider's recognized and correlated ready notice. The provider distinguishes
// ready notices from request confirmations and expired or unrelated notices.
type Ready struct {
	ID      string
	Mail    ReadyMail
	Expired bool
	Time    int64
}

// ReadyProvider supplies the provider-specific resolution and part queue for a ready notice.
// Stage persists the whole set of parts before any worker can start consuming it.
type ReadyProvider[Part any] struct {
	Resolve func(context.Context) ([]Part, error)
	Stage   func(context.Context, []Part) error
	Start   func([]Part) int
}

// StartReady runs one notice. Retryable resolution and persistence failures leave it eligible
// for the next look. An unmatched notice stays a manual action even when the user is signed in.
func StartReady[Part any](ctx context.Context, ready Ready, account string, since int64, prev ReadyState,
	hasSession bool, p ReadyProvider[Part]) (ReadyState, int) {
	if ctx.Err() != nil || ready.ID == "" || ready.Expired || ready.Time < since || prev != "" ||
		!ready.Mail.Authenticated() || hasSession && !ready.Mail.BoundTo(account) {
		return "", 0
	}
	if !hasSession {
		return ReadyNeedsSignIn, 0
	}
	parts, err := p.Resolve(ctx)
	switch {
	case errors.Is(err, ErrSignIn):
		return ReadyNeedsSignIn, 0
	case errors.Is(err, ErrManual) || err == nil && len(parts) == 0:
		return ReadyBrowser, 0
	case err != nil || ctx.Err() != nil:
		return "", 0
	}
	if err := p.Stage(ctx, parts); err != nil {
		return "", 0
	}
	return ReadyStarted, p.Start(parts)
}

// WaitRetry waits for one retry slot. Cancellation always wins, and the delay list bounds
// retries without requiring a provider to implement timer handling.
func WaitRetry(ctx context.Context, backoff []time.Duration, attempt int) bool {
	if attempt < 0 || attempt >= len(backoff) || ctx.Err() != nil {
		return false
	}
	t := time.NewTimer(backoff[attempt])
	defer t.Stop()
	select {
	case <-t.C:
		return ctx.Err() == nil
	case <-ctx.Done():
		return false
	}
}
