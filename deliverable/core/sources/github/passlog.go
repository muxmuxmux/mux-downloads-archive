package github

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

// The people pass's log and summaries (github.md "Pass log"): every pass, step, wait, error and
// state change is logged with counts and endpoint kinds only, never a login, name, email,
// repository or organization; a stable hashed ID correlates entries when needed. The same
// summaries are kept with the pass's state for the settings' Details.

// Triggers of a pass.
const (
	TriggerManual      = "manual"
	TriggerScheduled   = "scheduled"
	TriggerFirstTime   = "first_time"
	TriggerScopeChange = "scope_change"
	TriggerRetry       = "retry"
)

// Skip reasons.
const (
	SkipFork       = "fork"
	SkipBig        = "too many contributors"
	SkipBot        = "bot"
	SkipAnonymous  = "anonymous"
	SkipComputing  = "202 pending"
	SkipEmpty      = "204 empty"
	SkipNotFound   = "404"
	SkipForbidden  = "403"
	SkipOrgOff     = "organization off"
	SkipIdenticon  = "identicon"
	SkipNoreply    = "noreply email"
	SkipUnlinked   = "unlinked email"
	SkipShared     = "shared email"
	SkipNoReadOrg  = "needs read:org"
	SkipSSO        = "single sign-on"
	SkipNoProfile  = "no profile"
	SkipNotChanged = "unchanged"
)

// StepStat is one step's summary.
type StepStat struct {
	Step        string         `json:"step"`
	Started     int64          `json:"started,omitempty"`
	Ended       int64          `json:"ended,omitempty"`
	In          int            `json:"in"`
	Out         int            `json:"out"`
	Requests    int            `json:"requests"`
	NotModified int            `json:"not_modified"`
	Errors      int            `json:"errors,omitempty"`
	Waits       int            `json:"waits,omitempty"`
	WaitedMS    int64          `json:"waited_ms,omitempty"`
	Skips       map[string]int `json:"skips,omitempty"`
	// Counts are what the step found, by kind: teams, members, avatars, emails, new, updated.
	Counts map[string]int `json:"counts,omitempty"`
}

func sortedCounts(m map[string]int) string {
	keys := make([]string, 0, len(m))
	for k, v := range m {
		if v > 0 {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%d %s", m[k], k))
	}
	return strings.Join(parts, ", ")
}

// Line says the step in words, for the settings' Details: "contributors: 36 in, 35 out, 72
// requests (10 not modified), skipped 1 202 pending".
func (s StepStat) Line() string {
	line := fmt.Sprintf("%s: %d in, %d out, %d requests (%d not modified)", s.Step, s.In, s.Out, s.Requests, s.NotModified)
	if c := sortedCounts(s.Counts); c != "" {
		line += "; " + c
	}
	if sk := sortedCounts(s.Skips); sk != "" {
		line += "; skipped " + sk
	}
	if s.Errors > 0 {
		line += fmt.Sprintf("; %d error%s", s.Errors, map[bool]string{true: "", false: "s"}[s.Errors == 1])
	}
	if s.WaitedMS >= 1000 {
		line += "; waited " + roundDur(time.Duration(s.WaitedMS)*time.Millisecond)
	}
	if s.Ended == 0 {
		line += " (running)"
	}
	return line
}

// PassSummary is a finished pass.
type PassSummary struct {
	Trigger     string     `json:"trigger"`
	Started     int64      `json:"started"`
	Ended       int64      `json:"ended"`
	Steps       []StepStat `json:"steps"`
	Requests    int        `json:"requests"`
	NotModified int        `json:"not_modified"`
	People      int        `json:"people"`
	New         int        `json:"new"`
	Updated     int        `json:"updated"`
	Links       int        `json:"links"`
	Errors      int        `json:"errors"`
}

// Line says the pass in words.
func (p PassSummary) Line() string {
	return fmt.Sprintf("%s pass: %d requests (%d not modified), %d people (%d new, %d updated), %d links, %d errors, took %s",
		triggerWords(p.Trigger), p.Requests, p.NotModified, p.People, p.New, p.Updated, p.Links, p.Errors,
		roundDur(time.Duration(p.Ended-p.Started)*time.Millisecond))
}

func triggerWords(t string) string {
	switch t {
	case TriggerManual:
		return "Manual"
	case TriggerFirstTime:
		return "First"
	case TriggerScopeChange:
		return "New permissions"
	case TriggerRetry:
		return "Retry"
	}
	return "Scheduled"
}

func roundDur(d time.Duration) string {
	switch {
	case d >= time.Hour:
		return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
	case d >= time.Minute:
		return fmt.Sprintf("%dm", int(d.Round(time.Minute).Minutes()))
	}
	return fmt.Sprintf("%ds", int(d.Round(time.Second).Seconds()))
}

// hid is a stable, short hashed ID of a name, for correlating log entries without the name.
func hid(s string) string {
	h := sha256.Sum256([]byte("most-github/" + lower(s)))
	return hex.EncodeToString(h[:4])
}

// endpointKind names a request's endpoint without its owner, repository, organization or login.
func endpointKind(path string) string {
	if i := strings.Index(path, "://"); i >= 0 {
		if j := strings.IndexByte(path[i+3:], '/'); j >= 0 {
			path = path[i+3+j:]
		}
	}
	path, _, _ = strings.Cut(path, "?")
	parts := strings.Split(strings.Trim(path, "/"), "/")
	switch {
	case len(parts) >= 4 && parts[0] == "repos":
		return "repo." + strings.Join(parts[3:], ".")
	case len(parts) == 5 && parts[0] == "orgs" && parts[2] == "teams":
		return "team." + parts[4]
	case len(parts) >= 3 && parts[0] == "orgs":
		return "org." + strings.Join(parts[2:], ".")
	case len(parts) >= 2 && parts[0] == "users":
		return "user.profile"
	}
	return strings.Join(parts, ".")
}

// statusOf is an error's HTTP status (0 when there was none).
func statusOf(err error) int {
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return apiErr.Status
	}
	var rl *RateLimitError
	if errors.As(err, &rl) {
		return 429
	}
	if errors.Is(err, ErrBadCredentials) {
		return 401
	}
	return 0
}

// retryPlan says what happens after an error.
func retryPlan(err error) string {
	switch {
	case isDBLocked(err):
		return "retried in seconds to minutes"
	case errors.Is(err, ErrBadCredentials):
		return "pass stops until the user signs in again"
	case isStop(err):
		return "pass pauses and continues after the rate limit"
	case skippable(err):
		return "item skipped; read again next pass"
	}
	return "pass stops; tried again in an hour"
}

// cur is the running step's summary, or nil.
func (a *Account) cur() *StepStat {
	if a.pass == nil || len(a.pass.Steps) == 0 {
		return nil
	}
	return &a.pass.Steps[len(a.pass.Steps)-1]
}

// skipped counts a skip of the running step.
func (a *Account) skipped(reason string, n int) {
	if s := a.cur(); s != nil && n > 0 {
		if s.Skips == nil {
			s.Skips = map[string]int{}
		}
		s.Skips[reason] += n
	}
}

// counted adds to a count of the running step.
func (a *Account) counted(kind string, n int) {
	if s := a.cur(); s != nil && n != 0 {
		if s.Counts == nil {
			s.Counts = map[string]int{}
		}
		s.Counts[kind] += n
	}
}

func (a *Account) items(in, out int) {
	if s := a.cur(); s != nil {
		s.In += in
		s.Out += out
	}
}

// requestFailed logs a failed request with its status, endpoint kind and retry plan.
func (a *Account) requestFailed(kind string, err error) {
	if s := a.cur(); s != nil {
		s.Errors++
	}
	step := ""
	if s := a.cur(); s != nil {
		step = s.Step
	}
	a.log.Warn().Str("step", step).Str("endpoint", kind).Int("status", statusOf(err)).Str("retry", retryPlan(err)).
		Msg("GitHub people pass request failed")
}

// WaitState is why the pass is waiting and until when, for the settings.
type WaitState struct {
	Reason string    `json:"reason,omitempty"`
	Until  time.Time `json:"-"`
}

func (a *Account) setWait(reason string, until time.Time) {
	a.logMu.Lock()
	a.waiting = WaitState{Reason: reason, Until: until}
	a.logMu.Unlock()
}

func (a *Account) waitState() WaitState {
	a.logMu.Lock()
	defer a.logMu.Unlock()
	return a.waiting
}

// noteLimit logs, once per window and resource, a rate limit that runs low (under a fifth).
func (a *Account) noteLimit(resource string, limit, remaining int, reset time.Time) {
	if limit <= 0 || remaining < 0 || remaining*5 >= limit {
		return
	}
	if resource == "" {
		resource = ResourceREST
	}
	key := resource + "/" + fmt.Sprint(reset.Unix())
	// Called under the client's lock: only logMu here, never mu.
	a.logMu.Lock()
	seen := a.lowNoted[key]
	if a.lowNoted == nil {
		a.lowNoted = map[string]bool{}
	}
	a.lowNoted[key] = true
	a.logMu.Unlock()
	if !seen {
		a.log.Info().Str("resource", resource).Int("limit", limit).Int("remaining", remaining).Time("reset", reset).
			Msg("GitHub rate limit running low")
	}
}
