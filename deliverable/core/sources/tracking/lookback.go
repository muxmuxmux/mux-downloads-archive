package tracking

import (
	"context"
	"strings"
)

// The targeted lookback (tracking.md "Lookback"): each email account searches its server once for
// likely bookings and orders of the last LookbackDays and stores only the matches; Tracking then
// reads them. Its state per account is kept here so it resumes after a restart and runs again with
// Scan again.

const (
	// LookbackDays is how far back the lookback searches and Tracking reads, unless set.
	LookbackDays = 730
	// LookbackLimit is the most messages one account's lookback stores.
	LookbackLimit = 600
	// lookbackVersion is bumped to run every account's lookback once more after an update.
	lookbackVersion = "4"
)

// LookbackPending lists the email accounts whose lookback has not run since Tracking was turned on
// or Scan again.
func (e *Engine) LookbackPending(ctx context.Context, accounts []string) []string {
	if !e.Settings(ctx).Enabled {
		return nil
	}
	var out []string
	for _, a := range accounts {
		if v, _ := e.st().SourceState(ctx, AccountID, "lookback/"+a); v != lookbackVersion {
			out = append(out, a)
		}
	}
	return out
}

// LookbackDone records one account's finished lookback with its counts.
func (e *Engine) LookbackDone(ctx context.Context, account string, matched, stored int) {
	st := e.st()
	_ = st.SetSourceState(ctx, AccountID, "lookback/"+account, lookbackVersion)
	var r BackfillResult
	_, _ = st.SourceStateJSON(ctx, AccountID, "lookback_result", &r)
	r.LookbackMatched += matched
	r.LookbackStored += stored
	_ = st.SetSourceStateJSON(ctx, AccountID, "lookback_result", r)
}

// resetLookback makes every account's lookback run again.
func (e *Engine) resetLookback(ctx context.Context) {
	st := e.st()
	states, _ := st.SourceStatesWithPrefix(ctx, AccountID, "lookback/")
	for k := range states {
		if strings.HasPrefix(k, "lookback/") {
			_ = st.SetSourceState(ctx, AccountID, k, "")
		}
	}
	_ = st.SetSourceState(ctx, AccountID, "lookback_result", "")
}
