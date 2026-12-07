package muxrules

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// Schema is the DDL for the rules tables. Rules, claims, budgets and the run log live only on the
// device that created them: they are excluded from sync, the portable backup, data exports and
// restore. The run log and claims hold references, never message text or credentials.
const Schema = `
CREATE TABLE IF NOT EXISTS most_muxai_rule (
	id               TEXT PRIMARY KEY,
	profile          TEXT NOT NULL,
	revision         INTEGER NOT NULL,
	state            TEXT NOT NULL,
	spec             TEXT NOT NULL,
	creating_turn    TEXT NOT NULL DEFAULT '',
	approval_hash    TEXT NOT NULL DEFAULT '',
	policy_version   INTEGER NOT NULL,
	created_ts       INTEGER NOT NULL,
	updated_ts       INTEGER NOT NULL,
	next_eligible_ts INTEGER NOT NULL DEFAULT 0,
	last_outcome     TEXT NOT NULL DEFAULT '',
	last_run_ts      INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS most_muxai_rule_profile_idx ON most_muxai_rule(profile, state);

CREATE TABLE IF NOT EXISTS most_muxai_rule_claim (
	rule_id    TEXT NOT NULL,
	revision   INTEGER NOT NULL,
	event_id   TEXT NOT NULL,
	claimed_ts INTEGER NOT NULL,
	UNIQUE (rule_id, revision, event_id)
);
CREATE INDEX IF NOT EXISTS most_muxai_rule_claim_ts_idx ON most_muxai_rule_claim(claimed_ts);

CREATE TABLE IF NOT EXISTS most_muxai_item_action (
	profile     TEXT NOT NULL,
	event_id    TEXT NOT NULL,
	action_kind TEXT NOT NULL,
	rule_id     TEXT NOT NULL,
	claimed_ts  INTEGER NOT NULL,
	PRIMARY KEY (profile, event_id, action_kind)
);
CREATE INDEX IF NOT EXISTS most_muxai_item_action_ts_idx ON most_muxai_item_action(claimed_ts);

CREATE TABLE IF NOT EXISTS most_muxai_run_log (
	id            INTEGER PRIMARY KEY,
	ts            INTEGER NOT NULL,
	profile       TEXT NOT NULL,
	rule_id       TEXT NOT NULL,
	revision      INTEGER NOT NULL,
	event_ref     TEXT NOT NULL,
	action_kind   TEXT NOT NULL DEFAULT '',
	decision      TEXT NOT NULL,
	action_status TEXT NOT NULL,
	reason        TEXT NOT NULL DEFAULT '',
	provider      TEXT NOT NULL DEFAULT '',
	model         TEXT NOT NULL DEFAULT '',
	tokens        INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS most_muxai_run_log_ts_idx ON most_muxai_run_log(profile, ts);

CREATE TABLE IF NOT EXISTS most_muxai_budget (
	day    TEXT NOT NULL,
	scope  TEXT NOT NULL,
	key    TEXT NOT NULL,
	runs   INTEGER NOT NULL DEFAULT 0,
	tokens INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (day, scope, key)
);

CREATE TABLE IF NOT EXISTS most_muxai_rules_state (
	profile TEXT PRIMARY KEY,
	paused  INTEGER NOT NULL DEFAULT 0
);
`

// Decision is what the dispatcher decided for one rule and item.
type Decision string

const (
	DecisionMatched             Decision = "matched"
	DecisionSkippedCooldown     Decision = "skipped_cooldown"
	DecisionSkippedBudget       Decision = "skipped_budget"
	DecisionSkippedOverlap      Decision = "skipped_overlap"
	DecisionSuppressedIncognito Decision = "suppressed_incognito"
	DecisionSkippedProvider     Decision = "skipped_provider"
	DecisionSkippedInactive     Decision = "skipped_inactive"
)

// Status is the action status in the run log.
type Status string

const (
	StatusPending   Status = "pending"
	StatusDone      Status = "done"
	StatusFailed    Status = "failed"
	StatusUncertain Status = "uncertain"
	StatusSkipped   Status = "skipped"
)

// LogEntry is one run log row. It holds references, never message text or credentials.
type LogEntry struct {
	ID       int64
	Time     time.Time
	Profile  string
	RuleID   string
	Revision int
	EventRef string
	Action   ActionKind
	Decision Decision
	Status   Status
	Reason   string
	Provider string
	Model    string
	Tokens   int
}

// ClaimRequest is everything the claim transaction needs.
type ClaimRequest struct {
	Rule      Rule
	EventRef  string
	Now       time.Time
	Day       string // budget day in the user's time zone
	Incognito bool   // the Incognito policy at evaluation time
	// DailyRuns is the rule's daily run cap under the Background AI setting; 0 is none.
	DailyRuns int
	// AccountDailyTokens is the per-provider-account daily token budget, and TurnTokens what a
	// background turn reserves against it. 0 is no budget (No limits): nothing is reserved.
	AccountDailyTokens int
	TurnTokens         int
}

// ClaimedAction is the claim's decision for one action of the rule.
type ClaimedAction struct {
	Action   Action
	LogID    int64
	Decision Decision
	Status   Status
	Reserved int // tokens reserved for a background turn
	// Unbudgeted is a background turn claimed without a token budget (No limits).
	Unbudgeted bool
}

// ClaimResult is the outcome of one claim transaction.
type ClaimResult struct {
	Duplicate bool     // the rule revision already claimed this item
	Decision  Decision // the rule-level decision
	Actions   []ClaimedAction
}

// Finish is the settled result of one claimed action.
type Finish struct {
	LogID    int64
	Profile  string
	RuleID   string
	Status   Status
	Decision Decision // set to override the claimed decision (suppressed, skipped provider)
	Reason   string
	Provider string
	Model    string
	Tokens   int
	// Day, Account and Reserved reconcile a background turn's token reservation.
	Day      string
	Account  string
	Reserved int
}

// ErrConflict is a rule write that lost a race with another write.
var ErrConflict = errors.New("muxrules: the rule changed; reload it")

// ErrNotFound is an unknown rule.
var ErrNotFound = errors.New("muxrules: no such rule")

// Store persists rules, claims, budgets and the run log.
type Store interface {
	// SaveRule inserts r when prevRevision is 0, or replaces the row whose revision is
	// prevRevision. Any other state is ErrConflict.
	SaveRule(ctx context.Context, r Rule, prevRevision int) error
	Rule(ctx context.Context, id string) (Rule, error)
	Rules(ctx context.Context, profile string) ([]Rule, error)
	// SetState moves the rule at revision from one of from to to.
	SetState(ctx context.Context, id string, revision int, from []RuleState, to RuleState, now time.Time) error
	DeleteRule(ctx context.Context, id string) error
	GlobalPaused(ctx context.Context, profile string) (bool, error)
	SetGlobalPaused(ctx context.Context, profile string, paused bool) error

	// Claim, in one transaction, claims the item for the rule revision, records the decision and
	// reserves the budget.
	Claim(ctx context.Context, req ClaimRequest) (ClaimResult, error)
	// FinishAction settles a claimed action's log row and token reservation.
	FinishAction(ctx context.Context, f Finish) error

	Log(ctx context.Context, profile string, limit int) ([]LogEntry, error)
	ClearLog(ctx context.Context, profile string) error
	// Prune drops run log rows older than before or beyond the newest keep per profile, and
	// claims and budgets no evaluation can reach any more.
	Prune(ctx context.Context, now time.Time, keep int) error
}

// SQLStore is the SQLite Store. The caller creates the tables with Schema.
type SQLStore struct{ DB *sql.DB }

// NewSQLStore returns a store over db.
func NewSQLStore(db *sql.DB) *SQLStore { return &SQLStore{DB: db} }

func ms(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

func fromMS(v int64) time.Time {
	if v == 0 {
		return time.Time{}
	}
	return time.UnixMilli(v).UTC()
}

func (s *SQLStore) SaveRule(ctx context.Context, r Rule, prevRevision int) error {
	spec, err := json.Marshal(r.Spec)
	if err != nil {
		return err
	}
	var res sql.Result
	if prevRevision == 0 {
		res, err = s.DB.ExecContext(ctx, `INSERT INTO most_muxai_rule (id, profile, revision, state, spec,
			creating_turn, approval_hash, policy_version, created_ts, updated_ts, next_eligible_ts, last_outcome, last_run_ts)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT(id) DO NOTHING`,
			r.ID, r.Profile, r.Revision, r.State, string(spec), r.CreatingTurn, r.ApprovalHash, r.PolicyVersion,
			ms(r.CreatedAt), ms(r.UpdatedAt), ms(r.NextEligible), r.LastOutcome, ms(r.LastRun))
	} else {
		res, err = s.DB.ExecContext(ctx, `UPDATE most_muxai_rule SET revision = ?, state = ?, spec = ?,
			approval_hash = ?, policy_version = ?, updated_ts = ?, next_eligible_ts = ?
			WHERE id = ? AND profile = ? AND revision = ?`,
			r.Revision, r.State, string(spec), r.ApprovalHash, r.PolicyVersion, ms(r.UpdatedAt), ms(r.NextEligible),
			r.ID, r.Profile, prevRevision)
	}
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrConflict
	}
	return nil
}

const ruleCols = `id, profile, revision, state, spec, creating_turn, approval_hash, policy_version,
	created_ts, updated_ts, next_eligible_ts, last_outcome, last_run_ts`

type scanner interface{ Scan(...any) error }

func scanRule(sc scanner) (Rule, error) {
	var r Rule
	var spec string
	var created, updated, next, last int64
	if err := sc.Scan(&r.ID, &r.Profile, &r.Revision, &r.State, &spec, &r.CreatingTurn, &r.ApprovalHash,
		&r.PolicyVersion, &created, &updated, &next, &r.LastOutcome, &last); err != nil {
		return Rule{}, err
	}
	if err := json.Unmarshal([]byte(spec), &r.Spec); err != nil {
		return Rule{}, err
	}
	r.CreatedAt, r.UpdatedAt, r.NextEligible, r.LastRun = fromMS(created), fromMS(updated), fromMS(next), fromMS(last)
	return r, nil
}

func (s *SQLStore) Rule(ctx context.Context, id string) (Rule, error) {
	r, err := scanRule(s.DB.QueryRowContext(ctx, `SELECT `+ruleCols+` FROM most_muxai_rule WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Rule{}, ErrNotFound
	}
	return r, err
}

func (s *SQLStore) Rules(ctx context.Context, profile string) ([]Rule, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+ruleCols+` FROM most_muxai_rule WHERE profile = ?
		ORDER BY created_ts, id`, profile)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Rule
	for rows.Next() {
		r, err := scanRule(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *SQLStore) SetState(ctx context.Context, id string, revision int, from []RuleState, to RuleState, now time.Time) error {
	for _, f := range from {
		res, err := s.DB.ExecContext(ctx, `UPDATE most_muxai_rule SET state = ?, updated_ts = ?
			WHERE id = ? AND revision = ? AND state = ?`, to, ms(now), id, revision, f)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 1 {
			return nil
		}
	}
	return ErrConflict
}

func (s *SQLStore) DeleteRule(ctx context.Context, id string) error {
	res, err := s.DB.ExecContext(ctx, `DELETE FROM most_muxai_rule WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	// Claims stay until pruned, so a re-delivered item never reaches a recreated ID.
	return nil
}

func (s *SQLStore) GlobalPaused(ctx context.Context, profile string) (bool, error) {
	var p bool
	err := s.DB.QueryRowContext(ctx, `SELECT paused FROM most_muxai_rules_state WHERE profile = ?`, profile).Scan(&p)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return p, err
}

func (s *SQLStore) SetGlobalPaused(ctx context.Context, profile string, paused bool) error {
	_, err := s.DB.ExecContext(ctx, `INSERT INTO most_muxai_rules_state (profile, paused) VALUES (?, ?)
		ON CONFLICT(profile) DO UPDATE SET paused = excluded.paused`, profile, paused)
	return err
}

func (s *SQLStore) Claim(ctx context.Context, req ClaimRequest) (out ClaimResult, err error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return ClaimResult{}, err
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()
	r := req.Rule
	now := ms(req.Now)
	ref := req.EventRef

	// The rule must still be enabled at this revision inside the transaction.
	var state RuleState
	var next int64
	err = tx.QueryRowContext(ctx, `SELECT state, next_eligible_ts FROM most_muxai_rule WHERE id = ? AND revision = ?`,
		r.ID, r.Revision).Scan(&state, &next)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && state != StateEnabled) {
		err = nil
		_ = tx.Rollback()
		return ClaimResult{Decision: DecisionSkippedInactive}, nil
	}
	if err != nil {
		return ClaimResult{}, err
	}

	res, err := tx.ExecContext(ctx, `INSERT INTO most_muxai_rule_claim (rule_id, revision, event_id, claimed_ts)
		VALUES (?, ?, ?, ?) ON CONFLICT DO NOTHING`, r.ID, r.Revision, ref, now)
	if err != nil {
		return ClaimResult{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		_ = tx.Rollback()
		return ClaimResult{Duplicate: true}, nil
	}

	logRow := func(kind ActionKind, d Decision, st Status, reason string) (int64, error) {
		res, err := tx.ExecContext(ctx, `INSERT INTO most_muxai_run_log (ts, profile, rule_id, revision, event_ref,
			action_kind, decision, action_status, reason) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			now, r.Profile, r.ID, r.Revision, ref, kind, d, st, reason)
		if err != nil {
			return 0, err
		}
		return res.LastInsertId()
	}
	ruleSkip := func(d Decision, reason string) (ClaimResult, error) {
		if _, err := logRow("", d, StatusSkipped, reason); err != nil {
			return ClaimResult{}, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE most_muxai_rule SET last_outcome = ? WHERE id = ?`, d, r.ID); err != nil {
			return ClaimResult{}, err
		}
		return ClaimResult{Decision: d}, tx.Commit()
	}

	if now < next {
		return ruleSkip(DecisionSkippedCooldown, "cooldown")
	}
	var runs int
	if err = tx.QueryRowContext(ctx, `SELECT runs FROM most_muxai_budget WHERE day = ? AND scope = 'rule' AND key = ?`,
		req.Day, r.ID).Scan(&runs); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return ClaimResult{}, err
	}
	err = nil
	if req.DailyRuns > 0 && runs >= req.DailyRuns {
		return ruleSkip(DecisionSkippedBudget, "rule_daily_runs")
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO most_muxai_budget (day, scope, key, runs) VALUES (?, 'rule', ?, 1)
		ON CONFLICT(day, scope, key) DO UPDATE SET runs = runs + 1`, req.Day, r.ID); err != nil {
		return ClaimResult{}, err
	}
	if r.Spec.OneShot {
		// A one-shot rule claims once, whatever happens to the action afterwards.
		res, err := tx.ExecContext(ctx, `UPDATE most_muxai_rule SET state = ?, updated_ts = ?
			WHERE id = ? AND revision = ? AND state = ?`, StateCompleted, now, r.ID, r.Revision, StateEnabled)
		if err != nil {
			return ClaimResult{}, err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			_ = tx.Rollback()
			return ClaimResult{Decision: DecisionSkippedInactive}, nil
		}
	}
	nextEligible := req.Now.Add(time.Duration(r.Spec.Limits.CooldownSeconds) * time.Second)

	out.Decision = DecisionSkippedOverlap
	for _, a := range r.Spec.Actions {
		kind := a.Kind()
		ca := ClaimedAction{Action: a, Decision: DecisionMatched, Status: StatusPending}
		res, err := tx.ExecContext(ctx, `INSERT INTO most_muxai_item_action (profile, event_id, action_kind, rule_id, claimed_ts)
			VALUES (?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`, r.Profile, ref, kind, r.ID, now)
		if err != nil {
			return ClaimResult{}, err
		}
		reason := ""
		if n, _ := res.RowsAffected(); n == 0 {
			ca.Decision, ca.Status, reason = DecisionSkippedOverlap, StatusSkipped, "another rule acted"
		} else if a.Turn != nil {
			switch {
			case req.Incognito:
				ca.Decision, ca.Status, reason = DecisionSuppressedIncognito, StatusSkipped, "incognito"
			case req.AccountDailyTokens <= 0:
				ca.Unbudgeted = true
			default:
				var used int
				if err := tx.QueryRowContext(ctx, `SELECT tokens FROM most_muxai_budget WHERE day = ? AND scope = 'account' AND key = ?`,
					req.Day, a.Turn.AccountID).Scan(&used); err != nil && !errors.Is(err, sql.ErrNoRows) {
					return ClaimResult{}, err
				}
				if req.TurnTokens <= 0 || used+req.TurnTokens > req.AccountDailyTokens {
					ca.Decision, ca.Status, reason = DecisionSkippedBudget, StatusSkipped, "account_daily_tokens"
				} else {
					if _, err := tx.ExecContext(ctx, `INSERT INTO most_muxai_budget (day, scope, key, tokens) VALUES (?, 'account', ?, ?)
						ON CONFLICT(day, scope, key) DO UPDATE SET tokens = tokens + excluded.tokens`,
						req.Day, a.Turn.AccountID, req.TurnTokens); err != nil {
						return ClaimResult{}, err
					}
					ca.Reserved = req.TurnTokens
				}
			}
		}
		if ca.LogID, err = logRow(kind, ca.Decision, ca.Status, reason); err != nil {
			return ClaimResult{}, err
		}
		if ca.Decision == DecisionMatched {
			out.Decision = DecisionMatched
		} else if out.Decision != DecisionMatched && ca.Decision != DecisionSkippedOverlap {
			out.Decision = ca.Decision
		}
		out.Actions = append(out.Actions, ca)
	}
	if _, err = tx.ExecContext(ctx, `UPDATE most_muxai_rule SET next_eligible_ts = ?, last_run_ts = ?, last_outcome = ?
		WHERE id = ?`, ms(nextEligible), now, out.Decision, r.ID); err != nil {
		return ClaimResult{}, err
	}
	return out, tx.Commit()
}

func (s *SQLStore) FinishAction(ctx context.Context, f Finish) (err error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()
	if _, err = tx.ExecContext(ctx, `UPDATE most_muxai_run_log SET action_status = ?,
		decision = CASE WHEN ? = '' THEN decision ELSE ? END, reason = ?, provider = ?, model = ?, tokens = ?
		WHERE id = ?`, f.Status, f.Decision, f.Decision, f.Reason, f.Provider, f.Model, f.Tokens, f.LogID); err != nil {
		return err
	}
	// Settle a reservation to what the run used, or count the tokens of a run that reserved none.
	if f.Account != "" && (f.Reserved > 0 || f.Tokens > 0) {
		if err = settleTokens(ctx, tx, f.Day, f.Account, f.Reserved, f.Tokens); err != nil {
			return err
		}
	}
	outcome := string(f.Status)
	if f.Decision != "" {
		outcome = string(f.Decision)
	}
	if _, err = tx.ExecContext(ctx, `UPDATE most_muxai_rule SET last_outcome = ? WHERE id = ?`, outcome, f.RuleID); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *SQLStore) Log(ctx context.Context, profile string, limit int) ([]LogEntry, error) {
	if limit <= 0 || limit > LogMaxEntries {
		limit = LogMaxEntries
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT id, ts, profile, rule_id, revision, event_ref, action_kind, decision,
		action_status, reason, provider, model, tokens FROM most_muxai_run_log WHERE profile = ?
		ORDER BY ts DESC, id DESC LIMIT ?`, profile, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []LogEntry
	for rows.Next() {
		var e LogEntry
		var ts int64
		if err := rows.Scan(&e.ID, &ts, &e.Profile, &e.RuleID, &e.Revision, &e.EventRef, &e.Action, &e.Decision,
			&e.Status, &e.Reason, &e.Provider, &e.Model, &e.Tokens); err != nil {
			return nil, err
		}
		e.Time = fromMS(ts)
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *SQLStore) ClearLog(ctx context.Context, profile string) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM most_muxai_run_log WHERE profile = ?`, profile)
	return err
}

// claimHorizon is how long claims outlive their item: well past the catch-up window, so a
// re-delivered item is still a duplicate.
const claimHorizon = 48 * time.Hour

func (s *SQLStore) Prune(ctx context.Context, now time.Time, keep int) error {
	stmts := []struct {
		q    string
		args []any
	}{
		{`DELETE FROM most_muxai_run_log WHERE ts < ?`, []any{ms(now.Add(-LogRetention))}},
		{`DELETE FROM most_muxai_run_log WHERE id IN (SELECT id FROM (SELECT id, ROW_NUMBER() OVER
			(PARTITION BY profile ORDER BY ts DESC, id DESC) AS n FROM most_muxai_run_log) WHERE n > ?)`, []any{keep}},
		{`DELETE FROM most_muxai_rule_claim WHERE claimed_ts < ?`, []any{ms(now.Add(-claimHorizon))}},
		{`DELETE FROM most_muxai_item_action WHERE claimed_ts < ?`, []any{ms(now.Add(-claimHorizon))}},
		{`DELETE FROM most_muxai_budget WHERE day < ?`, []any{now.Add(-claimHorizon).UTC().Format(time.DateOnly)}},
	}
	for _, st := range stmts {
		if _, err := s.DB.ExecContext(ctx, st.q, st.args...); err != nil {
			return err
		}
	}
	return nil
}

// settleTokens moves an account's daily tokens from what was reserved to what was used.
func settleTokens(ctx context.Context, db interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, day, account string, reserved, used int) error {
	used = max(0, used)
	_, err := db.ExecContext(ctx, `INSERT INTO most_muxai_budget (day, scope, key, tokens) VALUES (?, 'account', ?, ?)
		ON CONFLICT(day, scope, key) DO UPDATE SET tokens = MAX(0, tokens - ? + ?)`, day, account, used, reserved, used)
	return err
}

// ReserveRun reserves one background run that no rule claims, such as a scheduled follow-up's
// (mux-ai.md "Scheduled follow-ups"): one of dailyRuns for scope and key, and tokens against the
// provider account's daily budget, in one transaction. reason names the budget that is used up,
// and nothing is reserved then. dailyRuns 0 is no cap and accountDaily 0 no budget (No limits):
// the run is still counted.
func (s *SQLStore) ReserveRun(ctx context.Context, day, scope, key string, dailyRuns int, account string,
	tokens, accountDaily int) (reason string, err error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer func() {
		if err != nil || reason != "" {
			_ = tx.Rollback()
		}
	}()
	var runs, used int
	if err = tx.QueryRowContext(ctx, `SELECT runs FROM most_muxai_budget WHERE day = ? AND scope = ? AND key = ?`,
		day, scope, key).Scan(&runs); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	if err = tx.QueryRowContext(ctx, `SELECT tokens FROM most_muxai_budget WHERE day = ? AND scope = 'account' AND key = ?`,
		day, account).Scan(&used); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	err = nil
	switch {
	case dailyRuns > 0 && runs >= dailyRuns:
		return scope + "_daily_runs", nil
	case accountDaily > 0 && used+tokens > accountDaily:
		return "account_daily_tokens", nil
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO most_muxai_budget (day, scope, key, runs) VALUES (?, ?, ?, 1)
		ON CONFLICT(day, scope, key) DO UPDATE SET runs = runs + 1`, day, scope, key); err != nil {
		return "", err
	}
	if accountDaily > 0 && tokens > 0 {
		if _, err = tx.ExecContext(ctx, `INSERT INTO most_muxai_budget (day, scope, key, tokens) VALUES (?, 'account', ?, ?)
			ON CONFLICT(day, scope, key) DO UPDATE SET tokens = tokens + excluded.tokens`, day, account, tokens); err != nil {
			return "", err
		}
	}
	return "", tx.Commit()
}

// SettleRun returns the unused part of a ReserveRun token reservation, or counts the tokens of a
// run that reserved none.
func (s *SQLStore) SettleRun(ctx context.Context, day, account string, reserved, used int) error {
	return settleTokens(ctx, s.DB, day, account, reserved, used)
}

// Usage is the day's background use: tokens by provider account, and runs by rule and follow-up.
func (s *SQLStore) Usage(ctx context.Context, day string) (Usage, error) {
	u := Usage{Day: day, Accounts: []UsageRow{}, Rules: []UsageRow{}, Followups: []UsageRow{}}
	rows, err := s.DB.QueryContext(ctx, `SELECT scope, key, runs, tokens FROM most_muxai_budget WHERE day = ?
		ORDER BY scope, key`, day)
	if err != nil {
		return Usage{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var scope string
		var r UsageRow
		if err := rows.Scan(&scope, &r.ID, &r.Runs, &r.Tokens); err != nil {
			return Usage{}, err
		}
		switch scope {
		case "account":
			u.Accounts = append(u.Accounts, UsageRow{ID: r.ID, Tokens: r.Tokens})
		case "rule":
			u.Rules = append(u.Rules, UsageRow{ID: r.ID, Runs: r.Runs})
		case "followup":
			u.Followups = append(u.Followups, UsageRow{ID: r.ID, Runs: r.Runs})
		}
	}
	return u, rows.Err()
}
