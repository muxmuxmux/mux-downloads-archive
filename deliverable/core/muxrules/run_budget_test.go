package muxrules

import (
	"context"
	"testing"
)

// A background run no rule claims (a scheduled follow-up's) counts against the same caps: 20 runs a
// day for its key and the provider account's daily tokens, settled to what it used.
func TestReserveRunCountsAgainstBackgroundCaps(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	for i := 0; i < DefaultDailyRuns; i++ {
		r, err := f.svc.ReserveRun(ctx, "followup", "fu_1", aiAcct)
		if err != nil || r.Reason != "" || r.Tokens != DefaultTurnTokens {
			t.Fatalf("run %d: %+v %v", i, r, err)
		}
		if err := f.svc.SettleRun(ctx, r, 100); err != nil {
			t.Fatal(err)
		}
	}
	if r, _ := f.svc.ReserveRun(ctx, "followup", "fu_1", aiAcct); r.Reason != "followup_daily_runs" {
		t.Fatalf("21st run: %+v", r)
	}
	var tokens int
	if err := f.db.QueryRow(`SELECT tokens FROM most_muxai_budget WHERE scope = 'account' AND key = ?`, aiAcct).Scan(&tokens); err != nil ||
		tokens != DefaultDailyRuns*100 {
		t.Fatalf("settled tokens %d, %v", tokens, err)
	}
	// The account's daily tokens bound runs across follow-ups and rules.
	if _, err := f.db.Exec(`UPDATE most_muxai_budget SET tokens = ? WHERE scope = 'account' AND key = ?`,
		DefaultAccountDailyTokens-DefaultTurnTokens+1, aiAcct); err != nil {
		t.Fatal(err)
	}
	if r, _ := f.svc.ReserveRun(ctx, "followup", "fu_2", aiAcct); r.Reason != "account_daily_tokens" {
		t.Fatalf("over the account budget: %+v", r)
	}
	var runs int
	_ = f.db.QueryRow(`SELECT COUNT(*) FROM most_muxai_budget WHERE scope = 'followup' AND key = 'fu_2'`).Scan(&runs)
	if runs != 0 {
		t.Fatal("a refused run reserved a slot")
	}
}
