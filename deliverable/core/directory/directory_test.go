package directory

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"

	"most/core/store"
)

// fakeTarget is a network account that never touches a network: a directory of names, paged, and
// a search over it. It counts calls and can fail on demand.
type fakeTarget struct {
	network, account string
	people           []string
	list, search     bool
	mu               sync.Mutex
	calls            int
	searches         []string
	searchAnswers    map[string][]Entry
	fail             error
	finalPage        PageCompletion
}

func (f *fakeTarget) Network() string           { return f.network }
func (f *fakeTarget) AccountID() string         { return f.account }
func (f *fakeTarget) CanList() bool             { return f.list }
func (f *fakeTarget) CanSearch() bool           { return f.search }
func (f *fakeTarget) CanResolve(id string) bool { return LooksLikeIdentifier(id) == "phone" }
func (f *fakeTarget) entry(i int, name string) Entry {
	return Entry{UserID: fmt.Sprint("u", i), DirectoryEntry: store.DirectoryEntry{
		Network: f.network, NativeID: fmt.Sprint("u", i), Name: name, Relation: "contact"}}
}

func (f *fakeTarget) ListPage(_ context.Context, cursor string, size int) (Page, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.fail != nil {
		return Page{}, f.fail
	}
	start := 0
	fmt.Sscan(cursor, &start)
	if size <= 0 {
		size = len(f.people)
	}
	end := min(start+size, len(f.people))
	var out []Entry
	for i := start; i < end; i++ {
		out = append(out, f.entry(i, f.people[i]))
	}
	if end < len(f.people) {
		return Page{Entries: out, Next: fmt.Sprint(end)}, nil
	}
	completion := f.finalPage
	if completion == PageContinues {
		completion = PageComplete
	}
	return Page{Entries: out, Completion: completion}, nil
}

func (f *fakeTarget) Search(_ context.Context, q string) ([]Entry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.searches = append(f.searches, q)
	if f.fail != nil {
		return nil, f.fail
	}
	if f.searchAnswers != nil {
		return f.searchAnswers[q], nil
	}
	var out []Entry
	for i, n := range f.people {
		if strings.Contains(strings.ToLower(n), strings.ToLower(q)) {
			out = append(out, f.entry(i, n))
		}
	}
	return out, nil
}

func (f *fakeTarget) Resolve(_ context.Context, id string) (*Entry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	e := f.entry(1000, "Looked Up")
	e.Keys = [][2]string{{"phone", id}}
	return &e, nil
}

func openStore(t *testing.T) *store.Store {
	t.Helper()
	db, err := sql.Open("sqlite3", "file:"+filepath.Join(t.TempDir(), "most.db")+"?_foreign_keys=on&_txlock=immediate&_busy_timeout=5000")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	s := store.New(db)
	if err = s.Upgrade(context.Background()); err != nil {
		t.Fatal(err)
	}
	return s
}

type clock struct{ t time.Time }

func (c *clock) now() time.Time      { return c.t }
func (c *clock) add(d time.Duration) { c.t = c.t.Add(d) }
func newClock() *clock               { return &clock{t: time.Date(2026, 11, 23, 10, 0, 0, 0, time.Local)} }
func countSources(t *testing.T, s *store.Store, account string) (n int) {
	t.Helper()
	_ = s.DB.QueryRow(`SELECT COUNT(*) FROM most_identity_source WHERE account_id = ? AND origin = 'directory'`, account).Scan(&n)
	return n
}

func TestIncompleteDirectoryPassKeepsPreviousContacts(t *testing.T) {
	for _, tc := range []struct {
		name       string
		completion PageCompletion
	}{{"partial", PagePartial}, {"capped", PageCapped}, {"failed", PageContinues}} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			st, clk := openStore(t), newClock()
			ft := &fakeTarget{network: "slack", account: "slack:fixtures", people: []string{"Alice", "Bob"}, list: true}
			s := &Sync{Store: st, Targets: func() []Target { return []Target{ft} }, Now: clk.now}
			s.RunDue(ctx)
			initial, _ := LoadState(ctx, st, ft.account, ft.network)
			if initial.LastFull == 0 || countSources(t, st, ft.account) != 2 {
				t.Fatalf("expected a complete initial pass, got %+v", initial)
			}
			clk.add(Weekly + Jitter)
			ft.people, ft.finalPage = []string{"Alice"}, tc.completion
			if tc.name == "failed" {
				ft.fail = errors.New("fixture connector interrupted")
			}
			s.RunDue(ctx)
			got, _ := LoadState(ctx, st, ft.account, ft.network)
			if got.LastFull != initial.LastFull || got.LastError == "" || countSources(t, st, ft.account) != 2 {
				t.Fatalf("incomplete attempt changed the last full roster: %+v", got)
			}
			if due := s.NextDue(ctx); due <= clk.now().UnixMilli() {
				t.Fatalf("incomplete pass is immediately due again: %v", time.UnixMilli(due))
			}
		})
	}
}

func TestDirectoryFinalizationFailureRetriesWithoutFetching(t *testing.T) {
	ctx := context.Background()
	st, clk := openStore(t), newClock()
	ft := &fakeTarget{network: "telegram", account: "telegram:fixtures", people: []string{"Alice", "Bob"}, list: true}
	newSync := func() *Sync { return &Sync{Store: st, Targets: func() []Target { return []Target{ft} }, Now: clk.now} }
	s := newSync()
	s.RunDue(ctx)
	initial, _ := LoadState(ctx, st, ft.account, ft.network)
	if initial.LastFull == 0 || countSources(t, st, ft.account) != 2 {
		t.Fatalf("expected a complete initial pass, got %+v", initial)
	}
	if _, err := st.DB.Exec(`CREATE TRIGGER test_directory_abort BEFORE DELETE ON most_identity
		BEGIN SELECT RAISE(ABORT, 'fixture orphan cleanup failed'); END`); err != nil {
		t.Fatal(err)
	}
	clk.add(Weekly + Jitter)
	ft.people = []string{"Alice"}
	s.RunDue(ctx)
	pending, _ := LoadState(ctx, st, ft.account, ft.network)
	if !pending.FinishPending || pending.LastFull != initial.LastFull || countSources(t, st, ft.account) != 2 || ft.calls != 2 {
		t.Fatalf("failed finalization did not preserve the last roster: %+v, %d requests", pending, ft.calls)
	}
	if _, err := st.DB.Exec(`DROP TRIGGER test_directory_abort`); err != nil {
		t.Fatal(err)
	}
	clk.add(10 * time.Minute)
	s = newSync()
	s.RunDue(ctx)
	complete, _ := LoadState(ctx, st, ft.account, ft.network)
	if complete.FinishPending || complete.PassOpen || complete.LastFull <= initial.LastFull ||
		countSources(t, st, ft.account) != 1 || ft.calls != 2 {
		t.Fatalf("restarted local finalization did not finish: %+v, %d requests", complete, ft.calls)
	}
}

// TestSlackPassPagesAndResumes: a paged directory runs one page per step with the network's pause,
// keeps its cursor across a restart (a new Sync), finishes, and removes people gone next week.
func TestSlackPassPagesAndResumes(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)
	clk := newClock()
	people := make([]string, 450)
	for i := range people {
		people[i] = fmt.Sprint("Member ", i)
	}
	ft := &fakeTarget{network: "slack", account: "slack:T1", people: people, list: true}
	imported := 0
	newSync := func() *Sync {
		return &Sync{Store: st, Targets: func() []Target { return []Target{ft} }, Now: clk.now, Imported: func() { imported++ }}
	}
	s := newSync()
	if due := s.NextDue(ctx); due != clk.t.UnixMilli() {
		t.Fatalf("a new weekly account is due now: %d", due)
	}
	if ran := s.RunDue(ctx); ran != 1 || countSources(t, st, "slack:T1") != 200 {
		t.Fatalf("first page: ran %d, %d rows", ran, countSources(t, st, "slack:T1"))
	}
	if s.RunDue(ctx) != 0 {
		t.Fatal("the next page ran before the pause")
	}
	clk.add(10 * time.Second)
	s = newSync() // a restart keeps the cursor
	s.RunDue(ctx)
	clk.add(10 * time.Second)
	s.RunDue(ctx)
	if n := countSources(t, st, "slack:T1"); n != 450 {
		t.Fatalf("after the pass: %d", n)
	}
	state, _ := LoadState(ctx, st, "slack:T1", "slack")
	if state.PassOpen || state.Count != 450 || state.LastFull == 0 || imported != 3 {
		t.Fatalf("state after the pass: %+v, imported %d", state, imported)
	}
	if d := s.NextDue(ctx); d < clk.t.Add(Weekly-Jitter).UnixMilli() {
		t.Fatalf("next pass too soon: %v", time.UnixMilli(d).Sub(clk.t))
	}
	// A week later 50 members left.
	ft.people = people[:400]
	clk.add(Weekly + Jitter)
	s.RunDue(ctx)
	clk.add(10 * time.Second)
	s.RunDue(ctx)
	if n := countSources(t, st, "slack:T1"); n != 400 {
		t.Fatalf("after the second pass: %d", n)
	}
}

// TestBudgetAndBackoff: a remote directory stops at its daily budget, and a rate-limit answer
// stops the account for the stated wait; a challenge turns it to on demand.
func TestBudgetAndBackoff(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)
	clk := newClock()
	people := make([]string, 200*60)
	for i := range people {
		people[i] = fmt.Sprint("M ", i)
	}
	ft := &fakeTarget{network: "slack", account: "slack:T1", people: people, list: true}
	s := &Sync{Store: st, Targets: func() []Target { return []Target{ft} }, Now: clk.now}
	for i := 0; i < 60; i++ {
		s.RunDue(ctx)
		clk.add(10 * time.Second)
	}
	if ft.calls != PolicyOf("slack").DirectoryDay {
		t.Fatalf("%d requests in a day, budget %d", ft.calls, PolicyOf("slack").DirectoryDay)
	}
	if due := s.NextDue(ctx); time.UnixMilli(due).Day() == clk.t.Day() {
		t.Fatal("next step not moved to tomorrow")
	}

	ft2 := &fakeTarget{network: "telegram", account: "telegram:1", people: []string{"Eve"}, list: true, fail: errors.New("rpc error code 420: FLOOD_WAIT_120")}
	s2 := &Sync{Store: st, Targets: func() []Target { return []Target{ft2} }, Now: clk.now}
	s2.RunDue(ctx)
	state, _ := LoadState(ctx, st, "telegram:1", "telegram")
	if !state.BackingOff(clk.t) || state.BackoffS != 120 {
		t.Fatalf("flood wait not honored: %+v", state)
	}
	if s2.RunDue(ctx) != 0 {
		t.Fatal("ran during backoff")
	}
	ft2.fail = errors.New("checkpoint required")
	clk.add(3 * time.Minute)
	s2.RunDue(ctx)
	state, _ = LoadState(ctx, st, "telegram:1", "telegram")
	if state.Mode != ModeOnDemand || state.Notice == "" {
		t.Fatalf("challenge: %+v", state)
	}
}

// TestTriggerInterval: a triggered step honors the network's minimum interval, and off means off.
func TestTriggerInterval(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)
	clk := newClock()
	ft := &fakeTarget{network: "telegram", account: "telegram:1", people: []string{"Eve Ford", "Nadja Bell"}, list: true}
	s := &Sync{Store: st, Targets: func() []Target { return []Target{ft} }, Now: clk.now}
	if _, err := SetMode(ctx, st, ft, ModeOnDemand); err != nil {
		t.Fatal(err)
	}
	if s.NextDue(ctx) != 0 {
		t.Fatal("on demand scheduled a pass")
	}
	if s.Trigger(ctx, "new_conversation", "") != 1 || countSources(t, st, "telegram:1") != 2 {
		t.Fatal("trigger did not run")
	}
	clk.add(time.Hour)
	if s.Trigger(ctx, "search", "") != 0 {
		t.Fatal("trigger ran within the minimum interval")
	}
	clk.add(6 * time.Hour)
	_, _ = SetMode(ctx, st, ft, ModeOff)
	if s.Trigger(ctx, "search", "") != 0 {
		t.Fatal("trigger ran while off")
	}
}

// TestLiveSearch: debounced, cancelled by a newer query, cached for repeated queries, capped per
// minute, stored as search identities, and filtered against local results.
func TestLiveSearch(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)
	clk := newClock()
	ft := &fakeTarget{network: "linkedin", account: "linkedin:me", people: []string{"Nadja Ford", "Nadja Bell", "Eve Roe"}, search: true}
	results := make(chan Result, 10)
	l := &Live{Store: st, Now: clk.now, Emit: func(r Result) { results <- r }}

	// "No" is below LinkedIn's 3 characters.
	if p := l.Start("s1", "No", []Target{ft}, nil); len(p) != 0 {
		t.Fatalf("pending for a short query: %v", p)
	}
	// A newer query cancels an older one still in its debounce.
	l.Start("s2", "Nad", []Target{ft}, nil)
	l.Start("s3", "Nadj", []Target{ft}, nil)
	r := <-results
	if r.SearchID != "s3" || len(r.Hits) != 2 || r.State != "done" {
		t.Fatalf("result: %+v", r)
	}
	if len(ft.searches) != 1 {
		t.Fatalf("searches made: %v", ft.searches)
	}
	var origin string
	_ = st.DB.QueryRow(`SELECT origin FROM most_identity_source WHERE identity_id = ?`, r.Hits[0].IdentityID).Scan(&origin)
	if origin != store.OriginSearch {
		t.Fatalf("hit stored as %q", origin)
	}
	// "Nadja F" extends "Nadj" and still needs its own LinkedIn query.
	res := l.RunNow(ctx, "s4", ft, "Nadja F", nil)
	if len(res.Hits) != 1 || res.Hits[0].Name != "Nadja Ford" || len(ft.searches) != 2 {
		t.Fatalf("extended search: %+v, searches %v", res, ft.searches)
	}
	// An identical query stays local, with any local result omitted.
	res = l.RunNow(ctx, "s5", ft, "Nadj", map[int64]bool{r.Hits[0].IdentityID: true})
	if len(res.Hits) != 1 || len(ft.searches) != 2 {
		t.Fatalf("cached and excluded: %+v, searches %v", res.Hits, ft.searches)
	}
	// The per-minute cap allows a third direct query.
	for _, q := range []string{"Eve", "Roe", "Kim"} {
		l.Start("s"+q, q, []Target{ft}, nil)
		r = <-results
		if q == "Eve" && r.State != "done" {
			t.Fatalf("third search: %+v", r)
		}
	}
	if r.State != "limited" {
		t.Fatalf("fourth search in a minute: %+v", r)
	}
	// The explicit tap goes past the per-minute cap.
	if res = l.RunNow(ctx, "s6", ft, "Ford", nil); res.State != "done" || len(res.Hits) != 1 {
		t.Fatalf("explicit: %+v", res)
	}
}

func TestLinkedInFullNameSearchDoesNotReusePartialResults(t *testing.T) {
	ctx := context.Background()
	l := &Live{Store: openStore(t), Now: newClock().now}
	ft := &fakeTarget{network: "linkedin", account: "linkedin:fixture", search: true}
	found := ft.entry(1, "Nora Reed")
	ft.searchAnswers = map[string][]Entry{
		"Nora":      {ft.entry(2, "Nora Moss")},
		"Nora Reed": {found},
		"Reed Nora": {found},
		"Reed":      {found},
	}
	for _, test := range []struct {
		query, expectedName string
		calls               int
	}{
		{"Nora", "Nora Moss", 1},
		{"Reed", "Nora Reed", 2},
		{"Nora Re", "", 3},
		{"Nora Reed", "Nora Reed", 4},
		{"Reed Nora", "Nora Reed", 5},
		{"Reed Nora", "Nora Reed", 5},
		{"Nora Re", "", 5},
	} {
		r := l.RunNow(ctx, test.query, ft, test.query, nil)
		if r.State != "done" || len(ft.searches) != test.calls {
			t.Fatalf("%q state %q with %d calls, want done with %d calls", test.query, r.State, len(ft.searches), test.calls)
		}
		if test.expectedName == "" && len(r.Hits) != 0 || test.expectedName != "" && (len(r.Hits) != 1 || r.Hits[0].Name != test.expectedName) {
			t.Fatalf("%q returned unexpected results: %+v", test.query, r.Hits)
		}
	}
	ft.fail = context.DeadlineExceeded
	if result := l.RunNow(ctx, "timeout", ft, "Nora Timed", nil); result.State != "error" || result.Error == "" || len(ft.searches) != 6 {
		t.Fatalf("the full query error must reach the UI: %+v", result)
	}
	other := &fakeTarget{network: "linkedin", account: "linkedin:other", search: true}
	if result := l.RunNow(ctx, "other", other, "Nora Reed", nil); len(result.Hits) != 0 || len(other.searches) != 1 {
		t.Fatalf("reused another login's results: %+v", result)
	}
}

func TestTelegramSearchStillRefinesAPrefixCache(t *testing.T) {
	ctx := context.Background()
	l := &Live{Store: openStore(t), Now: newClock().now}
	ft := &fakeTarget{network: "telegram", account: "telegram:fixture", search: true, people: []string{"Nora Reed", "Nora Moss"}}
	l.RunNow(ctx, "first", ft, "Nora", nil)
	result := l.RunNow(ctx, "second", ft, "Nora Re", nil)
	if len(result.Hits) != 1 || result.Hits[0].Name != "Nora Reed" || len(ft.searches) != 1 {
		t.Fatalf("prefix cache: %+v", result)
	}
}

func TestLiveSearchProjectsOnlyExactLocalAvatars(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)
	ft := &fakeTarget{network: "linkedin", account: "linkedin:work", search: true,
		people: []string{"Alice North", "Alice West", "Alice North", "Alice East", "Alice South"}}
	for _, account := range []string{ft.account, "linkedin:private"} {
		if err := st.UpsertAccount(ctx, &store.Account{ID: account, Network: ft.network, Kind: "chat"}); err != nil {
			t.Fatal(err)
		}
	}
	known := "mxc://most.local/" + strings.Repeat("a", 64)
	missing := "mxc://most.local/" + strings.Repeat("b", 64)
	for i, saved := range []struct{ account, origin, avatar string }{
		{ft.account, store.OriginChat, known},
		{"linkedin:private", store.OriginDirectory, known},
		{ft.account, store.OriginLookup, known},
		{ft.account, store.OriginDirectory, missing},
		{ft.account, store.OriginDirectory, "https://example.com/avatar.jpg"},
	} {
		e := ft.entry(i, ft.people[i]).DirectoryEntry
		e.Avatar = saved.avatar
		if _, err := st.ImportIdentities(ctx, saved.account, saved.origin, 0, []store.DirectoryEntry{e}); err != nil {
			t.Fatal(err)
		}
	}
	l := &Live{Store: st, Now: newClock().now, HasLocalAvatar: func(uri string) bool { return uri == known }}
	first := l.RunNow(ctx, "first", ft, "Ali", nil)
	if first.State != "done" || len(first.Hits) != 5 || first.Hits[0].Avatar != known {
		t.Fatalf("known account avatar missing: %+v (%v)", first, first.Hits)
	}
	for _, h := range first.Hits[1:] {
		if h.Avatar != "" {
			t.Fatalf("unavailable or out-of-account avatar: %+v", h)
		}
	}
	forged := *first.Hits[0]
	forged.UserID = "different-provider-identity"
	if projected := l.visibleHits(ctx, ft.account, ft.network, []*Hit{&forged}, nil); projected[0].Avatar != "" {
		t.Fatal("a stored row ID alone authorized an avatar")
	}
	if _, err := st.DB.ExecContext(ctx, `DELETE FROM most_identity_source WHERE account_id = ? AND origin = 'chat'`, ft.account); err != nil {
		t.Fatal(err)
	}
	first.Hits[0].Score = 10
	cached := l.RunNow(ctx, "cached", ft, "Ali", nil)
	if len(ft.searches) != 1 || len(cached.Hits) != 5 || cached.Hits[0].Avatar != "" || cached.Hits[0].Score != 0 {
		t.Fatalf("cached hit retained ranking or avatar after losing source: %+v", cached)
	}
	convID, _, err := st.EnsureConversation(ctx, "!fixture:most.local", ft.account, "group")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = st.DB.ExecContext(ctx, `INSERT INTO most_conversation_identity (conversation_id, identity_id) VALUES (?, ?)`,
		convID, first.Hits[0].IdentityID); err != nil {
		t.Fatal(err)
	}
	cached = l.RunNow(ctx, "attached", ft, "Ali", nil)
	if len(ft.searches) != 1 || len(cached.Hits) != 5 || cached.Hits[0].Avatar != known {
		t.Fatalf("cached hit omitted a newly known exact chat identity: %+v", cached)
	}
}

// TestLiveLookup: a full phone number is a lookup, spaced and budgeted per day.
func TestLiveLookup(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)
	clk := newClock()
	ft := &fakeTarget{network: "whatsapp", account: "whatsapp:1", search: true}
	l := &Live{Store: st, Now: clk.now}
	res := l.RunNow(ctx, "s1", ft, "+16135550123", nil)
	if res.State != "done" || len(res.Hits) != 1 {
		t.Fatalf("lookup: %+v", res)
	}
	if res = l.RunNow(ctx, "s2", ft, "+16135550124", nil); res.State != "limited" {
		t.Fatalf("second lookup within 10 s: %+v", res)
	}
	var origin string
	_ = st.DB.QueryRow(`SELECT origin FROM most_identity_source LIMIT 1`).Scan(&origin)
	if origin != store.OriginLookup {
		t.Fatalf("origin %q", origin)
	}
}

func TestClassify(t *testing.T) {
	var rl *RateLimitError
	if err := Classify(errors.New("FLOOD_WAIT_30")); !errors.As(err, &rl) || rl.Wait != 30*time.Second {
		t.Errorf("flood wait: %v", err)
	}
	if err := Classify(errors.New("HTTP 429 Too Many Requests")); !errors.Is(err, ErrRateLimited) {
		t.Errorf("429: %v", err)
	}
	if err := Classify(errors.New("checkpoint_required")); !errors.Is(err, ErrChallenge) {
		t.Errorf("checkpoint: %v", err)
	}
	for q, want := range map[string]string{"+421 905 123 456": "phone", "@nadja_b": "username", "eve@example.com": "email", "Nadja": "", "+1": ""} {
		if got := LooksLikeIdentifier(q); got != want {
			t.Errorf("%q: %q, want %q", q, got, want)
		}
	}
}

func TestGoogleMessagesLiveDispatchOnlyAcceptsPhoneNumbers(t *testing.T) {
	ctx := context.Background()
	l := &Live{Store: openStore(t), Emit: func(Result) {}}
	target := &fakeTarget{network: "gmessages", account: "gmessages:fixture", search: true}
	const email = "alice@example.com"
	if pending := l.Start("email", email, []Target{target}, nil); len(pending) != 0 {
		t.Fatalf("Messages accepted a live email search: %+v", pending)
	}
	if result := l.RunNow(ctx, "explicit-email", target, email, nil); result.State != "done" || len(result.Hits) != 0 {
		t.Fatalf("Messages accepted an explicit email search: %+v", result)
	}
	if target.calls != 0 {
		t.Fatalf("Messages connector called %d times for an email", target.calls)
	}
	if result := l.RunNow(ctx, "explicit-phone", target, "+16135550123", nil); result.State != "done" || len(result.Hits) != 1 {
		t.Fatalf("Messages phone lookup failed: %+v", result)
	}
	if target.calls != 1 || len(target.searches) != 0 {
		t.Fatalf("Messages phone did not use identifier resolution: %d calls, %d generic searches", target.calls, len(target.searches))
	}
	l.Cancel("email")
}
