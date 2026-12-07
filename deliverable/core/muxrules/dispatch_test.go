package muxrules

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestDraftAndGroupRunWithoutModel(t *testing.T) {
	f := newFixture(t)
	f.runner = nil
	r := f.addRule(mailSpec(draftAction(), groupAction()))
	ev := mailEvent()
	out := f.eval(ev)
	if len(out) != 2 {
		t.Fatalf("outcomes %+v", out)
	}
	for _, o := range out {
		if o.Decision != DecisionMatched || o.Status != StatusDone {
			t.Fatalf("outcome %+v", o)
		}
	}
	if len(f.drafts.reqs) != 1 || f.drafts.reqs[0].ConversationID != "conv-42" || f.drafts.reqs[0].Body != draftText ||
		f.drafts.reqs[0].ReplyToItemID != ev.ItemID {
		t.Fatalf("draft %+v", f.drafts.reqs)
	}
	if len(f.notifier.reqs) != 1 || f.notifier.reqs[0].Key != "conv-42" || f.notifier.reqs[0].Window != 10*time.Minute {
		t.Fatalf("group %+v", f.notifier.reqs)
	}
	views, err := f.svc.List(context.Background(), profile)
	if err != nil || len(views) != 1 || views[0].ID != r.ID || views[0].LastOutcome != string(StatusDone) || views[0].LastRun.IsZero() {
		t.Fatalf("list %+v %v", views, err)
	}
}

func TestBackfillAndStaleEventsExcluded(t *testing.T) {
	f := newFixture(t)
	f.addRule(mailSpec(draftAction()))
	backfill := mailEvent()
	backfill.Live = false
	f.eval(backfill)
	old := mailEvent()
	old.Time = f.clk.now().Add(-61 * time.Minute)
	f.eval(old)
	other := mailEvent()
	other.AccountID = chatAcct
	f.eval(other)
	if len(f.drafts.reqs) != 0 || len(f.log()) != 0 {
		t.Fatalf("non-live, stale or unmatched item acted: %+v %+v", f.drafts.reqs, f.log())
	}
	catchUp := mailEvent()
	catchUp.Time = f.clk.now().Add(-59 * time.Minute)
	if out := f.eval(catchUp); len(out) != 1 {
		t.Fatalf("catch-up within the hour skipped: %+v", out)
	}
}

func TestDuplicateEventsAndRestartClaimOnce(t *testing.T) {
	f := newFixture(t)
	f.addRule(mailSpec(draftAction()))
	ev := mailEvent()
	f.eval(ev)
	f.eval(ev)
	if len(f.drafts.reqs) != 1 {
		t.Fatalf("duplicate acted %d times", len(f.drafts.reqs))
	}
	// Restart: a new database handle and service over the same file.
	f.db.Close()
	db := openDB(t, f.path)
	f.svc = f.newService(db)
	if out := f.eval(ev); len(out) != 0 || len(f.drafts.reqs) != 1 {
		t.Fatalf("claim lost across restart: %+v", out)
	}
	if out := f.eval(mailEvent()); len(out) != 1 || len(f.drafts.reqs) != 2 {
		t.Fatalf("new item after restart: %+v", out)
	}
}

func TestSignedOutProviderSkipsAndNeverRetries(t *testing.T) {
	for _, h := range []Health{HealthSignedOut, HealthLimited, HealthOffline} {
		f := newFixture(t)
		f.health = h
		f.addRule(mailSpec(turnAction(), groupAction()))
		ev := mailEvent()
		out := f.eval(ev)
		o, _ := find(out, ActionBackgroundTurn)
		if o.Decision != DecisionSkippedProvider || o.Status != StatusSkipped || o.Reason != string(h) {
			t.Fatalf("%s: %+v", h, o)
		}
		if g, _ := find(out, ActionGroupNotifications); g.Status != StatusDone {
			t.Fatalf("%s: deterministic action blocked: %+v", h, g)
		}
		if len(f.runner.reqs) != 0 {
			t.Fatalf("%s: runner called", h)
		}
		f.health = HealthOK
		if out := f.eval(ev); len(out) != 0 || len(f.runner.reqs) != 0 {
			t.Fatalf("%s: retried after recovery: %+v", h, out)
		}
		var tokens int
		_ = f.db.QueryRow(`SELECT tokens FROM most_muxai_budget WHERE scope = 'account'`).Scan(&tokens)
		if tokens != 0 {
			t.Fatalf("%s: reservation not released: %d", h, tokens)
		}
	}
}

func TestSignedOutDuringRunIsNotRetried(t *testing.T) {
	f := newFixture(t)
	f.addRule(mailSpec(turnAction()))
	f.runner.err = errors.New("unauthorized: token revoked")
	ev := mailEvent()
	out := f.eval(ev)
	if len(out) != 1 || out[0].Status != StatusFailed || out[0].Reason != "error" {
		t.Fatalf("%+v", out)
	}
	f.runner.err = nil
	f.eval(ev)
	if len(f.runner.reqs) != 1 {
		t.Fatalf("failed run retried: %d", len(f.runner.reqs))
	}
}

func TestBackgroundTurnRequestAndTimeout(t *testing.T) {
	f := newFixture(t)
	r := f.addRule(mailSpec(turnAction()))
	out := f.eval(mailEvent())
	if len(out) != 1 || out[0].Status != StatusDone {
		t.Fatalf("%+v", out)
	}
	req := f.runner.reqs[0]
	if req.AccountID != aiAcct || req.MaxCalls != 3 || req.MaxTokens != 20000 || req.RuleID != r.ID ||
		len(req.ScopeAccounts) != 1 || req.ScopeAccounts[0] != mailAcct {
		t.Fatalf("request %+v", req)
	}
	l := f.log()
	if l[0].Provider != "openai" || l[0].Model != "gpt-test" || l[0].Tokens != 1200 {
		t.Fatalf("attribution %+v", l[0])
	}
	var tokens int
	_ = f.db.QueryRow(`SELECT tokens FROM most_muxai_budget WHERE scope = 'account' AND key = ?`, aiAcct).Scan(&tokens)
	if tokens != 1200 {
		t.Fatalf("reconciled tokens %d", tokens)
	}

	// A run cut off by cancellation is uncertain and is not retried.
	f.runner.block = true
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ev := mailEvent()
	ev.Time = f.clk.now()
	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()
	res, err := f.svc.Evaluate(ctx, ev)
	if err != nil {
		t.Fatal(err)
	}
	if res[0].Status != StatusUncertain || len(f.runner.reqs) != 2 {
		t.Fatalf("cancelled run: %+v", res)
	}
}

func TestTurnDeadlineIsTwoMinutes(t *testing.T) {
	f := newFixture(t)
	f.addRule(mailSpec(turnAction()))
	var got time.Duration
	f.svc.o.Runner = runnerFunc(func(ctx context.Context, _ BackgroundRequest) (BackgroundResult, error) {
		d, ok := ctx.Deadline()
		if !ok {
			t.Fatal("no deadline")
		}
		got = time.Until(d)
		return BackgroundResult{}, nil
	})
	f.eval(mailEvent())
	if got <= TurnTimeout-5*time.Second || got > TurnTimeout {
		t.Fatalf("deadline %s", got)
	}
}

type runnerFunc func(context.Context, BackgroundRequest) (BackgroundResult, error)

func (f runnerFunc) Run(ctx context.Context, r BackgroundRequest) (BackgroundResult, error) {
	return f(ctx, r)
}

func TestIncognitoSuppressesAITurnsOnly(t *testing.T) {
	f := newFixture(t)
	f.addRule(mailSpec(turnAction(), draftAction(), groupAction()))
	f.incognito["conv-42"] = true
	ev := mailEvent()
	out := f.eval(ev)
	o, _ := find(out, ActionBackgroundTurn)
	if o.Decision != DecisionSuppressedIncognito || o.Status != StatusSkipped {
		t.Fatalf("turn %+v", o)
	}
	if len(f.runner.reqs) != 0 || len(f.drafts.reqs) != 1 || len(f.notifier.reqs) != 1 {
		t.Fatalf("runner %d drafts %d groups %d", len(f.runner.reqs), len(f.drafts.reqs), len(f.notifier.reqs))
	}
	// Leaving Incognito never replays the suppressed run.
	f.incognito["conv-42"] = false
	f.eval(ev)
	if len(f.runner.reqs) != 0 {
		t.Fatal("suppressed run replayed")
	}
	for _, e := range f.log() {
		if e.Action == ActionBackgroundTurn && (e.Decision != DecisionSuppressedIncognito || e.Tokens != 0 || e.Provider != "") {
			t.Fatalf("log %+v", e)
		}
	}
}

func TestIncognitoRecheckedBeforeActing(t *testing.T) {
	f := newFixture(t)
	f.addRule(mailSpec(turnAction()))
	// Off at evaluation (call 1), on by the time the turn would start (call 2).
	f.incHook = func(call int) bool { return call >= 2 }
	out := f.eval(mailEvent())
	if len(out) != 1 || out[0].Decision != DecisionSuppressedIncognito || len(f.runner.reqs) != 0 {
		t.Fatalf("%+v runner %d", out, len(f.runner.reqs))
	}
	if f.incCalls != 2 {
		t.Fatalf("incognito checked %d times", f.incCalls)
	}
	var tokens int
	_ = f.db.QueryRow(`SELECT tokens FROM most_muxai_budget WHERE scope = 'account'`).Scan(&tokens)
	if tokens != 0 {
		t.Fatalf("reservation kept: %d", tokens)
	}
}

func TestOneShotClaimsOnceEvenAfterFailure(t *testing.T) {
	for _, failure := range []error{errors.New("disk full"), ErrUncertain} {
		f := newFixture(t)
		exp := f.clk.now().Add(24 * time.Hour)
		s := mailSpec(draftAction())
		s.OneShot, s.ExpiresAt = true, &exp
		r := f.addRule(s)
		f.drafts.err = failure
		out := f.eval(mailEvent())
		want := StatusFailed
		if errors.Is(failure, ErrUncertain) {
			want = StatusUncertain
		}
		if len(out) != 1 || out[0].Status != want {
			t.Fatalf("%v: %+v", failure, out)
		}
		f.drafts.err = nil
		if out := f.eval(mailEvent()); len(out) != 0 {
			t.Fatalf("%v: one-shot moved on to a later item: %+v", failure, out)
		}
		if got := f.rule(r.ID); got.State != StateCompleted {
			t.Fatalf("%v: state %s", failure, got.State)
		}
		if len(f.drafts.reqs) != 1 {
			t.Fatalf("%v: drafts %d", failure, len(f.drafts.reqs))
		}
	}
}

func TestExpiredRuleDoesNotRun(t *testing.T) {
	f := newFixture(t)
	exp := f.clk.now().Add(time.Hour)
	s := mailSpec(draftAction())
	s.ExpiresAt = &exp
	f.addRule(s)
	f.clk.add(2 * time.Hour)
	if out := f.eval(mailEvent()); len(out) != 0 {
		t.Fatalf("%+v", out)
	}
	views, _ := f.svc.List(context.Background(), profile)
	if views[0].Display != "expired" {
		t.Fatalf("display %s", views[0].Display)
	}
}

func TestOverlappingRulesActOncePerKind(t *testing.T) {
	f := newFixture(t)
	first := f.addRule(mailSpec(draftAction(), groupAction()))
	second := f.addRule(mailSpec(draftAction(), turnAction()))
	out := f.eval(mailEvent())
	if len(f.drafts.reqs) != 1 || len(f.notifier.reqs) != 1 || len(f.runner.reqs) != 1 {
		t.Fatalf("drafts %d groups %d turns %d", len(f.drafts.reqs), len(f.notifier.reqs), len(f.runner.reqs))
	}
	for _, o := range out {
		if o.RuleID == second.ID && o.Action == ActionDraftOnMatch && o.Decision != DecisionSkippedOverlap {
			t.Fatalf("second rule's draft %+v", o)
		}
		if o.RuleID == first.ID && o.Status != StatusDone {
			t.Fatalf("first rule %+v", o)
		}
	}
}

func TestBudgetsAndCooldown(t *testing.T) {
	t.Run("rule daily runs", func(t *testing.T) {
		f := newFixture(t)
		s := mailSpec(draftAction())
		s.Limits.DailyRuns = 2
		f.addRule(s)
		f.eval(mailEvent())
		f.eval(mailEvent())
		out := f.eval(mailEvent())
		if len(out) != 1 || out[0].Decision != DecisionSkippedBudget || len(f.drafts.reqs) != 2 {
			t.Fatalf("%+v drafts %d", out, len(f.drafts.reqs))
		}
		f.clk.add(24 * time.Hour)
		if out := f.eval(mailEvent()); len(out) != 1 || out[0].Status != StatusDone {
			t.Fatalf("next day: %+v", out)
		}
	})
	t.Run("account daily tokens", func(t *testing.T) {
		f := newFixture(t)
		f.bg.Limits.AccountDailyTokens = 30000
		f.runner.res.Tokens = 15000
		f.addRule(mailSpec(turnAction()))
		if out := f.eval(mailEvent()); out[0].Status != StatusDone {
			t.Fatalf("%+v", out)
		}
		out := f.eval(mailEvent())
		if out[0].Decision != DecisionSkippedBudget || len(f.runner.reqs) != 1 {
			t.Fatalf("over budget: %+v", out)
		}
	})
	t.Run("a setting that does not validate is the default", func(t *testing.T) {
		f := newFixture(t)
		f.bg.Limits.AccountDailyTokens = LimitMaximums.AccountDailyTokens + 1
		if got := f.svc.Background(context.Background()); got != DefaultBackground() {
			t.Fatalf("invalid setting used: %+v", got)
		}
	})
	t.Run("cooldown", func(t *testing.T) {
		f := newFixture(t)
		s := mailSpec(draftAction())
		s.Limits.CooldownSeconds = 600
		r := f.addRule(s)
		f.eval(mailEvent())
		if out := f.eval(mailEvent()); out[0].Decision != DecisionSkippedCooldown {
			t.Fatalf("%+v", out)
		}
		views, _ := f.svc.List(context.Background(), profile)
		if views[0].NextEligible.IsZero() || views[0].ID != r.ID {
			t.Fatalf("next eligible not listed: %+v", views[0])
		}
		f.clk.add(11 * time.Minute)
		if out := f.eval(mailEvent()); out[0].Status != StatusDone {
			t.Fatalf("%+v", out)
		}
	})
}

func TestPauseResumeDeleteAndGlobalPause(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	r := f.addRule(mailSpec(draftAction()))
	if err := f.svc.Pause(ctx, r.ID); err != nil {
		t.Fatal(err)
	}
	f.eval(mailEvent())
	if err := f.svc.Resume(ctx, r.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.PauseAll(ctx, profile, true); err != nil {
		t.Fatal(err)
	}
	f.eval(mailEvent())
	if len(f.drafts.reqs) != 0 {
		t.Fatal("paused rule acted")
	}
	_ = f.svc.PauseAll(ctx, profile, false)
	f.eval(mailEvent())
	if len(f.drafts.reqs) != 1 {
		t.Fatal("resumed rule did not act")
	}
	if err := f.svc.Delete(ctx, r.ID); err != nil {
		t.Fatal(err)
	}
	f.eval(mailEvent())
	if len(f.drafts.reqs) != 1 {
		t.Fatal("deleted rule acted")
	}
	if _, err := f.svc.o.Store.Rule(ctx, r.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
}

func TestPausedBetweenClaimAndTurn(t *testing.T) {
	f := newFixture(t)
	f.addRule(mailSpec(turnAction()))
	f.incHook = func(call int) bool {
		if call == 2 {
			_ = f.svc.PauseAll(context.Background(), profile, true)
		}
		return false
	}
	out := f.eval(mailEvent())
	if out[0].Decision != DecisionSkippedInactive || len(f.runner.reqs) != 0 {
		t.Fatalf("%+v", out)
	}
}

func TestRunLogRetention(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	ins := func(ts time.Time, prof string) {
		if _, err := f.db.Exec(`INSERT INTO most_muxai_run_log (ts, profile, rule_id, revision, event_ref, decision, action_status)
			VALUES (?, ?, 'rule_x', 1, 'gmail/acct/item', 'matched', 'done')`, ts.UnixMilli(), prof); err != nil {
			t.Fatal(err)
		}
	}
	now := f.clk.now()
	for i := range 5 {
		ins(now.Add(-8*24*time.Hour-time.Duration(i)*time.Minute), profile)
	}
	for i := range 1005 {
		ins(now.Add(-time.Duration(i)*time.Second), profile)
	}
	ins(now, "p2")
	if err := f.svc.Prune(ctx); err != nil {
		t.Fatal(err)
	}
	var n, p2 int
	_ = f.db.QueryRow(`SELECT COUNT(*) FROM most_muxai_run_log WHERE profile = ?`, profile).Scan(&n)
	_ = f.db.QueryRow(`SELECT COUNT(*) FROM most_muxai_run_log WHERE profile = 'p2'`).Scan(&p2)
	if n != LogMaxEntries || p2 != 1 {
		t.Fatalf("kept %d and %d", n, p2)
	}
	var oldest int64
	_ = f.db.QueryRow(`SELECT MIN(ts) FROM most_muxai_run_log WHERE profile = ?`, profile).Scan(&oldest)
	if oldest != now.Add(-999*time.Second).UnixMilli() {
		t.Fatal("kept the wrong entries")
	}
	if err := f.svc.ClearLog(ctx, profile); err != nil {
		t.Fatal(err)
	}
	if len(f.log()) != 0 {
		t.Fatal("clear left entries")
	}
}

// TestNoMessageTextStored runs every action with failures whose errors echo a synthetic message
// body, and asserts that the body appears in no table.
func TestNoMessageTextStored(t *testing.T) {
	f := newFixture(t)
	f.addRule(mailSpec(turnAction(), draftAction(), groupAction()))
	leak := fmt.Errorf("provider rejected %q", canary)
	f.runner.err, f.drafts.err, f.notifier.err = leak, leak, leak
	f.eval(mailEvent())
	f.runner.err = nil
	f.eval(mailEvent())
	f.incognito["conv-42"] = true
	f.eval(mailEvent())

	tables := []string{"most_muxai_rule", "most_muxai_rule_claim", "most_muxai_item_action", "most_muxai_run_log",
		"most_muxai_budget", "most_muxai_rules_state"}
	rows := 0
	for _, tbl := range tables {
		rs, err := f.db.Query(`SELECT * FROM ` + tbl)
		if err != nil {
			t.Fatal(err)
		}
		cols, _ := rs.Columns()
		for rs.Next() {
			rows++
			vals := make([]sql.RawBytes, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rs.Scan(ptrs...); err != nil {
				t.Fatal(err)
			}
			for i, v := range vals {
				if strings.Contains(string(v), "CANARY") || strings.Contains(string(v), "4242") {
					t.Fatalf("%s.%s holds message text", tbl, cols[i])
				}
			}
		}
		rs.Close()
	}
	if rows < 10 {
		t.Fatalf("only %d rows scanned", rows)
	}
	for _, e := range f.log() {
		if e.Reason != "" && e.Reason != "error" && e.Reason != "incognito" {
			t.Fatalf("unexpected reason %q", e.Reason)
		}
	}
}
