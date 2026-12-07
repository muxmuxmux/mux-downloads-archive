package directory

import (
	"context"
	"time"
)

// Rosters (directory.md "Rosters"): reads of the groups an account is in and of who has an account,
// run by the directory scheduler under the account's mode, readiness, backoff and one request per
// network at a time, each job with its own interval, pause and daily budget.

// RosterJob is one kind of roster read.
type RosterJob struct {
	Name string
	// Every is the time from a finished run to the next.
	Every time.Duration
	// Pause is the time between the steps of one run.
	Pause time.Duration
	// DayBudget is the most requests a day; 0 means no requests.
	DayBudget int
	// History marks a step of the history pass (directory.md "History pass"): it runs only while
	// Sync.Gate allows, and reports its progress. With Every 0 a finished pass never runs again.
	History bool
	// Night limits a history job to the night or the charger (Meta's pacing).
	Night bool
}

// RosterStep is what one roster request did.
type RosterStep struct {
	// Next is the cursor of the next step; "" with Done false repeats nothing and ends the run.
	Next string
	// Done says the run is finished.
	Done bool
	// Changed says identities or membership were written, so people grouping is recomputed.
	Changed bool
	// Wait, when set, is when the job has nothing to do until (no new numbers to check).
	Wait time.Duration
	// Read and Total are a history step's progress so far, in the source's unit (messages or
	// threads); Total is 0 when the source gives none. Reached is the oldest time read, Unix ms.
	Read, Total, Reached int64
}

// RosterTarget is a Target that also reads rosters.
type RosterTarget interface {
	RosterJobs() []RosterJob
	// RosterStep makes one request of a job from cursor ("" to start a run).
	RosterStep(ctx context.Context, job, cursor string) (RosterStep, error)
}

// RosterState is one job's progress on one account.
type RosterState struct {
	Cursor   string `json:"cursor,omitempty"`
	Open     bool   `json:"open,omitempty"`
	NextTS   int64  `json:"next_ts,omitempty"`
	LastDone int64  `json:"last_done,omitempty"`
	// A history job's progress and last error (directory.md "History pass").
	Read    int64  `json:"read,omitempty"`
	Total   int64  `json:"total,omitempty"`
	Reached int64  `json:"reached,omitempty"`
	Err     string `json:"err,omitempty"`
}

func (s *State) roster(job string) *RosterState {
	if s.Rosters == nil {
		s.Rosters = map[string]*RosterState{}
	}
	r := s.Rosters[job]
	if r == nil {
		r = &RosterState{}
		s.Rosters[job] = r
	}
	return r
}

func rosterBudget(job string) string { return "roster/" + job }

// rosterDue is when a job's next step may run, or 0 for none.
func rosterDue(t Target, st *State, j RosterJob, now time.Time) int64 {
	if st.Mode == ModeOff || j.DayBudget <= 0 {
		return 0
	}
	r := st.roster(j.Name)
	if j.Every == 0 && !r.Open && r.LastDone > 0 {
		return 0 // a finished history pass
	}
	next := r.NextTS
	if !r.Open && r.LastDone > 0 {
		next = max(next, time.UnixMilli(r.LastDone).Add(j.Every+jitter(t.AccountID())/2).UnixMilli())
	}
	if next == 0 {
		next = now.UnixMilli()
	}
	next = max(next, st.BackoffUntil)
	if st.UsedToday(now, rosterBudget(j.Name)) >= j.DayBudget {
		y, m, d := now.Local().Date()
		next = max(next, time.Date(y, m, d+1, 0, 5, 0, 0, time.Local).UnixMilli())
	}
	return next
}

// allowed says whether a job may run now: a history job only while the gate is open.
func (s *Sync) allowed(j RosterJob, now time.Time) bool {
	return !j.History || s.Gate == nil || s.Gate(j, now)
}

// rosterNextDue is the earliest roster step of an account that may run, or 0.
func (s *Sync) rosterNextDue(t Target, st *State, now time.Time) int64 {
	rt, ok := t.(RosterTarget)
	if !ok {
		return 0
	}
	var best int64
	for _, j := range rt.RosterJobs() {
		if !s.allowed(j, now) {
			continue
		}
		if d := rosterDue(t, st, j, now); d > 0 && (best == 0 || d < best) {
			best = d
		}
	}
	return best
}

// runRosters runs every due roster job of an account, one request each. It reports how many ran.
func (s *Sync) runRosters(ctx context.Context, t Target) int {
	rt, ok := t.(RosterTarget)
	if !ok {
		return 0
	}
	ran := 0
	for _, j := range rt.RosterJobs() {
		if s.rosterStep(ctx, t, rt, j) {
			ran++
		}
	}
	return ran
}

func (s *Sync) rosterStep(ctx context.Context, t Target, rt RosterTarget, j RosterJob) bool {
	if !s.claim(t.Network()) {
		return false
	}
	defer s.release(t.Network())
	now := s.now()
	st, err := LoadState(ctx, s.Store, t.AccountID(), t.Network())
	if err != nil {
		return false
	}
	if !s.allowed(j, now) {
		return false
	}
	if d := rosterDue(t, st, j, now); d == 0 || d > now.UnixMilli() {
		return false
	}
	r := st.roster(j.Name)
	if s.Ready != nil && !s.Ready(t.AccountID()) {
		r.NextTS = now.Add(2 * time.Minute).UnixMilli()
		_ = st.Save(ctx, s.Store, t.AccountID())
		return false
	}
	if !r.Open {
		r.Open, r.Cursor = true, ""
	}
	st.use(now, rosterBudget(j.Name))
	if err = st.Save(ctx, s.Store, t.AccountID()); err != nil {
		return false
	}
	callCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	step, err := rt.RosterStep(callCtx, j.Name, r.Cursor)
	cancel()
	now = s.now()
	st, loadErr := LoadState(ctx, s.Store, t.AccountID(), t.Network())
	if loadErr != nil {
		return true
	}
	r = st.roster(j.Name)
	if err != nil {
		// A rate limit, challenge or sign-in error stops every request of the account.
		st.Fail(now, err)
		r.Err = err.Error()
		if !st.BackingOff(now) {
			r.NextTS = now.Add(max(j.Pause, 10*time.Minute)).UnixMilli()
		}
		_ = st.Save(ctx, s.Store, t.AccountID())
		return true
	}
	if !st.BackingOff(now) {
		st.Succeed()
	}
	r.Err = ""
	if step.Read > 0 {
		r.Read = step.Read
	}
	if step.Total > 0 {
		r.Total = step.Total
	}
	if step.Reached > 0 {
		r.Reached = step.Reached
	}
	switch {
	case step.Done || step.Next == "" || step.Next == r.Cursor:
		r.Open, r.Cursor, r.LastDone = false, "", now.UnixMilli()
		r.NextTS = 0
		if step.Wait > 0 {
			// Nothing left to ask: look again after Wait rather than a whole interval.
			r.LastDone = 0
			r.NextTS = now.Add(step.Wait).UnixMilli()
		}
	default:
		r.Cursor, r.NextTS = step.Next, now.Add(j.Pause).UnixMilli()
	}
	_ = st.Save(ctx, s.Store, t.AccountID())
	if step.Changed && s.Imported != nil {
		s.Imported()
	}
	return true
}

// claim takes the network's one request slot.
func (s *Sync) claim(network string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.running == nil {
		s.running = map[string]bool{}
	}
	if s.running[network] {
		return false
	}
	s.running[network] = true
	return true
}

func (s *Sync) release(network string) {
	s.mu.Lock()
	delete(s.running, network)
	s.mu.Unlock()
}
