package directory

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"most/core/store"
)

// Live runs live people searches while the user types (directory.md "Live search"): debounced,
// within each network's per-minute cap and daily budget, cancelled when the query changes, and
// answered from a 5-minute cache when the new query extends an earlier one. Results are stored as
// identities with search (or lookup) provenance before they are shown.
type Live struct {
	Store *store.Store
	// Context cancels pending work when Core closes. Nil uses the background context.
	Context context.Context
	// Emit receives each account's results.
	Emit func(Result)
	// PersonOf returns the person of a new identity (people.Resolve), so a hit can be opened at once.
	PersonOf func(ctx context.Context, identityID int64) int64
	// Now is the clock; nil means time.Now.
	Now func() time.Time
	// Fold compares names case- and accent-insensitively; nil means strings.ToLower.
	Fold func(string) string
	// HasLocalAvatar checks the private blob store without requesting media.
	HasLocalAvatar func(string) bool

	mu           sync.Mutex
	runs         map[string]context.CancelFunc
	cache        map[string][]cached // account → recent searches
	state        sync.Mutex          // serializes state load, change and save
	previewSlots chan struct{}       // bounds connector photo callbacks across queries and accounts
}

// Result is one account's answer to a live search.
type Result struct {
	SearchID  string `json:"search_id"`
	Network   string `json:"network"`
	AccountID string `json:"account_id"`
	Query     string `json:"query"`
	// State is done, limited (budget spent), backoff (the network asked us to wait) or error.
	State string `json:"state"`
	Error string `json:"error,omitempty"`
	Hits  []*Hit `json:"results"`
}

// Hit is one person a network returned, already stored as an identity.
type Hit struct {
	IdentityID    int64  `json:"identity_id"`
	PersonID      int64  `json:"person_id,omitempty"`
	UserID        string `json:"user_id"`
	Name          string `json:"name"`
	Handle        string `json:"handle,omitempty"`
	Network       string `json:"network"`
	AccountID     string `json:"account_id"`
	Avatar        string `json:"avatar,omitempty"`
	AvatarPreview []byte `json:"avatar_preview,omitempty"`
	searchAvatar  func(context.Context) ([]byte, error)
	// Score ranks the hit in hub search, on the local results' scale (views.md "Ranking"); the
	// API fills it.
	Score float64 `json:"score,omitempty"`
}

// Pending names an account whose results will follow.
type Pending struct {
	Network   string `json:"network"`
	AccountID string `json:"account_id"`
}

type cached struct {
	query string
	at    time.Time
	hits  []*Hit
}

const cacheFor = 5 * time.Minute

func (l *Live) now() time.Time {
	if l.Now != nil {
		return l.Now()
	}
	return time.Now()
}

func (l *Live) fold(s string) string {
	if l.Fold != nil {
		return l.Fold(s)
	}
	return strings.ToLower(s)
}

// Cancel stops a search's pending requests.
func (l *Live) Cancel(searchID string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if c := l.runs[searchID]; c != nil {
		c()
		delete(l.runs, searchID)
	}
}

// Start begins a live search on every target that can answer the query. A new search cancels the
// previous ones, since the user typed again. exclude holds identity IDs the local results already
// show.
func (l *Live) Start(searchID, query string, targets []Target, exclude map[int64]bool) []Pending {
	query = strings.TrimSpace(query)
	l.mu.Lock()
	for id, c := range l.runs {
		c()
		delete(l.runs, id)
	}
	if l.runs == nil {
		l.runs = map[string]context.CancelFunc{}
	}
	parent := l.Context
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	l.runs[searchID] = cancel
	if l.previewSlots == nil {
		l.previewSlots = make(chan struct{}, 2)
	}
	previewSlots := l.previewSlots
	l.mu.Unlock()

	out := []Pending{}
	for _, t := range targets {
		p := PolicyOf(t.Network())
		lookup, allowed := liveRoute(t, query, max(p.MinChars, 1))
		if !allowed {
			continue
		}
		out = append(out, Pending{Network: t.Network(), AccountID: t.AccountID()})
		go func(t Target) {
			select {
			case <-ctx.Done():
				return
			case <-time.After(p.Debounce):
			}
			res := l.run(ctx, searchID, t, query, lookup, false, exclude)
			if ctx.Err() != nil || l.Emit == nil {
				return
			}
			l.Emit(res)
			if lookup || res.State != "done" {
				return
			}
			if update, ok := l.withAvatarPreviews(ctx, res, previewSlots); ok && ctx.Err() == nil {
				l.Emit(update)
			}
		}(t)
	}
	return out
}

// Now runs one explicit search on one account (the "Search <network> for …" tap): outside the
// per-minute cap, within a hard daily ceiling of twice the budget.
func (l *Live) RunNow(ctx context.Context, searchID string, t Target, query string, exclude map[int64]bool) Result {
	query = strings.TrimSpace(query)
	lookup, allowed := liveRoute(t, query, 1)
	if !allowed {
		return Result{SearchID: searchID, Network: t.Network(), AccountID: t.AccountID(), Query: query, State: "done", Hits: []*Hit{}}
	}
	return l.run(ctx, searchID, t, query, lookup, true, exclude)
}

func liveRoute(t Target, query string, minChars int) (lookup, allowed bool) {
	kind := LooksLikeIdentifier(query)
	if t.Network() == "gmessages" && kind != "phone" {
		return false, false
	}
	lookup = kind != "" && t.CanResolve(query)
	return lookup, lookup || (t.CanSearch() && len([]rune(query)) >= minChars)
}

func (l *Live) run(ctx context.Context, searchID string, t Target, query string, lookup, forced bool, exclude map[int64]bool) Result {
	res := Result{SearchID: searchID, Network: t.Network(), AccountID: t.AccountID(), Query: query, State: "done", Hits: []*Hit{}}
	now := l.now()

	if !lookup {
		if hits, ok := l.fromCache(res.AccountID, res.Network, query, now); ok {
			res.Hits = l.visibleHits(ctx, res.AccountID, res.Network, hits, exclude)
			return res
		}
	}
	if state, err := l.claimRequest(ctx, t, now, lookup, forced); err != nil {
		res.State = state
		if res.State != "backoff" {
			res.Error = err.Error()
		}
		return res
	}

	callCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var entries []Entry
	var err error
	if lookup {
		var e *Entry
		if e, err = t.Resolve(callCtx, query); e != nil {
			entries = []Entry{*e}
		}
	} else {
		entries, err = t.Search(callCtx, query)
	}
	if ctx.Err() != nil {
		res.State = "cancelled"
		return res
	}
	l.state.Lock()
	if st, lerr := LoadState(context.Background(), l.Store, t.AccountID(), t.Network()); lerr == nil {
		if err != nil {
			if st.Fail(l.now(), err) {
				res.State = "backoff"
			}
		} else {
			st.Succeed()
		}
		_ = st.Save(context.Background(), l.Store, t.AccountID())
	}
	l.state.Unlock()
	if err != nil {
		if res.State != "backoff" {
			res.State = "error"
		}
		res.Error = err.Error()
		return res
	}
	origin := store.OriginSearch
	if lookup {
		origin = store.OriginLookup
	}
	hits, err := l.store(context.Background(), t, origin, entries)
	if err != nil {
		res.State, res.Error = "error", err.Error()
		return res
	}
	if !lookup {
		l.remember(t.AccountID(), query, hits, now)
	}
	res.Hits = l.visibleHits(ctx, res.AccountID, res.Network, hits, exclude)
	return res
}

// RunCandidateSearch shares ordinary typeahead limits while keeping unverified results private.
func (l *Live) RunCandidateSearch(ctx context.Context, t Target, call func(context.Context) error) error {
	if _, err := l.claimRequest(ctx, t, l.now(), false, false); err != nil {
		return err
	}
	return l.runClaimedLookup(ctx, t, call)
}

func (l *Live) claimRequest(ctx context.Context, t Target, now time.Time, lookup, forced bool) (string, error) {
	p := PolicyOf(t.Network())
	l.state.Lock()
	defer l.state.Unlock()
	st, err := LoadState(ctx, l.Store, t.AccountID(), t.Network())
	if err != nil {
		return "error", err
	}
	if !p.Local || lookup {
		if st.BackingOff(now) {
			return "backoff", ErrLookupLimited
		}
		if reason := l.overBudget(st, p, now, lookup, forced); reason != "" {
			return "limited", errors.New(reason)
		}
	}
	kind := "search"
	if lookup {
		kind = "lookup"
		st.LastLookup = now.UnixMilli()
	} else {
		st.SearchTimes = append(recent(st.SearchTimes, now), now.UnixMilli())
	}
	if forced {
		st.use(now, "forced")
	}
	st.use(now, kind)
	return "error", st.Save(ctx, l.Store, t.AccountID())
}

// ErrLookupLimited reports that a lookup request may not run now: the account is backing off or
// its lookup budget or gap is spent.
var ErrLookupLimited = errors.New("lookup limited")

// RunLookup runs one extra request that a lookup the user made needs, such as reading an opened
// result's public handle, under the account's lookup budget, gap and backoff, and records its
// outcome like a lookup.
func (l *Live) RunLookup(ctx context.Context, t Target, call func(context.Context) error) error {
	if state, err := l.claimRequest(ctx, t, l.now(), true, false); err != nil {
		if state == "limited" {
			return ErrLookupLimited
		}
		return err
	}
	return l.runClaimedLookup(ctx, t, call)
}

func (l *Live) runClaimedLookup(ctx context.Context, t Target, call func(context.Context) error) error {
	callCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	callErr := call(callCtx)
	l.state.Lock()
	if st, lerr := LoadState(context.Background(), l.Store, t.AccountID(), t.Network()); lerr == nil {
		if callErr != nil {
			st.Fail(l.now(), callErr)
		} else {
			st.Succeed()
		}
		_ = st.Save(context.Background(), l.Store, t.AccountID())
	}
	l.state.Unlock()
	return callErr
}

// overBudget says why a request may not run now, or "".
func (l *Live) overBudget(st *State, p Policy, now time.Time, lookup, forced bool) string {
	if lookup {
		if p.LookupDay > 0 && st.UsedToday(now, "lookup") >= p.LookupDay {
			return "Today's lookups are used up"
		}
		if p.LookupGap > 0 && now.UnixMilli()-st.LastLookup < p.LookupGap.Milliseconds() {
			return "Wait a few seconds before looking up again"
		}
		return ""
	}
	if forced {
		if p.SearchDay > 0 && st.UsedToday(now, "search") >= 2*p.SearchDay {
			return "Today's searches are used up"
		}
		return ""
	}
	if p.SearchDay > 0 && st.UsedToday(now, "search") >= p.SearchDay {
		return "Today's searches are used up"
	}
	if p.SearchMin > 0 && len(recent(st.SearchTimes, now)) >= p.SearchMin {
		return "Searching too fast"
	}
	return ""
}

// recent keeps the timestamps of the last minute.
func recent(ts []int64, now time.Time) []int64 {
	cut := now.Add(-time.Minute).UnixMilli()
	out := ts[:0:0]
	for _, t := range ts {
		if t > cut {
			out = append(out, t)
		}
	}
	return out
}

// store writes entries as identities and returns them as hits.
func (l *Live) store(ctx context.Context, t Target, origin string, entries []Entry) ([]*Hit, error) {
	if len(entries) == 0 {
		return []*Hit{}, nil
	}
	// Forgotten identities (people.md "Forget"): a live search leaves them out and stores nothing;
	// an explicit lookup stores them again and clears the entry.
	keys := make([]string, len(entries))
	for i, e := range entries {
		keys[i] = e.Network + "/" + e.NativeID
	}
	if origin == store.OriginLookup {
		if err := l.Store.ClearForgotten(ctx, keys); err != nil {
			return nil, err
		}
	} else {
		forgotten, err := l.Store.ForgottenKeys(ctx, keys)
		if err != nil {
			return nil, err
		}
		if len(forgotten) > 0 {
			kept := entries[:0:0]
			for i, e := range entries {
				if !forgotten[keys[i]] {
					kept = append(kept, e)
				}
			}
			entries = kept
			if len(entries) == 0 {
				return []*Hit{}, nil
			}
		}
	}
	des := make([]store.DirectoryEntry, len(entries))
	for i, e := range entries {
		des[i] = e.DirectoryEntry
	}
	ids, err := l.Store.ImportIdentities(ctx, t.AccountID(), origin, 0, des)
	if err != nil {
		return nil, err
	}
	hits := make([]*Hit, len(entries))
	for i, e := range entries {
		h := &Hit{IdentityID: ids[i], UserID: e.UserID, Name: e.Name, Handle: e.Extra["handle"], Network: t.Network(), AccountID: t.AccountID()}
		if e.NativeID == e.UserID && e.Network == h.Network {
			h.searchAvatar = e.SearchAvatar
		}
		if l.PersonOf != nil {
			h.PersonID = l.PersonOf(ctx, ids[i])
		}
		hits[i] = h
	}
	return hits, nil
}

func (l *Live) fromCache(accountID, network, query string, now time.Time) ([]*Hit, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	q := l.fold(query)
	for _, c := range l.cache[accountID] {
		if now.Sub(c.at) > cacheFor {
			continue
		}
		// LinkedIn typeahead is a bounded set for the exact query the provider ranked.
		if network == "linkedin" {
			if c.query == query {
				return c.hits, true
			}
			continue
		}
		if !strings.HasPrefix(q, l.fold(c.query)) {
			continue
		}
		var out []*Hit
		for _, h := range c.hits {
			if strings.Contains(l.fold(h.Name), q) || strings.Contains(l.fold(h.Handle), q) {
				out = append(out, h)
			}
		}
		if out == nil {
			out = []*Hit{}
		}
		return out, true
	}
	return nil, false
}

func (l *Live) remember(accountID, query string, hits []*Hit, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.cache == nil {
		l.cache = map[string][]cached{}
	}
	keep := []cached{{query: query, at: now, hits: hits}}
	for _, c := range l.cache[accountID] {
		if now.Sub(c.at) <= cacheFor && len(keep) < 20 {
			keep = append(keep, c)
		}
	}
	l.cache[accountID] = keep
}

func (l *Live) visibleHits(ctx context.Context, account, network string, hits []*Hit, exclude map[int64]bool) []*Hit {
	out := []*Hit{}
	var avatarIDs []int64
	// Hidden and blocked people never appear in search (people.md "Hide").
	concealed, _ := l.Store.ConcealedIdentityIDs(ctx)
	for _, h := range hits {
		if exclude[h.IdentityID] || concealed[h.IdentityID] {
			continue
		}
		// Cached hits remain immutable. Both scoring and avatar visibility are rebuilt per response.
		hit := *h
		hit.Avatar = ""
		out = append(out, &hit)
		if l.HasLocalAvatar != nil && hit.AccountID == account && hit.Network == network {
			avatarIDs = append(avatarIDs, hit.IdentityID)
		}
	}
	avatars, err := l.Store.SearchAvatars(ctx, account, network, avatarIDs)
	if err != nil || len(avatars) == 0 {
		return out
	}
	for _, hit := range out {
		if avatar, ok := avatars[hit.IdentityID]; ok && hit.AccountID == account && hit.Network == network &&
			hit.UserID == avatar.NativeID && l.HasLocalAvatar(avatar.URI) {
			hit.Avatar = avatar.URI
		}
	}
	return out
}
