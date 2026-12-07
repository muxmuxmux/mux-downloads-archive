package muxrules

import (
	"bytes"
	"encoding/json"
	"time"

	"most/core/muxai"
)

// Mode is the Background AI setting (mux-ai.md "Background AI setting").
type Mode string

const (
	// ModeOff runs no background turn: rules are not evaluated and due follow-ups are skipped.
	ModeOff Mode = "off"
	// ModeLimited applies the user's editable limits. It is the default.
	ModeLimited Mode = "limited"
	// ModeUnlimited drops the daily caps and token budgets; each run keeps an interactive
	// reply's bounds.
	ModeUnlimited Mode = "unlimited"
)

// BackgroundLimits are the With limits caps. Every one is a whole number from 1 to its maximum.
type BackgroundLimits struct {
	RunCalls           int `json:"run_calls"`
	RunTokens          int `json:"run_tokens"`
	RunMinutes         int `json:"run_minutes"`
	DailyRuns          int `json:"daily_runs"`
	AccountDailyTokens int `json:"account_daily_tokens"`
}

// DefaultLimits are today's caps, which apply until the user changes them.
var DefaultLimits = BackgroundLimits{
	RunCalls:           MaxTurnCalls,
	RunTokens:          DefaultTurnTokens,
	RunMinutes:         int(TurnTimeout / time.Minute),
	DailyRuns:          DefaultDailyRuns,
	AccountDailyTokens: DefaultAccountDailyTokens,
}

// LimitMaximums are the largest values the user can set. A run never goes past an interactive
// reply's model calls and time.
var LimitMaximums = BackgroundLimits{
	RunCalls:           muxai.InteractiveMaxCalls,
	RunTokens:          1_000_000,
	RunMinutes:         int(muxai.InteractiveTimeout / time.Minute),
	DailyRuns:          1_000,
	AccountDailyTokens: 10_000_000,
}

// Background is the stored setting.
type Background struct {
	Mode   Mode             `json:"mode"`
	Limits BackgroundLimits `json:"limits"`
}

// DefaultBackground is the setting before the user changes it: With limits at today's caps.
func DefaultBackground() Background { return Background{Mode: ModeLimited, Limits: DefaultLimits} }

// Validate refuses an unknown mode or a limit outside 1 to its maximum. The message names the
// field and its range.
func (b Background) Validate() error {
	switch b.Mode {
	case ModeOff, ModeLimited, ModeUnlimited:
	default:
		return invalid("mode: must be off, limited or unlimited")
	}
	l, m := b.Limits, LimitMaximums
	for _, f := range []struct {
		name   string
		v, max int
	}{
		{"run_calls", l.RunCalls, m.RunCalls},
		{"run_tokens", l.RunTokens, m.RunTokens},
		{"run_minutes", l.RunMinutes, m.RunMinutes},
		{"daily_runs", l.DailyRuns, m.DailyRuns},
		{"account_daily_tokens", l.AccountDailyTokens, m.AccountDailyTokens},
	} {
		if f.v < 1 || f.v > f.max {
			return invalid("limits.%s: must be a whole number from 1 to %d", f.name, f.max)
		}
	}
	return nil
}

// DecodeBackground decodes a set request or a stored setting strictly: unknown fields, fractions
// and missing limits are refused. An omitted limits object keeps cur's limits.
func DecodeBackground(raw []byte, cur Background) (Background, error) {
	var in struct {
		Mode   Mode            `json:"mode"`
		Limits json.RawMessage `json:"limits"`
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&in); err != nil {
		return Background{}, invalid("background: expected mode and limits")
	}
	b := Background{Mode: in.Mode, Limits: cur.Limits}
	if len(in.Limits) > 0 && string(in.Limits) != "null" {
		var l struct {
			RunCalls           *int `json:"run_calls"`
			RunTokens          *int `json:"run_tokens"`
			RunMinutes         *int `json:"run_minutes"`
			DailyRuns          *int `json:"daily_runs"`
			AccountDailyTokens *int `json:"account_daily_tokens"`
		}
		ld := json.NewDecoder(bytes.NewReader(in.Limits))
		ld.DisallowUnknownFields()
		if err := ld.Decode(&l); err != nil {
			return Background{}, invalid("limits: every limit must be a whole number")
		}
		for name, p := range map[string]*int{"run_calls": l.RunCalls, "run_tokens": l.RunTokens, "run_minutes": l.RunMinutes,
			"daily_runs": l.DailyRuns, "account_daily_tokens": l.AccountDailyTokens} {
			if p == nil {
				return Background{}, invalid("limits.%s: required", name)
			}
		}
		b.Limits = BackgroundLimits{RunCalls: *l.RunCalls, RunTokens: *l.RunTokens, RunMinutes: *l.RunMinutes,
			DailyRuns: *l.DailyRuns, AccountDailyTokens: *l.AccountDailyTokens}
	}
	return b, b.Validate()
}

// ParseStoredBackground reads the stored setting. Nothing stored, or anything unreadable, is the
// default, so behaviour stays as it was.
func ParseStoredBackground(raw string) Background {
	if raw == "" {
		return DefaultBackground()
	}
	b, err := DecodeBackground([]byte(raw), DefaultBackground())
	if err != nil {
		return DefaultBackground()
	}
	return b
}

// RunBounds are one run's model calls, tokens (0 is no bound) and time.
type RunBounds struct {
	Calls   int           `json:"calls"`
	Tokens  int           `json:"tokens"`
	Timeout time.Duration `json:"-"`
	Minutes int           `json:"minutes"`
}

// Run is the bounds a run started now gets: With limits the user's values, No limits an
// interactive reply's.
func (b Background) Run() RunBounds {
	if b.Mode == ModeUnlimited {
		return RunBounds{Calls: muxai.InteractiveMaxCalls, Timeout: muxai.InteractiveTimeout,
			Minutes: int(muxai.InteractiveTimeout / time.Minute)}
	}
	return RunBounds{Calls: b.Limits.RunCalls, Tokens: b.Limits.RunTokens,
		Timeout: time.Duration(b.Limits.RunMinutes) * time.Minute, Minutes: b.Limits.RunMinutes}
}

// Budgeted reports whether the daily run caps and token budgets apply.
func (b Background) Budgeted() bool { return b.Mode == ModeLimited }

// narrow applies a rule's own approved limits that are below the defaults. A rule at the defaults
// follows the setting.
func (r RunBounds) narrow(t *BackgroundTurn) RunBounds {
	if t.MaxCalls > 0 && t.MaxCalls < MaxTurnCalls {
		r.Calls = min(r.Calls, t.MaxCalls)
	}
	if t.MaxTokens > 0 && t.MaxTokens < DefaultTurnTokens && (r.Tokens == 0 || t.MaxTokens < r.Tokens) {
		r.Tokens = t.MaxTokens
	}
	return r
}

// ruleDailyRuns is a rule's daily run cap under b: 0 for none (No limits), else the setting's,
// lowered by the rule's own approved value when that is below the default.
func (b Background) ruleDailyRuns(spec Spec) int {
	own := spec.Limits.DailyRuns
	lowered := own > 0 && own < DefaultDailyRuns
	switch {
	case !b.Budgeted() && lowered:
		return own
	case !b.Budgeted():
		return 0
	case lowered:
		return min(own, b.Limits.DailyRuns)
	}
	return b.Limits.DailyRuns
}

// UsageRow is one account's tokens or one rule's or follow-up's runs today.
type UsageRow struct {
	ID     string `json:"id"`
	Runs   int    `json:"runs"`
	Tokens int    `json:"tokens"`
}

// Usage is today's background use, in the user's local day.
type Usage struct {
	Day       string     `json:"day"`
	Accounts  []UsageRow `json:"accounts"`
	Rules     []UsageRow `json:"rules"`
	Followups []UsageRow `json:"followups"`
}
