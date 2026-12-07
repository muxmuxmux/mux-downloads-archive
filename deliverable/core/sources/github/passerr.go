package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"
)

// Error classes of the people pass (github.md "Pass log"): what kind of failure stopped a step,
// said without personal data, and how soon it is tried again.

// Error classes.
const (
	ErrClassDBLocked    = "db_locked"
	ErrClassCtxCanceled = "ctx_canceled"
	ErrClassHTTP        = "http"
	ErrClassNetwork     = "network"
	ErrClassDecode      = "decode"
	ErrClassOther       = "other"
)

// localRetries are the waits before each retry of a step that failed on the local database.
var localRetries = []time.Duration{2 * time.Second, 5 * time.Second, 15 * time.Second, 30 * time.Second, time.Minute, 2 * time.Minute}

// peopleStartDelay holds the runner after the core starts (github.md "Schedule"); tests shorten it.
var peopleStartDelay = 90 * time.Second

// localRetryAfter is when the runner tries a pass again after local retries ran out.
const localRetryAfter = 2 * time.Minute

// isDBLocked reports a SQLite busy or locked error: another writer (a bridge at startup) holds the
// database longer than the busy timeout.
func isDBLocked(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "database is locked") || strings.Contains(msg, "database table is locked") ||
		strings.Contains(msg, "sqlite_busy") || strings.Contains(msg, "database is busy")
}

// errClass names an error's class and says it in a short message without personal data: no URL,
// login, repository or organization, only the status, endpoint kind or Go type.
func errClass(err error) (string, string) {
	var apiErr *APIError
	var rl *RateLimitError
	var syntax *json.SyntaxError
	var typ *json.UnmarshalTypeError
	var netErr net.Error
	switch {
	case err == nil:
		return "", ""
	case isDBLocked(err):
		return ErrClassDBLocked, "database is locked"
	case errors.Is(err, context.Canceled):
		return ErrClassCtxCanceled, "cancelled"
	case errors.Is(err, context.DeadlineExceeded):
		return ErrClassCtxCanceled, "deadline exceeded"
	case errors.Is(err, ErrBadCredentials):
		return ErrClassHTTP, "status 401"
	case errors.As(err, &rl):
		return ErrClassHTTP, "rate limited"
	case errors.As(err, &apiErr):
		return ErrClassHTTP, fmt.Sprintf("status %d", apiErr.Status)
	case errors.As(err, &syntax), errors.As(err, &typ), strings.HasPrefix(err.Error(), "decode "):
		// "decode repo.commits: …": the endpoint kind only, never the JSON's text.
		kind := ""
		if rest, ok := strings.CutPrefix(err.Error(), "decode "); ok {
			kind, _, _ = strings.Cut(rest, ":")
		}
		return ErrClassDecode, strings.TrimSpace("bad JSON " + kind)
	case errors.As(err, &netErr):
		if netErr.Timeout() {
			return ErrClassNetwork, "timeout"
		}
		return ErrClassNetwork, "connection failed"
	}
	return ErrClassOther, fmt.Sprintf("%T", err)
}
