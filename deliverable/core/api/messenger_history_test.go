package api

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/util/dbutil"
	_ "go.mau.fi/util/dbutil/litestream"

	"most/core/networks"
	"most/core/store"
)

func TestExtractPINZeroesEveryBuffer(t *testing.T) {
	raw := json.RawMessage(`"123456"`)
	pin, err := extractPIN(raw)
	if err != nil || string(pin) != "123456" {
		t.Fatalf("pin = %q, %v", pin, err)
	}
	for _, b := range raw {
		if b != 0 {
			t.Fatal("the request bytes still hold the PIN")
		}
	}
	for _, bad := range []string{`"12345"`, `"1234567"`, `"12a456"`, `123456`, `null`, ``} {
		raw := json.RawMessage(bad)
		if _, err := extractPIN(raw); !errors.Is(err, networks.ErrHistoryPINFormat) {
			t.Fatalf("%q accepted", bad)
		}
		for _, b := range raw {
			if b != 0 {
				t.Fatalf("%q was not zeroed", bad)
			}
		}
	}
}

func TestRestoreRequestNeverKeepsThePIN(t *testing.T) {
	c := &Core{ctx: context.Background(), log: zerolog.Nop()}
	params := json.RawMessage(`{"account_id":"messenger:me","pin":"12a456"}`)
	if _, err := c.restoreMessengerHistory(params); !errors.Is(err, networks.ErrHistoryPINFormat) {
		t.Fatalf("err = %v", err)
	}
	for _, b := range params {
		if b != 0 {
			t.Fatal("restore params were not zeroed")
		}
	}
}

func intPtr(n int) *int { return &n }

func TestEncHistoryAttemptsGate(t *testing.T) {
	for _, tc := range []struct {
		attempts  *int
		confirmed bool
		want      error
	}{
		{nil, false, nil},
		{intPtr(5), false, nil},
		{intPtr(3), false, nil},
		{intPtr(2), false, errEncHistoryConfirm},
		{intPtr(1), false, errEncHistoryConfirm},
		{intPtr(2), true, nil},
		{intPtr(1), true, nil},
		{intPtr(0), true, errEncHistoryNoAttempts},
		{intPtr(0), false, errEncHistoryNoAttempts},
	} {
		if got := encHistoryNeedsConfirm(tc.attempts, tc.confirmed); !errors.Is(got, tc.want) && got != tc.want {
			t.Fatalf("attempts %v confirmed %v: got %v want %v", tc.attempts, tc.confirmed, got, tc.want)
		}
	}
}

func TestEncHistoryPacing(t *testing.T) {
	now := time.Date(2026, 12, 2, 23, 0, 0, 0, time.UTC)
	var s encHistoryState
	if s.due(now) != 0 {
		t.Fatal("an idle job must not be due")
	}
	s.start([]int64{11, 12})
	if s.due(now) != 1 || s.Total != 2 {
		t.Fatalf("a new job should run at once: %+v", s)
	}
	s.afterPage(now, 25, false, nil)
	if got := time.UnixMilli(s.due(now)).Sub(now); got != encHistoryGap {
		t.Fatalf("gap = %v", got)
	}
	s.Pages = encHistoryDayCap
	s.Next = 0
	if got := time.UnixMilli(s.due(now)); !got.Equal(time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("the daily cap should wait for the next day, got %v", got)
	}
	tomorrow := now.Add(2 * time.Hour)
	if s.due(tomorrow) != 1 {
		t.Fatal("the cap should reset the next day")
	}
	s.afterPage(tomorrow, 0, false, nil)
	if s.Pages != 1 || s.Day != "2026-12-03" {
		t.Fatalf("day counter = %+v", s)
	}
	s.Paused = true
	if s.due(tomorrow) != 0 {
		t.Fatal("a paused job must not run")
	}
}

func TestEncHistoryProgressAndErrors(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	var s encHistoryState
	s.start([]int64{1, 2, 3})
	s.afterPage(now, 25, false, nil)
	if s.Done != 0 || !s.Reopened || s.Messages != 25 {
		t.Fatalf("mid-chat = %+v", s)
	}
	s.afterPage(now, 10, true, nil)
	if s.Done != 1 || s.Reopened || len(s.Queue) != 2 || s.Queue[0] != 2 {
		t.Fatalf("after chat 1 = %+v", s)
	}
	s.afterPage(now, 0, false, errors.New("provider error"))
	if s.Done != 2 || s.Queue[0] != 3 || !strings.Contains(s.Status, "Continuing") {
		t.Fatalf("an error must move on: %+v", s)
	}
	s.nextChat()
	if s.Active || s.Done != 3 || s.Status != "Restored 35 messages from 3 chats." {
		t.Fatalf("finished = %+v", s)
	}
	s.start(nil)
	if s.Active || s.Total != 0 {
		t.Fatalf("an account without encrypted chats finishes at once: %+v", s)
	}
}

type fakeEncPager struct {
	calls   []int64
	reopens []bool
	results []fakeEncPage
}

type fakeEncPage struct {
	added      int
	done, skip bool
	err        error
}

func (f *fakeEncPager) page(_ context.Context, _ *store.Account, conv int64, reopen bool) (int, bool, bool, error) {
	f.calls = append(f.calls, conv)
	f.reopens = append(f.reopens, reopen)
	r := f.results[0]
	f.results = f.results[1:]
	return r.added, r.done, r.skip, r.err
}

func newEncHistoryCore(t *testing.T, now *time.Time) *Core {
	t.Helper()
	ctx := context.Background()
	db, err := dbutil.NewFromConfig("most", dbutil.Config{PoolConfig: dbutil.PoolConfig{
		Type: "sqlite3-fk-wal", URI: "file:" + filepath.Join(t.TempDir(), "most.db") + "?_txlock=immediate", MaxOpenConns: 5, MaxIdleConns: 1,
	}}, dbutil.ZeroLogger(zerolog.Nop()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	st := store.New(db.RawDB)
	if err = st.Upgrade(ctx); err != nil {
		t.Fatal(err)
	}
	if err = st.UpsertAccount(ctx, &store.Account{ID: "messenger:me", Network: "messenger", LoginID: "me"}); err != nil {
		t.Fatal(err)
	}
	return &Core{Store: st, ctx: ctx, log: zerolog.Nop(), cfg: Config{Now: func() time.Time { return *now }}}
}

func TestEncHistoryStepRunsOnePacedPageAtATime(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	c := newEncHistoryCore(t, &now)
	var s encHistoryState
	s.start([]int64{7, 8, 9})
	if err := c.saveEncHistory("messenger:me", s); err != nil {
		t.Fatal(err)
	}
	pager := &fakeEncPager{results: []fakeEncPage{
		{added: 25},
		{added: 3, done: true},
		{skip: true},
		{err: errEncHistoryOffline},
		{added: 4, done: true},
	}}
	if wait := c.encHistoryStep(pager); wait != 0 {
		t.Fatalf("first page wait = %v", wait)
	}
	if wait := c.encHistoryStep(pager); wait != encHistoryGap || len(pager.calls) != 1 {
		t.Fatalf("the next page must wait %v, got %v after %d calls", encHistoryGap, wait, len(pager.calls))
	}
	now = now.Add(encHistoryGap)
	c.encHistoryStep(pager) // chat 7 finishes
	now = now.Add(encHistoryGap)
	c.encHistoryStep(pager) // chat 8 is not encrypted
	c.encHistoryStep(pager) // chat 9: the account is offline
	state, _ := c.encHistoryState("messenger:me")
	if state.Queue[0] != 9 || state.Status != "Waiting for the Messenger account to connect." || state.Done != 2 {
		t.Fatalf("offline = %+v", state)
	}
	if wait := c.encHistoryStep(pager); wait != encHistoryOffline {
		t.Fatalf("offline wait = %v", wait)
	}
	now = now.Add(encHistoryOffline)
	c.encHistoryStep(pager)
	state, _ = c.encHistoryState("messenger:me")
	if state.Active || state.Done != 3 || state.Messages != 32 || state.Pages != 3 {
		t.Fatalf("final = %+v", state)
	}
	want := []int64{7, 7, 8, 9, 9}
	wantReopen := []bool{true, false, true, true, true}
	for i := range want {
		if pager.calls[i] != want[i] || pager.reopens[i] != wantReopen[i] {
			t.Fatalf("calls = %v reopens = %v", pager.calls, pager.reopens)
		}
	}
	if wait := c.encHistoryStep(pager); wait != encHistoryIdle || len(pager.calls) != 5 {
		t.Fatal("a finished job must not page again")
	}
}

func TestEncHistoryPauseStopsPaging(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	c := newEncHistoryCore(t, &now)
	var s encHistoryState
	s.start([]int64{7})
	_ = c.saveEncHistory("messenger:me", s)
	if _, err := c.handleMessengerHistory("messenger_history.pause", json.RawMessage(`{"account_id":"messenger:me"}`)); err != nil {
		t.Fatal(err)
	}
	pager := &fakeEncPager{}
	if wait := c.encHistoryStep(pager); wait != encHistoryIdle || len(pager.calls) != 0 {
		t.Fatal("a paused job paged")
	}
	out, err := c.handleMessengerHistory("messenger_history.progress", json.RawMessage(`{"account_id":"messenger:me"}`))
	if err != nil {
		t.Fatal(err)
	}
	if p := out.(map[string]any); p["paused"] != true || p["total"] != 1 || p["supported"] != true {
		t.Fatalf("progress = %v", p)
	}
	if _, err := c.handleMessengerHistory("messenger_history.resume", json.RawMessage(`{"account_id":"messenger:me"}`)); err != nil {
		t.Fatal(err)
	}
	pager.results = []fakeEncPage{{added: 1, done: true}}
	c.encHistoryStep(pager)
	if len(pager.calls) != 1 {
		t.Fatal("a resumed job did not page")
	}
}

func TestEncHistoryProgressForOfflineMacAccount(t *testing.T) {
	if _, err := networks.Get("messenger"); err != nil {
		t.Skip("Messenger connector is disabled in this build")
	}
	now := time.Now()
	c := newEncHistoryCore(t, &now)
	c.cfg.MacHost = true
	const id = "messenger:fixture"
	if err := c.Store.UpsertAccount(t.Context(), &store.Account{
		ID: id, Network: "messenger", Kind: "chat", BridgeID: "messenger", LoginID: "fixture",
	}); err != nil {
		t.Fatal(err)
	}
	params := json.RawMessage(`{"account_id":"messenger:fixture"}`)
	raw, err := c.handleMessengerHistory("messenger_history.progress", params)
	if err != nil {
		t.Fatal(err)
	}
	out := raw.(map[string]any)
	if out["supported"] != true || out["connected"] != false {
		t.Fatalf("offline Mac history progress: %v", out)
	}
	_, err = c.handleMessengerHistory("messenger_history.status", params)
	if messengerHistoryErrorCode(err) != "messenger_history_offline" {
		t.Fatalf("offline status had unexpected error class: %v", err)
	}
}
