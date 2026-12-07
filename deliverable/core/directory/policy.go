package directory

import (
	"context"
	"strings"
	"time"

	"most/core/store"
)

// Policy is one network's limits (directory.md "Rate limits"). Zero per-day values mean none;
// Local networks answer from the device and are never limited.
type Policy struct {
	// Directory pass.
	PageSize      int
	PagePause     time.Duration
	DirectoryDay  int // directory requests per account per day; 0 disables directory sync
	TriggerMinGap time.Duration
	// Live search.
	MinChars  int
	Debounce  time.Duration
	SearchMin int // per minute
	SearchDay int
	// Lookups.
	LookupDay int
	LookupGap time.Duration
	// Local is true when the network's directory and search are read from the device.
	Local bool
	// DefaultMode is the sync mode of a new account.
	DefaultMode string
}

// Sync modes (directory.md "Sync modes").
const (
	ModeOff      = "off"
	ModeOnDemand = "on_demand"
	ModeWeekly   = "weekly"
)

// Policies by network.
var Policies = map[string]Policy{
	"steam": {Local: true, DefaultMode: ModeOnDemand},
	"whatsapp": {DirectoryDay: 0, TriggerMinGap: 10 * time.Minute, MinChars: 1, Debounce: 150 * time.Millisecond,
		LookupDay: 20, LookupGap: 10 * time.Second, Local: true, DefaultMode: ModeWeekly},
	"telegram": {DirectoryDay: 4, TriggerMinGap: 6 * time.Hour, MinChars: 3, Debounce: 500 * time.Millisecond,
		SearchMin: 10, SearchDay: 150, LookupDay: 30, DefaultMode: ModeWeekly},
	"gmessages": {DirectoryDay: 2, TriggerMinGap: 24 * time.Hour, LookupDay: 20, DefaultMode: ModeWeekly},
	"slack": {PageSize: 200, PagePause: 10 * time.Second, DirectoryDay: 50, TriggerMinGap: 6 * time.Hour,
		MinChars: 2, Debounce: 400 * time.Millisecond, SearchMin: 10, SearchDay: 200, LookupDay: 50, DefaultMode: ModeWeekly},
	"messenger": {MinChars: 3, Debounce: 900 * time.Millisecond, SearchMin: 4, SearchDay: 40, LookupDay: 20, DefaultMode: ModeOnDemand},
	"linkedin":  {MinChars: 3, Debounce: time.Second, SearchMin: 3, SearchDay: 25, LookupDay: 10, DefaultMode: ModeOnDemand},
	// Signal: no directory and no search; only single phone lookups by contact discovery, which
	// Signal's servers meter per account (directory.md "Signal contact discovery").
	"signal": {LookupDay: 10, LookupGap: 30 * time.Second, DefaultMode: ModeOnDemand},
}

// PolicyOf returns a network's policy; unknown networks get no directory and a strict search.
func PolicyOf(network string) Policy {
	if p, ok := Policies[network]; ok {
		return p
	}
	return Policy{MinChars: 3, Debounce: time.Second, SearchMin: 3, SearchDay: 20, LookupDay: 10, DefaultMode: ModeOnDemand}
}

// Weekly is the full-pass interval; Jitter spreads accounts apart.
const (
	Weekly = 7 * 24 * time.Hour
	Jitter = 12 * time.Hour
)

// State is an account's directory state, kept in most_source_state under dir/ keys
// (data-model.md "Storage layout").
type State struct {
	Mode          string           `json:"mode"`
	Gen           int64            `json:"gen"`
	Cursor        string           `json:"cursor"`
	PassOpen      bool             `json:"pass_open"`
	FinishPending bool             `json:"finish_pending,omitempty"`
	PassStarted   int64            `json:"pass_started"`
	LastFull      int64            `json:"last_full"`
	NextTS        int64            `json:"next_ts"`
	BackoffUntil  int64            `json:"backoff_until"`
	BackoffS      int64            `json:"backoff_s"`
	Day           string           `json:"day"`
	Used          map[string]int   `json:"used"` // directory, search, lookup, forced
	Count         int              `json:"count"`
	LastError     string           `json:"last_error"`
	Notice        string           `json:"notice"`
	Triggers      map[string]int64 `json:"triggers"`
	LastLookup    int64            `json:"last_lookup"`
	SearchTimes   []int64          `json:"search_times"` // the last minute's searches
	PassSeen      int              `json:"pass_seen"`
	// Rosters is each roster job's progress, by job name (directory.md "Rosters").
	Rosters map[string]*RosterState `json:"rosters,omitempty"`
}

const stateKey = "dir/state"

// LoadState reads an account's state, with the network's default mode for a new account.
func LoadState(ctx context.Context, st *store.Store, accountID, network string) (*State, error) {
	s := &State{}
	ok, err := st.SourceStateJSON(ctx, accountID, stateKey, s)
	if err != nil {
		return nil, err
	}
	if !ok || s.Mode == "" {
		s.Mode = PolicyOf(network).DefaultMode
	}
	if s.Used == nil {
		s.Used = map[string]int{}
	}
	if s.Triggers == nil {
		s.Triggers = map[string]int64{}
	}
	return s, nil
}

// Save writes an account's state.
func (s *State) Save(ctx context.Context, st *store.Store, accountID string) error {
	return st.SetSourceStateJSON(ctx, accountID, stateKey, s)
}

// day is the local calendar day of t.
func day(t time.Time) string { return t.Local().Format("2006-01-02") }

// rollDay resets the day's counters on a new local day.
func (s *State) rollDay(now time.Time) {
	if d := day(now); s.Day != d {
		s.Day = d
		s.Used = map[string]int{}
	}
}

// UsedToday returns the day's count of a kind of request.
func (s *State) UsedToday(now time.Time, kind string) int {
	s.rollDay(now)
	return s.Used[kind]
}

func (s *State) use(now time.Time, kind string) {
	s.rollDay(now)
	s.Used[kind]++
}

// BackingOff reports whether the account is waiting after a rate limit or challenge.
func (s *State) BackingOff(now time.Time) bool { return s.BackoffUntil > now.UnixMilli() }

// Fail records a failed request: rate limits, challenges and authentication errors start or
// extend the backoff (the stated wait, else 1 hour, doubling up to 7 days), and a challenge also
// turns the mode to on demand. It reports whether the error stopped the account.
func (s *State) Fail(now time.Time, err error) bool {
	err = Classify(err)
	s.LastError = err.Error()
	var wait time.Duration
	var rl *RateLimitError
	switch {
	case errorsAs(err, &rl) && rl.Wait > 0:
		wait = rl.Wait
	case isAny(err, ErrRateLimited, ErrChallenge, ErrAuth):
		wait = time.Hour
		if s.BackoffS > 0 {
			wait = min(2*time.Duration(s.BackoffS)*time.Second, 7*24*time.Hour)
		}
	default:
		return false
	}
	s.BackoffS = int64(wait / time.Second)
	s.BackoffUntil = now.Add(wait).UnixMilli()
	if isAny(err, ErrChallenge) && s.Mode != ModeOff {
		s.Mode = ModeOnDemand
		s.Notice = "The network asked to verify the account, so contact sync is now on demand"
	}
	return true
}

// Succeed clears the backoff after a request that worked.
func (s *State) Succeed() {
	s.BackoffS, s.BackoffUntil, s.LastError = 0, 0, ""
}

// Status is the state shown in settings and the connection doctor.
type Status struct {
	AccountID    string `json:"account_id"`
	Network      string `json:"network"`
	Mode         string `json:"mode"`
	CanList      bool   `json:"can_list"`
	CanSearch    bool   `json:"can_search"`
	Count        int    `json:"count"`
	LastFull     int64  `json:"last_full"`
	NextTS       int64  `json:"next_ts"`
	PassOpen     bool   `json:"pass_open"`
	BackoffUntil int64  `json:"backoff_until"`
	Directory    int    `json:"directory_today"`
	DirectoryDay int    `json:"directory_budget"`
	Searches     int    `json:"searches_today"`
	SearchDay    int    `json:"search_budget"`
	Lookups      int    `json:"lookups_today"`
	LastError    string `json:"last_error,omitempty"`
	Notice       string `json:"notice,omitempty"`
}

// StatusOf summarizes an account's state.
func StatusOf(t Target, s *State, now time.Time) *Status {
	p := PolicyOf(t.Network())
	return &Status{
		AccountID: t.AccountID(), Network: t.Network(), Mode: s.Mode, CanList: t.CanList(), CanSearch: t.CanSearch(),
		Count: s.Count, LastFull: s.LastFull, NextTS: s.NextTS, PassOpen: s.PassOpen, BackoffUntil: s.BackoffUntil,
		Directory: s.UsedToday(now, "directory"), DirectoryDay: p.DirectoryDay,
		Searches: s.UsedToday(now, "search"), SearchDay: p.SearchDay, Lookups: s.UsedToday(now, "lookup"),
		LastError: s.LastError, Notice: s.Notice,
	}
}

// LooksLikeIdentifier reports what kind of complete identifier a query is: "phone" (international
// number), "username" (@name or t.me link), "email", or "".
func LooksLikeIdentifier(q string) string {
	q = strings.TrimSpace(q)
	switch {
	case strings.HasPrefix(q, "+") && len(digits(q)) >= 8 && len(digits(q)) <= 15 && onlyPhoneChars(q):
		return "phone"
	case strings.HasPrefix(q, "@") && len(q) >= 5 && !strings.ContainsAny(q, " "), strings.HasPrefix(q, "t.me/"), strings.HasPrefix(q, "https://t.me/"):
		return "username"
	case strings.Count(q, "@") == 1 && strings.Contains(q[strings.Index(q, "@"):], ".") && !strings.ContainsAny(q, " ") && !strings.HasPrefix(q, "@"):
		return "email"
	}
	return ""
}

func digits(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func onlyPhoneChars(s string) bool {
	for _, r := range s {
		if !strings.ContainsRune("+0123456789 -().", r) {
			return false
		}
	}
	return true
}
