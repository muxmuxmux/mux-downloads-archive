package muxrules

import (
	"context"
	"errors"
	"sort"
	"time"
)

// Outcome is the dispatcher's result for one rule action on one event.
type Outcome struct {
	RuleID   string
	Revision int
	Action   ActionKind // empty for a rule-level skip
	Decision Decision
	Status   Status
	Reason   string
}

// Evaluate runs the rules of the event's profile against one committed item. Connector ingestion
// calls it after committing the item. Only live items within the catch-up window are evaluated,
// and nothing is while Background AI is Off.
// It returns an error only when the store fails; action failures are logged, not returned.
//
// Each claimed action runs at most once: a failed, uncertain, suppressed or skipped action is
// never retried, and nothing here ever sends a message.
func (s *Service) Evaluate(ctx context.Context, ev Event) ([]Outcome, error) {
	now := s.o.Now()
	if !ev.Live || ev.Network == selfNetwork || ev.Profile == "" || ev.Time.IsZero() || now.Sub(ev.Time) > CatchUpWindow {
		return nil, nil
	}
	// Off stops background AI turns only (runTurn skips them); Group notifications and Draft on
	// match are local, use no model, and keep running (mux-ai.md "Background AI setting").
	bg := s.background(ctx)
	if paused, err := s.o.Store.GlobalPaused(ctx, ev.Profile); err != nil || paused {
		return nil, err
	}
	rules, err := s.o.Store.Rules(ctx, ev.Profile)
	if err != nil {
		return nil, err
	}
	var matched []Rule
	for _, r := range rules {
		if r.State == StateEnabled && r.Approved() && !r.Expired(now) && r.Matches(ev) {
			matched = append(matched, r)
		}
	}
	if len(matched) == 0 {
		return nil, nil
	}
	// Older rules win an overlap, deterministically.
	sort.SliceStable(matched, func(i, j int) bool {
		if !matched[i].CreatedAt.Equal(matched[j].CreatedAt) {
			return matched[i].CreatedAt.Before(matched[j].CreatedAt)
		}
		return matched[i].ID < matched[j].ID
	})
	incognito := s.o.Incognito(ctx, ev.Profile, ev.ConversationID)
	day := now.In(s.o.Location).Format(time.DateOnly)

	var out []Outcome
	for _, r := range matched {
		req := ClaimRequest{Rule: r, EventRef: ev.Ref(), Now: now, Day: day, Incognito: incognito,
			DailyRuns: bg.ruleDailyRuns(r.Spec)}
		if t := r.Spec.Turn(); t != nil && bg.Budgeted() {
			req.AccountDailyTokens, req.TurnTokens = bg.Limits.AccountDailyTokens, bg.Run().narrow(t).Tokens
		}
		cr, err := s.o.Store.Claim(ctx, req)
		if err != nil {
			return out, err
		}
		if cr.Duplicate || cr.Decision == DecisionSkippedInactive {
			continue
		}
		if len(cr.Actions) == 0 {
			out = append(out, Outcome{RuleID: r.ID, Revision: r.Revision, Decision: cr.Decision, Status: StatusSkipped})
			continue
		}
		for _, ca := range cr.Actions {
			o := Outcome{RuleID: r.ID, Revision: r.Revision, Action: ca.Action.Kind(), Decision: ca.Decision, Status: ca.Status}
			if ca.Decision == DecisionMatched {
				f := s.act(ctx, r, ev, ca, day)
				if err := s.o.Store.FinishAction(context.WithoutCancel(ctx), f); err != nil {
					return out, err
				}
				o.Status, o.Reason = f.Status, f.Reason
				if f.Decision != "" {
					o.Decision = f.Decision
				}
			}
			out = append(out, o)
		}
	}
	_ = s.o.Store.Prune(context.WithoutCancel(ctx), now, LogMaxEntries)
	return out, nil
}

// act runs one claimed action and returns its settled log update. It never sends.
func (s *Service) act(ctx context.Context, r Rule, ev Event, ca ClaimedAction, day string) Finish {
	f := Finish{LogID: ca.LogID, Profile: r.Profile, RuleID: r.ID, Day: day, Reserved: ca.Reserved}
	settle := func(err error) Finish {
		switch {
		case err == nil:
			f.Status = StatusDone
		case errors.Is(err, ErrUncertain):
			f.Status, f.Reason = StatusUncertain, "uncertain"
		case errors.Is(err, context.DeadlineExceeded):
			f.Status, f.Reason = StatusFailed, "timeout"
		case errors.Is(err, context.Canceled):
			f.Status, f.Reason = StatusUncertain, "cancelled"
		default:
			// Error text may echo provider or message content; only the class is logged.
			f.Status, f.Reason = StatusFailed, "error"
		}
		return f
	}
	skip := func(d Decision, reason string) Finish {
		f.Status, f.Decision, f.Reason = StatusSkipped, d, reason
		return f
	}
	a := ca.Action
	if a.Turn != nil {
		f.Account = a.Turn.AccountID
	}
	switch {
	case a.Group != nil:
		if s.o.Notifier == nil {
			return skip(DecisionSkippedProvider, "unavailable")
		}
		key := ev.AccountID
		if a.Group.GroupBy == GroupByConversation {
			key = ev.ConversationID
		}
		return settle(s.o.Notifier.Group(ctx, GroupRequest{Profile: r.Profile, RuleID: r.ID, GroupBy: a.Group.GroupBy,
			Key: key, Window: time.Duration(a.Group.WindowSeconds) * time.Second, Event: ev}))
	case a.Draft != nil:
		if s.o.Drafts == nil {
			return skip(DecisionSkippedProvider, "unavailable")
		}
		return settle(s.o.Drafts.Save(ctx, DraftRequest{Profile: r.Profile, RuleID: r.ID, AccountID: ev.AccountID,
			ConversationID: ev.ConversationID, ReplyToItemID: ev.ItemID, Body: a.Draft.Body}))
	case a.Turn != nil:
		return s.runTurn(ctx, r, ev, a.Turn, ca, settle, skip)
	}
	return skip(DecisionSkippedInactive, "unknown_action")
}

func (s *Service) runTurn(ctx context.Context, r Rule, ev Event, t *BackgroundTurn, ca ClaimedAction,
	settle func(error) Finish, skip func(Decision, string) Finish) Finish {
	// Recheck everything right before starting: the Background AI setting, Incognito, the rule and
	// global pause, and the provider's sign-in health. The budget was reserved in the claim; a run
	// claimed under No limits reserved none.
	bg := s.background(ctx)
	if bg.Mode == ModeOff {
		return skip(DecisionSkippedInactive, ReasonOff)
	}
	if s.o.Incognito(ctx, r.Profile, ev.ConversationID) {
		return skip(DecisionSuppressedIncognito, "incognito")
	}
	if paused, err := s.o.Store.GlobalPaused(ctx, r.Profile); err != nil || paused {
		return skip(DecisionSkippedInactive, "paused")
	}
	if cur, err := s.o.Store.Rule(ctx, r.ID); err != nil || cur.Revision != r.Revision || !cur.Approved() ||
		(cur.State != StateEnabled && !(r.Spec.OneShot && cur.State == StateCompleted)) {
		return skip(DecisionSkippedInactive, "rule_changed")
	}
	if ca.Reserved <= 0 && !ca.Unbudgeted {
		return skip(DecisionSkippedBudget, "account_daily_tokens")
	}
	if h := s.o.Health(ctx, t.AccountID); h != HealthOK {
		reason := string(h)
		if reason == "" {
			reason = string(HealthOffline)
		}
		return skip(DecisionSkippedProvider, reason)
	}
	if s.o.Runner == nil {
		return skip(DecisionSkippedProvider, "unavailable")
	}
	// The run's bounds come from the setting now. A budgeted run never uses more tokens than it
	// reserved, even when the user changed the limit since the claim.
	run := bg.Run().narrow(t)
	if ca.Reserved > 0 && (run.Tokens == 0 || run.Tokens > ca.Reserved) {
		run.Tokens = ca.Reserved
	}
	tctx, cancel := context.WithTimeout(ctx, run.Timeout)
	defer cancel()
	res, err := s.o.Runner.Run(tctx, BackgroundRequest{Profile: r.Profile, RuleID: r.ID, Revision: r.Revision,
		AccountID: t.AccountID, ScopeAccounts: append([]string(nil), r.Spec.Accounts...), Prompt: t.Prompt,
		MaxCalls: run.Calls, MaxTokens: run.Tokens, Event: ev, AutoSend: t.Sends(), UserRequest: t.UserRequest})
	if err == nil && errors.Is(tctx.Err(), context.DeadlineExceeded) {
		err = context.DeadlineExceeded
	}
	out := settle(err)
	out.Provider, out.Model = res.Provider, res.Model
	out.Tokens = max(0, res.Tokens)
	return out
}
