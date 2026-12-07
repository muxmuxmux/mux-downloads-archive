package api

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"most/core/muxai"
	"most/core/muxfollowup"
	"most/core/muxrules"
	"most/core/store"
)

// The Background AI setting (mux-ai.md "Background AI setting"). All data is synthetic.

type backgroundView struct {
	Mode     muxrules.Mode             `json:"mode"`
	Limits   muxrules.BackgroundLimits `json:"limits"`
	Defaults muxrules.BackgroundLimits `json:"defaults"`
	Maximums muxrules.BackgroundLimits `json:"maximums"`
	Run      muxrules.RunBounds        `json:"run"`
	Usage    muxrules.Usage            `json:"usage"`
}

func getBackground(t *testing.T, c *Core) backgroundView {
	t.Helper()
	var v backgroundView
	if err := json.Unmarshal(call(t, c, "muxai.background.get", nil), &v); err != nil {
		t.Fatal(err)
	}
	return v
}

// startCoreAt starts a core over dataDir, so a test can stop it and start another on the same Store.
func startCoreAt(t *testing.T, dataDir string) (*Core, func() []map[string]any) {
	t.Helper()
	var mu sync.Mutex
	var events []map[string]any
	ready := make(chan struct{}, 1)
	c, err := New(Config{DataDir: dataDir, LogLevel: "warn", Networks: []string{"none"}, OnEvent: func(data []byte) {
		var evt map[string]any
		_ = json.Unmarshal(data, &evt)
		mu.Lock()
		events = append(events, evt)
		mu.Unlock()
		if evt["type"] == "core.ready" {
			select {
			case ready <- struct{}{}:
			default:
			}
		}
	}})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-ready:
	case <-time.After(30 * time.Second):
		t.Fatal("core did not become ready")
	}
	return c, func() []map[string]any {
		mu.Lock()
		defer mu.Unlock()
		return append([]map[string]any(nil), events...)
	}
}

// get and set: the default is With limits at today's caps, a bad value is refused with its range
// and changes nothing, a change is announced, and the setting survives a Core restart.
func TestMuxAIBackgroundSettingPersists(t *testing.T) {
	t.Setenv("TMPDIR", os.Getenv("TMPDIR"))
	t.Setenv("HOME", os.Getenv("HOME"))
	dir := t.TempDir()
	c, events := startCoreAt(t, dir)
	v := getBackground(t, c)
	if v.Mode != muxrules.ModeLimited || v.Limits != muxrules.DefaultLimits || v.Defaults != muxrules.DefaultLimits ||
		v.Maximums != muxrules.LimitMaximums || v.Run.Calls != 3 || v.Run.Tokens != 20000 || v.Run.Minutes != 2 {
		t.Fatalf("default %+v", v)
	}
	if v.Usage.Day == "" || v.Usage.Accounts == nil {
		t.Fatalf("usage %+v", v.Usage)
	}
	limits := map[string]int{"run_calls": 5, "run_tokens": 40000, "run_minutes": 4, "daily_runs": 30, "account_daily_tokens": 500000}
	bad := map[string]int{"run_calls": 21, "run_tokens": 40000, "run_minutes": 4, "daily_runs": 30, "account_daily_tokens": 500000}
	if e := callErr(c, "muxai.background.set", map[string]any{"mode": "limited", "limits": bad}); e != "limits.run_calls: must be a whole number from 1 to 20" {
		t.Fatalf("bad value: %q", e)
	}
	if e := callErr(c, "muxai.background.set", map[string]any{"mode": "sometimes"}); !strings.Contains(e, "mode") {
		t.Fatalf("bad mode: %q", e)
	}
	if getBackground(t, c).Limits != muxrules.DefaultLimits {
		t.Fatal("a refused value changed the setting")
	}
	var set backgroundView
	_ = json.Unmarshal(call(t, c, "muxai.background.set", map[string]any{"mode": "limited", "limits": limits}), &set)
	want := muxrules.BackgroundLimits{RunCalls: 5, RunTokens: 40000, RunMinutes: 4, DailyRuns: 30, AccountDailyTokens: 500000}
	if set.Limits != want || set.Run.Calls != 5 || set.Run.Minutes != 4 {
		t.Fatalf("set %+v", set)
	}
	// Without limits the stored ones stay.
	call(t, c, "muxai.background.set", map[string]any{"mode": "unlimited"})
	if v := getBackground(t, c); v.Mode != muxrules.ModeUnlimited || v.Limits != want ||
		v.Run.Calls != muxai.InteractiveMaxCalls || v.Run.Tokens != 0 || v.Run.Minutes != 10 {
		t.Fatalf("no limits %+v", v)
	}
	changed := 0
	for _, e := range events() {
		if e["type"] == "muxai.background.changed" {
			changed++
		}
	}
	if changed != 2 {
		t.Fatalf("changed events %d", changed)
	}
	c.Shutdown()

	c2, _ := startCoreAt(t, dir)
	t.Cleanup(c2.Shutdown)
	if v := getBackground(t, c2); v.Mode != muxrules.ModeUnlimited || v.Limits != want {
		t.Fatalf("after restart %+v", v)
	}
}

// Off: a due follow-up does not run. It posts a quiet "Skipped" card; a recurring one moves to its
// next occurrence and a one-time one is done. Turning Background AI back on replays nothing.
func TestMuxAIBackgroundOffSkipsDueFollowups(t *testing.T) {
	f := newAutoFix(t)
	svc, err := f.c.muxAIFollowups()
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	once, err := svc.Create(ctx, store.EverythingProfile, "turn-1", "tomorrow at 9 check whether Bob replied",
		muxfollowup.Request{Instruction: "check whether Bob replied", When: muxfollowup.When{Date: "tomorrow", Time: "09:00"}})
	if err != nil {
		t.Fatal(err)
	}
	daily, err := svc.Create(ctx, store.EverythingProfile, "turn-2", "every day at 9 list my meetings",
		muxfollowup.Request{Instruction: "list my meetings", When: muxfollowup.When{Repeat: &muxfollowup.Repeat{
			Freq: muxfollowup.FreqDaily, ByHour: []int{9}}}})
	if err != nil {
		t.Fatal(err)
	}
	call(t, f.c, "muxai.background.set", map[string]any{"mode": "off"})
	f.clock.set(time.Date(2026, time.December, 3, 9, 0, 30, 0, time.UTC))
	f.c.fireMuxAIFollowups()
	until(t, "the skip cards", func() bool { return len(f.cards("followup_skipped")) == 2 })
	for _, card := range f.cards("followup_skipped") {
		var r struct {
			Reason string `json:"reason"`
		}
		_ = json.Unmarshal(card.Result, &r)
		if !strings.HasPrefix(card.Text, "Skipped: background AI is off.") || r.Reason != muxrules.ReasonOff ||
			card.Trust != muxai.TrustHostCard {
			t.Fatalf("skip card %+v", card)
		}
		if f.notified(card.ID) {
			t.Fatal("the skip card notified")
		}
	}
	if len(f.cards("followup_due", "followup_run")) != 0 {
		t.Fatal("a follow-up ran while off")
	}
	f.script.mu.Lock()
	calls := len(f.script.bodies)
	f.script.mu.Unlock()
	if calls != 0 {
		t.Fatalf("%d model calls while off", calls)
	}
	if got, _ := svc.Get(ctx, store.EverythingProfile, once.ID); got.State != muxfollowup.StateDone {
		t.Fatalf("one-time follow-up %+v", got)
	}
	got, _ := svc.Get(ctx, store.EverythingProfile, daily.ID)
	if got.State != muxfollowup.StateActive || time.UnixMilli(got.DueTS).UTC() != time.Date(2026, time.December, 4, 9, 0, 0, 0, time.UTC) {
		t.Fatalf("recurring follow-up %+v", got)
	}
	// Back on: nothing skipped is replayed.
	call(t, f.c, "muxai.background.set", map[string]any{"mode": "limited"})
	f.c.fireMuxAIFollowups()
	time.Sleep(100 * time.Millisecond)
	if len(f.cards("followup_due", "followup_run")) != 0 {
		t.Fatal("a skipped run was replayed")
	}
}

// Off: a rule's local action (Draft on match) still runs, and With limits the same rule runs again.
func TestMuxAIBackgroundOffKeepsLocalRuleActions(t *testing.T) {
	f := newAutoFix(t)
	svc, err := f.c.muxAIRules()
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	rv, err := svc.ReviewProposal(ctx, store.EverythingProfile, muxrules.RuleProposal{Spec: muxrules.Spec{
		Events: []muxrules.EventType{muxrules.EventIncomingMessage}, Accounts: []string{"signal:me"},
		When:    &muxrules.Condition{Field: muxrules.FieldConversation, Value: idStr(f.bob)},
		Actions: []muxrules.Action{{Draft: &muxrules.DraftOnMatch{Body: "On my way."}}}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SaveApproved(ctx, store.EverythingProfile, "turn-1", rv); err != nil {
		t.Fatal(err)
	}
	// The rules service runs on the real clock.
	ev := func(id string) muxrules.Event {
		return muxrules.Event{Type: muxrules.EventIncomingMessage, ItemID: id, AccountID: "signal:me",
			ConversationID: idStr(f.bob), Network: "signal", Time: time.Now(), Live: true, Profile: store.EverythingProfile}
	}
	// Draft on match uses no model, so it still runs while Background AI is off.
	call(t, f.c, "muxai.background.set", map[string]any{"mode": "off"})
	if out, err := svc.Evaluate(ctx, ev("1")); err != nil || len(out) != 1 || out[0].Action != muxrules.ActionDraftOnMatch ||
		out[0].Decision != muxrules.DecisionMatched {
		t.Fatalf("a local rule action while off: %+v %v", out, err)
	}
	call(t, f.c, "muxai.background.set", map[string]any{"mode": "limited"})
	if out, err := svc.Evaluate(ctx, ev("2")); err != nil || len(out) != 1 || out[0].Decision != muxrules.DecisionMatched {
		t.Fatalf("with limits: %+v %v", out, err)
	}
}

// No limits keeps the background send limits: a second send to the same chat within 10 minutes is
// refused, in the same run and in the next one.
func TestMuxAIBackgroundUnlimitedKeepsSendLimits(t *testing.T) {
	f := newAutoFix(t)
	call(t, f.c, "muxai.background.set", map[string]any{"mode": "unlimited"})
	f.script.replies = append(f.script.replies,
		sseCall("m", "c1", "mux__send_message", sendArgs(f.bob, "I'm driving")),
		sseCall("m", "c2", "mux__send_message", sendArgs(f.bob, "Really driving")),
		sseText("m", "Done."))
	f.runRule(f.bob, "signal", "signal:me", true, driving)
	if s := f.sent(); len(s) != 1 {
		t.Fatalf("sends %v", s)
	}
	not := f.cards(cardAutoNotSent)
	if len(not) != 1 || !strings.HasPrefix(not[0].Text, "Not sent to Bob: the limit for sends without your tap was reached") {
		t.Fatalf("not-sent %+v", not)
	}
	f.clock.set(f.clock.now().Add(5 * time.Minute))
	f.script.replies = append(f.script.replies,
		sseCall("m", "c3", "mux__send_message", sendArgs(f.bob, "Still driving")),
		sseText("m", "Done."))
	f.runRule(f.bob, "signal", "signal:me", true, driving)
	if s := f.sent(); len(s) != 1 || len(f.cards(cardAutoNotSent)) != 2 {
		t.Fatalf("a send within 10 minutes went out under No limits: %v", s)
	}
}
