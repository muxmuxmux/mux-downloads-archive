package github

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"most/core/store"
)

// TestErrClass (github.md "Pass log"): a failure says its class and a short message with no
// personal data.
func TestErrClass(t *testing.T) {
	for _, c := range []struct {
		err        error
		class, msg string
	}{
		{errors.New("database is locked"), ErrClassDBLocked, "database is locked"},
		{fmt.Errorf("save: %w", errors.New("database table is locked: most_source_state")), ErrClassDBLocked, "database is locked"},
		{context.Canceled, ErrClassCtxCanceled, "cancelled"},
		{&APIError{Status: 502, Message: "example-org/api is down"}, ErrClassHTTP, "status 502"},
		{&RateLimitError{Until: time.Now()}, ErrClassHTTP, "rate limited"},
		{fmt.Errorf("decode %s: %w", endpointKind("/repos/example-org/api/commits?author=bob"), errors.New("invalid character 'b'")), ErrClassDecode, "bad JSON repo.commits"},
		{&net.OpError{Op: "dial", Err: errors.New("refused")}, ErrClassNetwork, "connection failed"},
		{errors.New("something about bob"), ErrClassOther, "*errors.errorString"},
	} {
		class, msg := errClass(c.err)
		if class != c.class || msg != c.msg {
			t.Errorf("%v: %s %q", c.err, class, msg)
		}
		if strings.Contains(msg, "bob") || strings.Contains(msg, "example-org") {
			t.Errorf("%v: the message names someone: %q", c.err, msg)
		}
	}
	if retryPlan(errors.New("database is locked")) != "retried in seconds to minutes" {
		t.Error("a busy database is not retried soon")
	}
}

// TestPassRidesOutABusyDatabase (github.md "Pass log"): while another connection (a bridge at
// startup) holds the database's write lock past the busy timeout, the pass's writes wait and retry
// instead of failing the pass for an hour.
func TestPassRidesOutABusyDatabase(t *testing.T) {
	ctx := context.Background()
	pf := newPeopleFixture(t)
	path := filepath.Join(t.TempDir(), "most.db")
	open := func(busy int) *sql.DB {
		db, err := sql.Open("sqlite3", fmt.Sprintf("file:%s?_foreign_keys=on&_busy_timeout=%d", path, busy))
		if err != nil {
			t.Fatal(err)
		}
		db.SetMaxOpenConns(1)
		t.Cleanup(func() { db.Close() })
		return db
	}
	st := store.New(open(0)) // no busy timeout: every contention is "database is locked"
	if err := st.Upgrade(ctx); err != nil {
		t.Fatal(err)
	}
	_ = st.UpsertAccount(ctx, &store.Account{ID: "github:alice", Kind: "code", Network: Network, LoginID: "alice"})
	pf.s = st
	acc := New(Options{Login: "alice", Token: token, Store: st, Log: zerolog.Nop(), API: pf.gh.URL,
		Now: func() time.Time { return pf.now }, PeopleOn: func() bool { return true }})
	// Another writer holds the lock until the pass first backs off.
	bridge := open(5000)
	tx, err := bridge.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO most_meta (key, value) VALUES ('bridge', 'busy')`); err != nil {
		t.Fatal(err)
	}
	released, sleeps := false, 0
	acc.sleep = func(_ context.Context, d time.Duration) error {
		sleeps++
		if !released {
			released = true
			_ = tx.Commit()
		}
		pf.now = pf.now.Add(d)
		return nil
	}
	if err = acc.PeoplePass(ctx); err != nil {
		t.Fatalf("pass = %v", err)
	}
	if !released || sleeps == 0 {
		t.Fatal("the pass never met the lock")
	}
	if p := acc.loadPass(ctx); p.Running || p.Last == nil || p.People != 0 {
		t.Fatalf("pass = %+v", p)
	}
}

// TestRetryLocalGivesUp: a write that stays locked is tried a bounded number of times.
func TestRetryLocalGivesUp(t *testing.T) {
	pf := newPeopleFixture(t)
	calls := 0
	var slept time.Duration
	pf.acc.sleep = func(_ context.Context, d time.Duration) error { slept += d; return nil }
	err := pf.acc.retryLocal(context.Background(), func() error { calls++; return errors.New("database is locked") })
	if !isDBLocked(err) || calls != 7 || slept > 15*time.Second {
		t.Fatalf("calls %d, slept %v, err %v", calls, slept, err)
	}
	calls = 0
	err = pf.acc.retryLocal(context.Background(), func() error {
		calls++
		if calls < 3 {
			return errors.New("database is locked")
		}
		return nil
	})
	if err != nil || calls != 3 {
		t.Fatalf("calls %d err %v", calls, err)
	}
}

// TestRunnerWaitsForStartup (github.md "Schedule"): a due or resumed pass waits for the startup
// burst to pass before its first request.
func TestRunnerWaitsForStartup(t *testing.T) {
	pf := newPeopleFixture(t)
	old := peopleStartDelay
	peopleStartDelay = 300 * time.Millisecond
	defer func() { peopleStartDelay = old }()
	pf.acc.opts.Now = time.Now
	pf.acc.sleep = func(context.Context, time.Duration) error { return nil }
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { pf.acc.RunPeople(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	time.Sleep(150 * time.Millisecond)
	if n := pf.requests("POST /graphql"); n != 0 {
		t.Fatalf("%d requests during the startup delay", n)
	}
	deadline := time.Now().Add(5 * time.Second)
	for pf.requests("POST /graphql") == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if pf.requests("POST /graphql") == 0 {
		t.Fatal("the pass never started after the delay")
	}
}
