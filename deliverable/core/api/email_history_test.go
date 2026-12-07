package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"most/core/directory"
	"most/core/sources/gmail"
	"most/core/store"
)

// fakeHistoryMail is an email account whose history is pages pages long.
type fakeHistoryMail struct {
	page, pages int
	calls       []string
	err         error
}

func (f *fakeHistoryMail) HistoryPageSize() int { return f.page }

func (f *fakeHistoryMail) HistoryStep(_ context.Context, cursor string) (gmail.HistoryResult, error) {
	f.calls = append(f.calls, cursor)
	if f.err != nil {
		return gmail.HistoryResult{}, f.err
	}
	n := len(f.calls)
	res := gmail.HistoryResult{Read: int64(n * f.page), Reached: int64(1000 - n), Counted: f.page}
	if cursor == "" {
		res.Total = int64(f.pages * f.page)
	}
	if n >= f.pages {
		res.Done = true
	} else {
		res.Next = fmt.Sprintf("page%d", n)
	}
	return res, nil
}

// Each email account has one history job: a single pass, a page a minute at most, 5,000 messages
// a day (directory.md "History pass").
func TestEmailHistoryJob(t *testing.T) {
	for _, tc := range []struct {
		network string
		page    int
		budget  int
	}{{"gmail", gmail.HistoryPage, 50}, {"outlook", gmail.HistoryPage, 50}, {"imap", gmail.HistoryIMAPPage, 25}} {
		tgt := &emailHistoryTarget{network: tc.network, accountID: tc.network + ":me@example.com", acc: &fakeHistoryMail{page: tc.page}}
		jobs := tgt.RosterJobs()
		if len(jobs) != 1 {
			t.Fatalf("%s jobs %+v", tc.network, jobs)
		}
		j := jobs[0]
		if j.Name != tc.network+".history" || j.Every != 0 || j.Pause != time.Minute || j.DayBudget != tc.budget || !j.History || j.Night {
			t.Fatalf("%s job %+v", tc.network, j)
		}
		if tgt.CanList() || tgt.CanSearch() || tgt.CanResolve("alice@example.com") {
			t.Fatalf("%s history target lists, searches or resolves", tc.network)
		}
	}
}

// The scheduler runs the pass a page a step, keeps the cursor, progress and total, and stops once
// it is done.
func TestEmailHistoryScheduler(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite3-fk-wal", filepath.Join(t.TempDir(), "most.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	st := store.New(db)
	if err = st.Upgrade(ctx); err != nil {
		t.Fatal(err)
	}
	acc := &fakeHistoryMail{page: 100, pages: 3}
	tgt := &emailHistoryTarget{network: "gmail", accountID: "gmail:me@example.com", acc: acc}
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.Local)
	s := &directory.Sync{Store: st, Targets: func() []directory.Target { return []directory.Target{tgt} }, Now: func() time.Time { return now }}
	for range 5 {
		s.RunDue(ctx)
		now = now.Add(time.Minute + time.Second)
	}
	if len(acc.calls) != 3 || acc.calls[0] != "" || acc.calls[1] != "page1" || acc.calls[2] != "page2" {
		t.Fatalf("steps %q", acc.calls)
	}
	state, err := directory.LoadState(ctx, st, tgt.AccountID(), tgt.Network())
	if err != nil {
		t.Fatal(err)
	}
	r := state.Rosters["gmail.history"]
	if r == nil || r.Open || r.LastDone == 0 || r.Read != 300 || r.Total != 300 || r.Reached != 997 || r.Err != "" {
		t.Fatalf("state %+v", r)
	}
}

// A server limiting the account or rejecting its login stops its requests with backoff.
func TestClassifyMailError(t *testing.T) {
	var rl *directory.RateLimitError
	for _, msg := range []string{"[THROTTLED] Account exceeded command or bandwidth limits", "User is authenticated but not connected. Request is throttled"} {
		if err := classifyMailError(errors.New(msg)); !errors.As(err, &rl) {
			t.Fatalf("%q classified %v", msg, err)
		}
	}
	if err := classifyMailError(fmt.Errorf("%w: no", gmail.ErrBadCredentials)); !errors.Is(err, directory.ErrAuth) {
		t.Fatalf("bad login classified %v", err)
	}
	if err := classifyMailError(errors.New("connection reset")); errors.Is(err, directory.ErrRateLimited) || errors.Is(err, directory.ErrAuth) {
		t.Fatalf("network error classified %v", err)
	}
}
