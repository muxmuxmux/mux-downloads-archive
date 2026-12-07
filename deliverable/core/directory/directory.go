// Package directory imports each chat account's contact directory and runs live people searches
// against the networks, within per-network rate limits and daily budgets (directory.md).
//
// The package knows nothing about bridgev2: a network is reached through a Target, which the core
// builds from a connector login (api/directorytargets.go). Everything a directory, a search or a
// lookup returns is written to the store as identities with provenance, so knowledge accumulates.
package directory

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"most/core/store"
)

// Entry is one person a network returned.
type Entry struct {
	store.DirectoryEntry
	// UserID is the network's own user ID, for starting a chat or adding the identity.
	UserID string
	// SearchAvatar is the exact login's photo callback for this live result, if supplied.
	SearchAvatar func(context.Context) ([]byte, error) `json:"-"`
}

type PageCompletion uint8

const (
	PageContinues PageCompletion = iota
	PageComplete
	PagePartial
	PageCapped
)

// Page carries the source's evidence about whether finishing the pass may remove old entries.
type Page struct {
	Entries    []Entry
	Next       string
	Completion PageCompletion
}

// Target is one logged-in account a directory or search can use.
type Target interface {
	Network() string
	AccountID() string
	// CanList, CanSearch and CanResolve say which of the calls below the account supports.
	CanList() bool
	CanSearch() bool
	CanResolve(identifier string) bool
	// ListPage returns one page from cursor ("" for the first page). pageSize 0 asks for one list.
	ListPage(ctx context.Context, cursor string, pageSize int) (Page, error)
	// Search returns the people matching a typed query.
	Search(ctx context.Context, query string) ([]Entry, error)
	// Resolve looks up one complete identifier (a phone number, a username, an email address).
	Resolve(ctx context.Context, identifier string) (*Entry, error)
}

// Network errors that stop an account's requests (directory.md "Rate limits").
var (
	// ErrRateLimited is a rate-limit answer; RateLimitError carries the wait the network stated.
	ErrRateLimited = errors.New("rate limited")
	// ErrChallenge is a challenge or checkpoint; it also turns the account's mode to on demand.
	ErrChallenge = errors.New("challenge")
	// ErrAuth is an authentication error.
	ErrAuth = errors.New("not authorized")
)

// RateLimitError is a rate-limit answer with the wait the network stated, if any.
type RateLimitError struct {
	Wait time.Duration
	Err  error
}

func (e *RateLimitError) Error() string {
	return fmt.Sprintf("rate limited (wait %v): %v", e.Wait, e.Err)
}
func (e *RateLimitError) Unwrap() error { return ErrRateLimited }

// Classify maps a connector error to the errors above by its text, for connectors that do not
// type their errors. It returns err unchanged when nothing matches.
func Classify(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, ErrRateLimited) || errors.Is(err, ErrChallenge) || errors.Is(err, ErrAuth) {
		return err
	}
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "flood_wait"):
		return &RateLimitError{Wait: floodWait(msg), Err: err}
	case strings.Contains(msg, "429"), strings.Contains(msg, "rate limit"), strings.Contains(msg, "ratelimit"),
		strings.Contains(msg, "rate_limit"), strings.Contains(msg, "too many requests"), strings.Contains(msg, "limit_exceeded"):
		return &RateLimitError{Err: err}
	case strings.Contains(msg, "checkpoint"), strings.Contains(msg, "challenge"), strings.Contains(msg, "captcha"):
		return fmt.Errorf("%w: %v", ErrChallenge, err)
	case strings.Contains(msg, "invalid_auth"), strings.Contains(msg, "not logged in"), strings.Contains(msg, "401"),
		strings.Contains(msg, "unauthorized"), strings.Contains(msg, "m_unknown_token"):
		return fmt.Errorf("%w: %v", ErrAuth, err)
	}
	return err
}

func errorsAs(err error, target any) bool { return errors.As(err, target) }

func isAny(err error, targets ...error) bool {
	for _, t := range targets {
		if errors.Is(err, t) {
			return true
		}
	}
	return false
}

// floodWait reads Telegram's FLOOD_WAIT_<seconds>.
func floodWait(msg string) time.Duration {
	i := strings.Index(msg, "flood_wait_")
	if i < 0 {
		return 0
	}
	n := 0
	for _, r := range msg[i+len("flood_wait_"):] {
		if r < '0' || r > '9' {
			break
		}
		n = n*10 + int(r-'0')
	}
	return time.Duration(n) * time.Second
}
