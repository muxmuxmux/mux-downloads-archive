package github

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"most/core/sources/github/githubtest"
)

// logged gives the fixture's account a log that the test reads.
func (pf *peopleFixture) logged() *bytes.Buffer {
	var buf bytes.Buffer
	pf.acc.log = zerolog.New(&buf)
	return &buf
}

// TestPassSummariesAndPrivacy (github.md "Pass log"): the pass logs its trigger, plan, budget,
// steps with counts and skips, and totals, and the settings get the same in words; nothing logged
// names a login, a repository or an organization.
func TestPassSummariesAndPrivacy(t *testing.T) {
	ctx := context.Background()
	pf := newPeopleFixture(t)
	buf := pf.logged()
	if err := pf.acc.PeoplePass(ctx); err != nil {
		t.Fatal(err)
	}
	log := buf.String()
	for _, want := range []string{`"trigger":"first_time"`, `"steps":"identities,profiles"`,
		`"core_per_hour":500`, `"graphql_per_hour":500`, `"message":"GitHub people pass step started"`,
		`"message":"GitHub people pass finished"`, `"people":4`} {
		if !strings.Contains(log, want) {
			t.Errorf("log lacks %s", want)
		}
	}
	for _, secret := range []string{"bob", "carol", "example-org", "dotfiles", "monorepo", "bob@example.com", "Bob Example"} {
		if strings.Contains(log, secret) {
			t.Errorf("the log names %q", secret)
		}
	}
	v, err := pf.acc.People(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Last) != 3 || !strings.HasPrefix(v.Last[0], "First pass: ") || !strings.Contains(v.Last[0], "4 people") {
		t.Fatalf("last = %q", v.Last)
	}
	if !strings.HasPrefix(v.Last[1], "identities: 4 in, 4 out") {
		t.Fatalf("repos line = %q", v.Last[1])
	}
	// Sync now: queued, then a running pass that is asked again says so.
	buf.Reset()
	_ = pf.acc.SyncPeopleNow(ctx)
	if !strings.Contains(buf.String(), `"trigger":"manual","message":"GitHub people pass queued"`) {
		t.Fatalf("queued: %s", buf.String())
	}
	_ = pf.acc.PeoplePass(ctx)
	if p := pf.acc.loadPass(ctx); p.Last.Trigger != TriggerManual || p.Last.Requests != 0 {
		t.Fatalf("second pass = %+v", p.Last)
	}
}

// TestStepLines: the summaries in words.
func TestStepLines(t *testing.T) {
	s := StepStat{Step: "contributors", In: 36, Out: 35, Requests: 72, NotModified: 10, Started: 1, Ended: 2, WaitedMS: 420000,
		Skips: map[string]int{SkipComputing: 1, SkipBot: 3}, Counts: map[string]int{"contributors": 120}}
	if got := s.Line(); got != "contributors: 36 in, 35 out, 72 requests (10 not modified); 120 contributors; skipped 1 202 pending, 3 bot; waited 7m" {
		t.Fatalf("line = %q", got)
	}
	s.Ended, s.Errors = 0, 2
	if got := s.Line(); !strings.HasSuffix(got, "; 2 errors; waited 7m (running)") {
		t.Fatalf("running line = %q", got)
	}
	ps := PassSummary{Trigger: TriggerScopeChange, Started: 0, Ended: 95 * 60 * 1000, Requests: 300, NotModified: 120, People: 40, New: 3, Updated: 1, Links: 210, Errors: 1}
	if got := ps.Line(); got != "New permissions pass: 300 requests (120 not modified), 40 people (3 new, 1 updated), 210 links, 1 errors, took 1h35m" {
		t.Fatalf("pass line = %q", got)
	}
	for path, want := range map[string]string{
		"/repos/example-org/api/contributors?per_page=100": "repo.contributors",
		"/repos/example-org/api/commits?author=bob":        "repo.commits",
		"/orgs/example-org/members?page=2":                 "org.members",
		"/orgs/example-org/teams/platform/members":         "team.members",
		"https://api.github.com/user/orgs?per_page=100":    "user.orgs",
		"/users/bob": "user.profile",
	} {
		if got := endpointKind(path); got != want {
			t.Errorf("endpointKind(%s) = %s", path, got)
		}
	}
	if hid("Example-Org") != hid("example-org") || len(hid("x")) != 8 || hid("a") == hid("b") {
		t.Error("hid")
	}
}

// TestWaitShowsInTheView (github.md "Pacing"): a pass waiting for budget says so, with when its
// next step can go.
func TestWaitShowsInTheView(t *testing.T) {
	ctx := context.Background()
	pf := newPeopleFixture(t)
	pf.acc.pacer.Observe(ResourceGraphQL, 120, 1, pf.now.Add(time.Hour))
	if err := pf.acc.PeoplePass(ctx); err != errPaused {
		t.Fatalf("pass = %v", err)
	}
	v, _ := pf.acc.People(ctx)
	if !v.Running || !strings.HasPrefix(v.Wait, "GitHub rate budget") || v.WaitUntil <= pf.now.UnixMilli() || len(v.Current) == 0 {
		t.Fatalf("view = %+v", v)
	}
}

// TestScopeChangeQueuesAPass (github.md "New permissions"): once the token has the scopes again,
// a pass is queued with that trigger.
func TestScopeChangeQueuesAPass(t *testing.T) {
	ctx := context.Background()
	pf := newPeopleFixture(t)
	pf.gh.Scopes = "notifications, repo"
	pf.poll(t)
	pf.acc.okState(ctx, "CONNECTED")
	pf.gh.Lock(func() { pf.gh.Scopes = "notifications, repo, read:org, read:user" })
	pf.gh.Touch()
	pf.now = pf.now.Add(2 * time.Minute)
	pf.poll(t)
	p := pf.acc.loadPass(ctx)
	if !p.Requested || p.Trigger != TriggerScopeChange {
		t.Fatalf("pass = %+v", p)
	}
	_ = githubtest.Contrib{}
}
