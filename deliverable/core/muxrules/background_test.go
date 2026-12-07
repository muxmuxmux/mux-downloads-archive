package muxrules

import (
	"context"
	"strings"
	"testing"
	"time"

	"most/core/muxai"
)

// The Background AI setting (mux-ai.md "Background AI setting"). All data is synthetic.

func (f *fixture) deadlineRunner(got *time.Duration) {
	f.svc.o.Runner = runnerFunc(func(ctx context.Context, r BackgroundRequest) (BackgroundResult, error) {
		f.runner.reqs = append(f.runner.reqs, r)
		if d, ok := ctx.Deadline(); ok {
			*got = time.Until(d)
		}
		return BackgroundResult{Provider: "openai", Model: "gpt-test", Tokens: 1200}, nil
	})
}

func (f *fixture) usage() Usage {
	f.t.Helper()
	u, err := f.svc.Usage(context.Background())
	if err != nil {
		f.t.Fatal(err)
	}
	return u
}

func TestBackgroundDefaultsAreTodaysCaps(t *testing.T) {
	d := DefaultBackground()
	want := BackgroundLimits{RunCalls: 3, RunTokens: 20000, RunMinutes: 2, DailyRuns: 20, AccountDailyTokens: 200000}
	if d.Mode != ModeLimited || d.Limits != want {
		t.Fatalf("defaults %+v", d)
	}
	if d.Limits.RunCalls != MaxTurnCalls || d.Limits.RunTokens != DefaultTurnTokens ||
		time.Duration(d.Limits.RunMinutes)*time.Minute != TurnTimeout || d.Limits.DailyRuns != DefaultDailyRuns ||
		d.Limits.AccountDailyTokens != DefaultAccountDailyTokens {
		t.Fatalf("defaults drifted from the constants: %+v", d.Limits)
	}
	if err := d.Validate(); err != nil {
		t.Fatal(err)
	}
	// Nothing stored, or anything unreadable, keeps today's behaviour.
	for _, raw := range []string{"", "{", `{"mode":"sometimes"}`, `{"mode":"limited","limits":{"run_calls":0}}`} {
		if got := ParseStoredBackground(raw); got != d {
			t.Fatalf("%q: %+v", raw, got)
		}
	}
	// A run under the defaults gets exactly today's bounds, and a rule at the defaults today's cap.
	if r := d.Run(); r.Calls != MaxTurnCalls || r.Tokens != DefaultTurnTokens || r.Timeout != TurnTimeout {
		t.Fatalf("run bounds %+v", r)
	}
	spec := mailSpec(turnAction())
	spec.Normalize()
	if d.ruleDailyRuns(spec) != DefaultDailyRuns {
		t.Fatal("rule cap is not today's")
	}
}

func TestBackgroundValidation(t *testing.T) {
	cur := DefaultBackground()
	ok := `{"run_calls":20,"run_tokens":1000000,"run_minutes":10,"daily_runs":1000,"account_daily_tokens":10000000}`
	if b, err := DecodeBackground([]byte(`{"mode":"limited","limits":`+ok+`}`), cur); err != nil || b.Limits != LimitMaximums {
		t.Fatalf("maximums refused: %+v %v", b, err)
	}
	// Without limits the stored ones stay.
	edited := cur
	edited.Limits.DailyRuns = 7
	if b, err := DecodeBackground([]byte(`{"mode":"off"}`), edited); err != nil || b.Mode != ModeOff || b.Limits.DailyRuns != 7 {
		t.Fatalf("mode only: %+v %v", b, err)
	}
	bad := map[string]string{
		"unknown mode":    `{"mode":"sometimes"}`,
		"empty mode":      `{"limits":` + ok + `}`,
		"zero":            `{"mode":"limited","limits":{"run_calls":0,"run_tokens":1,"run_minutes":1,"daily_runs":1,"account_daily_tokens":1}}`,
		"negative":        `{"mode":"limited","limits":{"run_calls":1,"run_tokens":-5,"run_minutes":1,"daily_runs":1,"account_daily_tokens":1}}`,
		"over max calls":  `{"mode":"limited","limits":{"run_calls":21,"run_tokens":1,"run_minutes":1,"daily_runs":1,"account_daily_tokens":1}}`,
		"over max time":   `{"mode":"limited","limits":{"run_calls":1,"run_tokens":1,"run_minutes":11,"daily_runs":1,"account_daily_tokens":1}}`,
		"over max runs":   `{"mode":"limited","limits":{"run_calls":1,"run_tokens":1,"run_minutes":1,"daily_runs":1001,"account_daily_tokens":1}}`,
		"over max tokens": `{"mode":"limited","limits":{"run_calls":1,"run_tokens":1,"run_minutes":1,"daily_runs":1,"account_daily_tokens":10000001}}`,
		"fraction":        `{"mode":"limited","limits":{"run_calls":1.5,"run_tokens":1,"run_minutes":1,"daily_runs":1,"account_daily_tokens":1}}`,
		"string":          `{"mode":"limited","limits":{"run_calls":"3","run_tokens":1,"run_minutes":1,"daily_runs":1,"account_daily_tokens":1}}`,
		"missing":         `{"mode":"limited","limits":{"run_calls":3}}`,
		"unknown field":   `{"mode":"limited","limits":{"run_calls":1,"run_tokens":1,"run_minutes":1,"daily_runs":1,"account_daily_tokens":1,"per_hour":5}}`,
	}
	for name, raw := range bad {
		if _, err := DecodeBackground([]byte(raw), cur); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	_, err := DecodeBackground([]byte(`{"mode":"limited","limits":{"run_calls":21,"run_tokens":1,"run_minutes":1,"daily_runs":1,"account_daily_tokens":1}}`), cur)
	if err == nil || !strings.Contains(err.Error(), "limits.run_calls: must be a whole number from 1 to 20") {
		t.Fatalf("message %v", err)
	}
}

// Off: no background AI turn starts, and the run log says why. Group notifications and Draft on
// match use no model, so they still run. A follow-up's reservation is refused as off.
func TestBackgroundOffRunsNoAITurn(t *testing.T) {
	f := newFixture(t)
	f.addRule(mailSpec(turnAction(), draftAction(), groupAction()))
	f.bg.Mode = ModeOff
	f.eval(mailEvent())
	if len(f.runner.reqs) != 0 {
		t.Fatal("a background AI turn ran while off")
	}
	if len(f.drafts.reqs) != 1 || len(f.notifier.reqs) != 1 {
		t.Fatalf("local actions while off: drafts %d, groups %d", len(f.drafts.reqs), len(f.notifier.reqs))
	}
	offLogged := false
	for _, e := range f.log() {
		offLogged = offLogged || (e.Action == ActionBackgroundTurn && e.Reason == ReasonOff)
	}
	if !offLogged {
		t.Fatalf("the run log does not say the turn was skipped as off: %+v", f.log())
	}
	r, err := f.svc.ReserveRun(context.Background(), "followup", "fu_1", aiAcct)
	if err != nil || r.Reason != ReasonOff {
		t.Fatalf("follow-up reservation while off: %+v %v", r, err)
	}
	if u := f.usage(); len(u.Followups) != 0 {
		t.Fatalf("an off run was counted: %+v", u)
	}
	// Turning it back on replays nothing; the next event runs.
	f.bg.Mode = ModeLimited
	if out := f.eval(mailEvent()); len(out) == 0 || len(f.runner.reqs) != 1 {
		t.Fatalf("after turning on: %+v", out)
	}
}

// A run claimed before the user turned Background AI off does not start.
func TestBackgroundOffBetweenClaimAndRun(t *testing.T) {
	f := newFixture(t)
	f.addRule(mailSpec(turnAction()))
	f.health = HealthOK
	f.incHook = func(call int) bool {
		if call == 1 {
			f.bg.Mode = ModeOff // the user turns it off after the claim's Incognito check
		}
		return false
	}
	out := f.eval(mailEvent())
	if len(out) != 1 || out[0].Status != StatusSkipped || out[0].Reason != ReasonOff || len(f.runner.reqs) != 0 {
		t.Fatalf("%+v runs %d", out, len(f.runner.reqs))
	}
}

// With limits: the user's values apply to the next run, and usage reports what ran.
func TestBackgroundLimitedEditedCaps(t *testing.T) {
	t.Run("lower daily runs", func(t *testing.T) {
		f := newFixture(t)
		r := f.addRule(mailSpec(draftAction()))
		f.bg.Limits.DailyRuns = 2
		f.eval(mailEvent())
		f.eval(mailEvent())
		out := f.eval(mailEvent())
		if len(out) != 1 || out[0].Decision != DecisionSkippedBudget || len(f.drafts.reqs) != 2 {
			t.Fatalf("%+v drafts %d", out, len(f.drafts.reqs))
		}
		u := f.usage()
		if u.Day != "2026-12-02" || len(u.Rules) != 1 || u.Rules[0].ID != r.ID || u.Rules[0].Runs != 2 {
			t.Fatalf("usage %+v", u)
		}
	})
	t.Run("higher daily runs pass the old cap", func(t *testing.T) {
		f := newFixture(t)
		f.addRule(mailSpec(draftAction()))
		f.bg.Limits.DailyRuns = DefaultDailyRuns + 5
		for i := 0; i < DefaultDailyRuns+5; i++ {
			if out := f.eval(mailEvent()); out[0].Status != StatusDone {
				t.Fatalf("run %d: %+v", i, out)
			}
		}
		if out := f.eval(mailEvent()); out[0].Decision != DecisionSkippedBudget {
			t.Fatalf("over the edited cap: %+v", out)
		}
	})
	t.Run("a rule's own lower limit still applies", func(t *testing.T) {
		f := newFixture(t)
		s := mailSpec(draftAction())
		s.Limits.DailyRuns = 2
		f.addRule(s)
		f.bg.Limits.DailyRuns = 50
		f.eval(mailEvent())
		f.eval(mailEvent())
		if out := f.eval(mailEvent()); out[0].Decision != DecisionSkippedBudget {
			t.Fatalf("%+v", out)
		}
	})
	t.Run("per-run bounds and account tokens", func(t *testing.T) {
		f := newFixture(t)
		f.addRule(mailSpec(turnAction()))
		var deadline time.Duration
		f.deadlineRunner(&deadline)
		f.bg.Limits.RunCalls, f.bg.Limits.RunTokens, f.bg.Limits.RunMinutes = 7, 50000, 5
		f.eval(mailEvent())
		if len(f.runner.reqs) != 1 {
			t.Fatal("did not run")
		}
		req := f.runner.reqs[0]
		if req.MaxCalls != 7 || req.MaxTokens != 50000 || deadline <= 5*time.Minute-5*time.Second || deadline > 5*time.Minute {
			t.Fatalf("bounds %d calls %d tokens %s", req.MaxCalls, req.MaxTokens, deadline)
		}
		u := f.usage()
		if len(u.Accounts) != 1 || u.Accounts[0].ID != aiAcct || u.Accounts[0].Tokens != 1200 {
			t.Fatalf("account usage %+v", u)
		}
		// The account's daily tokens: a run that would reserve past them is skipped.
		f.bg.Limits.AccountDailyTokens = 1200 + 50000 - 1
		if out := f.eval(mailEvent()); out[0].Decision != DecisionSkippedBudget || len(f.runner.reqs) != 1 {
			t.Fatalf("over the edited account budget: %+v", out)
		}
	})
	t.Run("follow-up runs", func(t *testing.T) {
		f := newFixture(t)
		ctx := context.Background()
		f.bg.Limits.DailyRuns = 3
		for i := 0; i < 3; i++ {
			r, err := f.svc.ReserveRun(ctx, "followup", "fu_1", aiAcct)
			if err != nil || r.Reason != "" || r.Tokens != DefaultTurnTokens {
				t.Fatalf("run %d: %+v %v", i, r, err)
			}
			_ = f.svc.SettleRun(ctx, r, 10)
		}
		if r, _ := f.svc.ReserveRun(ctx, "followup", "fu_1", aiAcct); r.Reason != "followup_daily_runs" {
			t.Fatalf("4th run %+v", r)
		}
		u := f.usage()
		if len(u.Followups) != 1 || u.Followups[0].Runs != 3 || len(u.Accounts) != 1 || u.Accounts[0].Tokens != 30 {
			t.Fatalf("usage %+v", u)
		}
	})
}

// No limits: runs past the old caps are not refused, token budgets are gone, and each run still
// has an interactive reply's bounds. Usage is still counted.
func TestBackgroundUnlimited(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.addRule(mailSpec(turnAction()))
	f.bg.Mode = ModeUnlimited
	f.bg.Limits.AccountDailyTokens = 1 // ignored in this mode
	f.bg.Limits.DailyRuns = 1
	var deadline time.Duration
	f.deadlineRunner(&deadline)
	n := DefaultDailyRuns + 5
	for i := 0; i < n; i++ {
		if out := f.eval(mailEvent()); out[0].Status != StatusDone {
			t.Fatalf("run %d refused: %+v", i, out)
		}
	}
	if len(f.runner.reqs) != n {
		t.Fatalf("runs %d", len(f.runner.reqs))
	}
	req := f.runner.reqs[0]
	if req.MaxCalls != muxai.InteractiveMaxCalls || req.MaxTokens != 0 ||
		deadline <= muxai.InteractiveTimeout-5*time.Second || deadline > muxai.InteractiveTimeout {
		t.Fatalf("per-run bounds %d calls %d tokens %s", req.MaxCalls, req.MaxTokens, deadline)
	}
	u := f.usage()
	if len(u.Rules) != 1 || u.Rules[0].Runs != n || len(u.Accounts) != 1 || u.Accounts[0].Tokens != n*1200 {
		t.Fatalf("usage %+v", u)
	}
	for i := 0; i < n; i++ {
		r, err := f.svc.ReserveRun(ctx, "followup", "fu_1", aiAcct)
		if err != nil || r.Reason != "" || r.Tokens != 0 || r.Run.Calls != muxai.InteractiveMaxCalls || r.Run.Timeout != muxai.InteractiveTimeout {
			t.Fatalf("follow-up run %d: %+v %v", i, r, err)
		}
		_ = f.svc.SettleRun(ctx, r, 100)
	}
	if u := f.usage(); u.Followups[0].Runs != n || u.Accounts[0].Tokens != n*1200+n*100 {
		t.Fatalf("follow-up usage %+v", u)
	}
}

// The model loop never lets a background run past an interactive reply's model calls.
func TestBackgroundRunCallsNeverPassInteractive(t *testing.T) {
	b := Background{Mode: ModeLimited, Limits: LimitMaximums}
	if b.Run().Calls > muxai.InteractiveMaxCalls || b.Run().Timeout > muxai.InteractiveTimeout {
		t.Fatalf("%+v", b.Run())
	}
}
