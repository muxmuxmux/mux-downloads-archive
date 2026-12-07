package muxrules

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

const (
	profile   = "p1"
	mailAcct  = "acct-mail-1"
	chatAcct  = "acct-signal-1"
	aiAcct    = "acct-muxai-1"
	alice     = "alice@example.com"
	bobPhone  = "+16135550101"
	canary    = "CANARY-BODY Alice says the door code is 4242"
	draftText = "Thanks, I will get back to you soon."
)

var t0 = time.Date(2026, 12, 2, 15, 0, 0, 0, time.UTC)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

type fakeNotifier struct {
	reqs []GroupRequest
	err  error
}

func (f *fakeNotifier) Group(_ context.Context, r GroupRequest) error {
	f.reqs = append(f.reqs, r)
	return f.err
}

type fakeDrafts struct {
	reqs []DraftRequest
	err  error
}

func (f *fakeDrafts) Save(_ context.Context, r DraftRequest) error {
	f.reqs = append(f.reqs, r)
	return f.err
}

type fakeRunner struct {
	reqs  []BackgroundRequest
	res   BackgroundResult
	err   error
	block bool
}

func (f *fakeRunner) Run(ctx context.Context, r BackgroundRequest) (BackgroundResult, error) {
	f.reqs = append(f.reqs, r)
	if f.block {
		<-ctx.Done()
		return BackgroundResult{}, ctx.Err()
	}
	return f.res, f.err
}

type fixture struct {
	t         *testing.T
	db        *sql.DB
	path      string
	clk       *clock
	svc       *Service
	notifier  *fakeNotifier
	drafts    *fakeDrafts
	runner    *fakeRunner
	incognito map[string]bool
	incCalls  int
	incHook   func(call int) bool
	health    Health
	// bg is the Background AI setting the service reads on every evaluation and run.
	bg Background
}

func openDB(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite3", "file:"+path+"?_foreign_keys=on&_txlock=immediate&_busy_timeout=5000")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(Schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func newFixture(t *testing.T) *fixture {
	f := &fixture{t: t, path: filepath.Join(t.TempDir(), "most.db"), clk: &clock{t: t0},
		notifier: &fakeNotifier{}, drafts: &fakeDrafts{},
		runner:    &fakeRunner{res: BackgroundResult{Provider: "openai", Model: "gpt-test", Tokens: 1200}},
		incognito: map[string]bool{}, health: HealthOK, bg: DefaultBackground()}
	f.db = openDB(t, f.path)
	f.svc = f.newService(f.db)
	return f
}

func (f *fixture) newService(db *sql.DB) *Service {
	svc, err := New(Options{
		Store: NewSQLStore(db),
		Incognito: func(_ context.Context, _, conv string) bool {
			f.incCalls++
			if f.incHook != nil {
				return f.incHook(f.incCalls)
			}
			return f.incognito[conv]
		},
		Health: func(context.Context, string) Health { return f.health },
		Accounts: func(_ context.Context, p, id string) (string, bool) {
			switch id {
			case mailAcct:
				return "gmail", p == profile
			case chatAcct:
				return "signal", p == profile
			case aiAcct:
				return "muxai", p == profile
			}
			return "", false
		},
		Notifier: f.notifier, Drafts: f.drafts, Runner: f.runner,
		Now: f.clk.now, Location: time.UTC,
		Background: func(context.Context) Background { return f.bg },
	})
	if err != nil {
		f.t.Fatal(err)
	}
	return svc
}

func mailSpec(actions ...Action) Spec {
	return Spec{Events: []EventType{EventIncomingMail}, Accounts: []string{mailAcct},
		When:    &Condition{Field: FieldSenderAddress, Value: alice},
		Actions: actions}
}

func draftAction() Action { return Action{Draft: &DraftOnMatch{Body: draftText}} }
func groupAction() Action {
	return Action{Group: &GroupNotifications{WindowSeconds: 600, GroupBy: GroupByConversation}}
}
func turnAction() Action {
	return Action{Turn: &BackgroundTurn{AccountID: aiAcct, Prompt: "Summarize the new mail."}}
}

// addRule reviews and saves an approved rule, as the proposal tool does.
func (f *fixture) addRule(spec Spec) Rule {
	f.t.Helper()
	rv, err := f.svc.ReviewProposal(context.Background(), profile, RuleProposal{Spec: spec}, nil)
	if err != nil {
		f.t.Fatal(err)
	}
	r, err := f.svc.SaveApproved(context.Background(), profile, "turn-1", rv)
	if err != nil {
		f.t.Fatal(err)
	}
	f.clk.add(time.Second) // distinct creation times order overlapping rules
	return r
}

var itemSeq int

func mailEvent() Event {
	itemSeq++
	return Event{Type: EventIncomingMail, Profile: profile, ItemID: fmt.Sprintf("item-%d", itemSeq),
		AccountID: mailAcct, ConversationID: "conv-42", Network: "gmail", SenderAddress: alice,
		Time: t0, Live: true}
}

func (f *fixture) eval(ev Event) []Outcome {
	f.t.Helper()
	if ev.Time.Equal(t0) {
		ev.Time = f.clk.now()
	}
	out, err := f.svc.Evaluate(context.Background(), ev)
	if err != nil {
		f.t.Fatal(err)
	}
	return out
}

func (f *fixture) log() []LogEntry {
	f.t.Helper()
	l, err := f.svc.Log(context.Background(), profile, 0)
	if err != nil {
		f.t.Fatal(err)
	}
	return l
}

func (f *fixture) rule(id string) Rule {
	f.t.Helper()
	r, err := f.svc.o.Store.Rule(context.Background(), id)
	if err != nil {
		f.t.Fatal(err)
	}
	return r
}

func find(out []Outcome, kind ActionKind) (Outcome, bool) {
	for _, o := range out {
		if o.Action == kind {
			return o, true
		}
	}
	return Outcome{}, false
}
