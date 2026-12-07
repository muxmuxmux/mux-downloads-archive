// Package outbound sends confirmed message broadcasts (outbound.md "Broadcasts"): one recipient at a
// time per network, throttled with random delays and an hourly cap, from a queue that survives
// restarts. It never creates a broadcast; the API does that only after the user's confirmation.
package outbound

import (
	"context"
	"errors"
	"math/rand/v2"
	"strings"
	"sync"
	"time"

	"most/core/store"
)

// ErrOffline means the recipient's account cannot send right now; the recipient stays queued.
var ErrOffline = errors.New("account is not connected")

// ErrRouteUnavailable marks a readiness error proving that a reviewed route can no longer be
// used. Only such an error fails a reviewed lane before submission. Any other readiness error,
// such as a busy or failing local database, leaves the lane queued for a later check.
var ErrRouteUnavailable = errors.New("the reviewed route is no longer available")

type routeError struct{ msg string }

func (e routeError) Error() string        { return e.msg }
func (e routeError) Is(target error) bool { return target == ErrRouteUnavailable }

// RouteUnavailable returns a route-validation error with a user-facing reason. It matches
// ErrRouteUnavailable with errors.Is.
func RouteUnavailable(reason string) error { return routeError{reason} }

// Sender sends one message through the same path as the composer's Send.
type Sender interface {
	// Ready returns nil when the conversation's account can send now, or an error wrapping
	// ErrOffline while it cannot.
	Ready(ctx context.Context, conv *store.Conversation) error
	// Send sends text in the conversation and returns the sent item's native ID.
	Send(ctx context.Context, conv *store.Conversation, text string) (string, error)
}

// ReviewedSender sends a saved Blast through its frozen route, retaining the source item before submission.
type ReviewedSender interface {
	ReadyReviewed(context.Context, *store.Conversation, *store.BroadcastRecipient) error
	SendReviewed(context.Context, *store.Conversation, *store.BroadcastRecipient) error
}

// Throttle limits (outbound.md "Ban safety").
const (
	MinDelay   = 20 * time.Second
	MaxDelay   = 60 * time.Second
	MetaCap    = 30 // broadcast sends per hour on a Meta network
	DefaultCap = 60 // broadcast sends per hour on any other network
	// OfflineRetry is how often a recipient waiting for its account is checked again.
	OfflineRetry = 30 * time.Second
	// MaxCheckRetry caps the backoff after readiness checks that failed for a transient reason.
	MaxCheckRetry = 10 * time.Minute
	// A reviewed recipient needs attention after this many transient readiness failures, or
	// this long after the first one, whichever comes first.
	AttentionChecks = 8
	AttentionAfter  = 30 * time.Minute
)

// User-facing reasons for a reviewed recipient waiting on a transient readiness failure.
const (
	WaitStorageBusy = "the app's storage is busy"
	WaitCheckRoute  = "checking the route"
)

// waitReason is a short reason for a transient readiness error; raw errors stay out of the UI.
func waitReason(err error) string {
	msg := strings.ToLower(err.Error())
	for _, busy := range []string{"database is locked", "database table is locked", "sqlite_busy", "busy"} {
		if strings.Contains(msg, busy) {
			return WaitStorageBusy
		}
	}
	return WaitCheckRoute
}

// MetaNetworks are the networks with Meta's bulk-send detection.
var MetaNetworks = map[string]bool{"whatsapp": true, "messenger": true, "instagram": true}

// HourlyCap is the hard cap of broadcast sends per hour on a network.
func HourlyCap(network string) int {
	if MetaNetworks[network] {
		return MetaCap
	}
	return DefaultCap
}

// Runner sends queued broadcast recipients.
type Runner struct {
	Store  *store.Store
	Sender Sender
	// Now and Delay are replaceable for tests.
	Now   func() time.Time
	Delay func() time.Duration

	mu     sync.Mutex
	nextAt map[string]time.Time // per network: no broadcast send before this time
	inited map[string]bool
	// checks holds reviewed lanes whose readiness check failed for a transient reason.
	checks map[int64]checkRetry
}

type checkRetry struct {
	failures int
	first    time.Time
	at       time.Time
}

// forgetCheck drops a recipient's readiness-check backoff, in memory and in the store.
func (r *Runner) forgetCheck(ctx context.Context, id int64) {
	if _, ok := r.checks[id]; ok {
		delete(r.checks, id)
		_ = r.Store.ClearBlastCheck(ctx, id)
	}
}

// checkBackoff is the wait after the given number of consecutive transient readiness failures.
func checkBackoff(failures int) time.Duration {
	d := OfflineRetry
	for i := 1; i < failures && d < MaxCheckRetry; i++ {
		d *= 2
	}
	return min(d, MaxCheckRetry)
}

// NewRunner returns a runner with the real clock and random delays.
func NewRunner(st *store.Store, sender Sender) *Runner {
	return &Runner{Store: st, Sender: sender, Now: time.Now, Delay: func() time.Duration {
		return MinDelay + time.Duration(rand.Int64N(int64(MaxDelay-MinDelay)+1))
	}}
}

// Start prepares the queue after a start: a send left in progress is marked failed, never resent.
func (r *Runner) Start(ctx context.Context) (int64, error) {
	return r.Store.RecoverInterruptedSends(ctx)
}

// Step sends at most one due recipient per network and returns when it should run again (zero
// when nothing is queued). Each account is a separate lane in review order: a recipient waiting
// for one account does not hold back recipients of another account on the same network, while
// the network's throttle and hourly cap still allow one send per network at a time.
func (r *Runner) Step(ctx context.Context) (time.Time, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.nextAt == nil {
		r.nextAt, r.inited = map[string]time.Time{}, map[string]bool{}
	}
	if r.checks == nil {
		// The backoff and its caps continue across restarts.
		saved, err := r.Store.BlastChecks(ctx)
		if err != nil {
			return time.Time{}, err
		}
		r.checks = make(map[int64]checkRetry, len(saved))
		for id, c := range saved {
			r.checks[id] = checkRetry{failures: c.Failures, first: time.UnixMilli(c.FirstTS), at: time.UnixMilli(c.NextTS)}
		}
	}
	queued, err := r.Store.QueuedRecipients(ctx)
	if err != nil || len(queued) == 0 {
		return time.Time{}, err
	}
	var next time.Time
	later := func(t time.Time) {
		if next.IsZero() || t.Before(next) {
			next = t
		}
	}
	live := make(map[int64]bool, len(queued))
	for _, rc := range queued {
		live[rc.ID] = true
	}
	for id := range r.checks {
		if !live[id] {
			r.forgetCheck(ctx, id)
		}
	}
	tried := map[[2]string]bool{} // network and account lanes that had their turn this step
	held := map[string]bool{}     // networks whose throttle or hourly cap holds every lane
	for _, rc := range queued {
		if ctx.Err() != nil {
			break
		}
		if held[rc.Network] {
			continue
		}
		conv, err := r.Store.GetConversation(ctx, rc.ConversationID)
		if err != nil {
			return next, err
		}
		account := rc.FrozenAccountID
		if account == "" && conv != nil {
			account = conv.AccountID
		}
		lane := [2]string{rc.Network, account}
		if tried[lane] {
			continue
		}
		tried[lane] = true
		now := r.Now()
		if !r.inited[rc.Network] {
			r.inited[rc.Network] = true
			// After a restart the throttle continues from the last send on each network.
			if last, err := r.Store.LastBroadcastSend(ctx, rc.Network); err == nil && last > 0 {
				if t := time.UnixMilli(last).Add(MinDelay); t.After(r.nextAt[rc.Network]) {
					r.nextAt[rc.Network] = t
				}
			}
		}
		if at := r.nextAt[rc.Network]; now.Before(at) {
			held[rc.Network] = true
			later(at)
			continue
		}
		n, oldest, err := r.Store.BroadcastSendsSince(ctx, rc.Network, now.Add(-time.Hour).UnixMilli())
		if err != nil {
			return next, err
		}
		if n >= HourlyCap(rc.Network) {
			held[rc.Network] = true
			later(time.UnixMilli(oldest).Add(time.Hour))
			continue
		}
		if c, ok := r.checks[rc.ID]; ok && now.Before(c.at) {
			later(c.at)
			continue
		}
		frozen := rc.Reviewed()
		addressed := (rc.BlastGroupID != 0 || rc.PersonMultiSend) && rc.AddressRoute != ""
		if !addressed && conv == nil {
			if err = r.Store.FailRecipient(ctx, rc.ID, "the chat no longer exists"); err != nil {
				return next, err
			}
			later(now) // the next recipient on this account can go now
			continue
		}
		if frozen && !addressed && (conv.AccountID != rc.FrozenAccountID || conv.NativeID != rc.FrozenConversationNativeID) {
			if err = r.Store.FailRecipient(ctx, rc.ID, "the reviewed chat is no longer available"); err != nil {
				return next, err
			}
			later(now)
			continue
		}
		reviewed, supportsReview := r.Sender.(ReviewedSender)
		switch {
		case !frozen:
			err = r.Sender.Ready(ctx, conv)
		case supportsReview:
			err = reviewed.ReadyReviewed(ctx, conv, rc)
		default:
			err = RouteUnavailable("the reviewed route is unavailable")
		}
		if err != nil {
			retry := now.Add(OfflineRetry)
			if frozen {
				switch {
				case errors.Is(err, ErrOffline):
					r.forgetCheck(ctx, rc.ID)
					err = r.Store.MarkSavedRecipientWaiting(ctx, rc.ID)
				case errors.Is(err, ErrRouteUnavailable):
					r.forgetCheck(ctx, rc.ID)
					err = r.Store.FailRecipient(ctx, rc.ID, ErrRouteUnavailable.Error())
				default:
					// Nothing has been handed to a provider yet, so checking again later
					// cannot duplicate a send. The lane waits with a growing backoff, then
					// needs the user's attention.
					c := r.checks[rc.ID]
					c.failures++
					if c.first.IsZero() {
						c.first = now
					}
					c.at = now.Add(checkBackoff(c.failures))
					r.checks[rc.ID] = c
					// Persisting is best effort: the lane still waits in memory if it fails.
					_ = r.Store.SetBlastCheck(ctx, rc.ID, store.BlastCheck{Failures: c.failures,
						FirstTS: c.first.UnixMilli(), NextTS: c.at.UnixMilli()})
					reason := waitReason(err)
					if c.failures >= AttentionChecks || now.Sub(c.first) >= AttentionAfter {
						if r.Store.MarkRecipientNeedsAttention(ctx, rc.ID, reason) == nil {
							r.forgetCheck(ctx, rc.ID)
							continue
						}
					} else {
						// The status is informative; a failed write leaves the lane pending.
						_ = r.Store.MarkRecipientCheckWaiting(ctx, rc.ID, reason)
					}
					retry, err = c.at, nil
				}
				if err != nil {
					return next, err
				}
			}
			later(retry)
			continue
		}
		r.forgetCheck(ctx, rc.ID)
		ok, err := r.Store.MarkRecipientSending(ctx, rc.ID)
		if err != nil {
			return next, err
		} else if !ok {
			later(now)
			continue
		}
		if frozen {
			sendErr := reviewed.SendReviewed(ctx, conv, rc)
			if rc.PersonMultiSend && errors.Is(sendErr, ErrOffline) {
				waiting, waitErr := r.Store.WaitPersonMultiSendBeforeSubmission(ctx, rc.ID)
				if waitErr != nil {
					return next, waitErr
				}
				if waiting {
					later(now.Add(OfflineRetry))
					continue
				}
			}
			err = r.Store.FinishSavedRecipient(ctx, rc.ID, sendErr)
		} else {
			nativeID, sendErr := r.Sender.Send(ctx, conv, rc.Text)
			err = r.Store.FinishRecipient(ctx, rc.ID, nativeID, sendErr)
		}
		if err != nil {
			return next, err
		}
		at := r.Now().Add(r.Delay())
		r.nextAt[rc.Network] = at
		held[rc.Network] = true
		later(at)
	}
	return next, nil
}
