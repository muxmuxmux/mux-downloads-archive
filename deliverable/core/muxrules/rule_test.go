package muxrules

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestDecodeSpecRejectsUnknownFieldsAndScripts(t *testing.T) {
	cases := map[string]string{
		"script field":     `{"events":["incoming_mail"],"accounts":["a"],"actions":[{"draft_on_match":{"body":"x"}}],"script":"send()"}`,
		"regex in when":    `{"events":["incoming_mail"],"accounts":["a"],"when":{"field":"sender_address","value":"alice@example.com","regex":".*"},"actions":[{"draft_on_match":{"body":"x"}}]}`,
		"body field":       `{"events":["incoming_mail"],"accounts":["a"],"when":{"field":"body","value":"urgent"},"actions":[{"draft_on_match":{"body":"x"}}]}`,
		"prompt match":     `{"events":["incoming_mail"],"accounts":["a"],"when":{"field":"prompt","value":"is it urgent?"},"actions":[{"draft_on_match":{"body":"x"}}]}`,
		"send action":      `{"events":["incoming_mail"],"accounts":["a"],"actions":[{"send":{"to":"bob@example.com"}}]}`,
		"unknown event":    `{"events":["outgoing_mail"],"accounts":["a"],"actions":[{"draft_on_match":{"body":"x"}}]}`,
		"no accounts":      `{"events":["incoming_mail"],"accounts":[],"actions":[{"draft_on_match":{"body":"x"}}]}`,
		"two kinds in one": `{"events":["incoming_mail"],"accounts":["a"],"actions":[{"draft_on_match":{"body":"x"},"group_notifications":{"window_seconds":600,"group_by":"account"}}]}`,
		"duplicate kind":   `{"events":["incoming_mail"],"accounts":["a"],"actions":[{"draft_on_match":{"body":"x"}},{"draft_on_match":{"body":"y"}}]}`,
		"too many calls":   `{"events":["incoming_mail"],"accounts":["a"],"actions":[{"background_turn":{"account_id":"m","prompt":"p","max_calls":4}}]}`,
		"too many tokens":  `{"events":["incoming_mail"],"accounts":["a"],"actions":[{"background_turn":{"account_id":"m","prompt":"p","max_tokens":30000}}]}`,
		"daily runs":       `{"events":["incoming_mail"],"accounts":["a"],"actions":[{"draft_on_match":{"body":"x"}}],"limits":{"daily_runs":50}}`,
		"wildcard sender":  `{"events":["incoming_mail"],"accounts":["a"],"when":{"field":"sender_address","value":"*@example.com"},"actions":[{"draft_on_match":{"body":"x"}}]}`,
		"mixed node":       `{"events":["incoming_mail"],"accounts":["a"],"when":{"field":"account","value":"a","all":[{"field":"account","value":"a"}]},"actions":[{"draft_on_match":{"body":"x"}}]}`,
		"bad tz":           `{"events":["incoming_mail"],"accounts":["a"],"when":{"field":"active_hours","hours":{"time_zone":"Mars/Base","start":"09:00","end":"17:00"}},"actions":[{"draft_on_match":{"body":"x"}}]}`,
		"one-shot forever": `{"events":["incoming_mail"],"accounts":["a"],"actions":[{"draft_on_match":{"body":"x"}}],"one_shot":true}`,
		"short window":     `{"events":["incoming_mail"],"accounts":["a"],"actions":[{"group_notifications":{"window_seconds":5,"group_by":"account"}}]}`,
	}
	for name, in := range cases {
		if _, err := DecodeSpec([]byte(in)); err == nil {
			t.Errorf("%s: accepted", name)
		} else if ve := (*ValidationError)(nil); !errors.As(err, &ve) {
			t.Errorf("%s: %v is not a ValidationError", name, err)
		}
	}
	ok := `{"events":["incoming_mail","incoming_message"],"accounts":["a","b"],
		"when":{"all":[{"any":[{"field":"sender_address","value":"Alice@Example.com"},{"field":"sender_provider_id","value":"+16135550101"}]},
		{"field":"active_hours","hours":{"time_zone":"America/Toronto","start":"22:00","end":"07:00","days":[1,2,3,4,5]}}]},
		"actions":[{"background_turn":{"account_id":"m","prompt":"Summarize it."}},{"group_notifications":{"window_seconds":900,"group_by":"account"}}],
		"limits":{"daily_runs":5,"cooldown_seconds":60}}`
	s, err := DecodeSpec([]byte(ok))
	if err != nil {
		t.Fatal(err)
	}
	if s.Actions[0].Kind() != ActionBackgroundTurn || s.Actions[0].Turn.MaxCalls != 3 || s.Actions[0].Turn.MaxTokens != 20000 {
		t.Fatalf("defaults not applied: %+v", s.Actions[0].Turn)
	}
	if s.When.All[0].Any[0].Value != "alice@example.com" {
		t.Fatal("sender address not normalized")
	}
}

func TestDeepConditionTreeRejected(t *testing.T) {
	c := Condition{Field: FieldAccount, Value: "a"}
	for range 5 {
		c = Condition{All: []Condition{c}}
	}
	s := mailSpec(draftAction())
	s.When = &c
	s.Normalize()
	if s.Validate() == nil {
		t.Fatal("deep tree accepted")
	}
}

func TestApprovalHashCoversEveryAuthorityField(t *testing.T) {
	exp := t0.Add(48 * time.Hour)
	base := func() Spec {
		s := mailSpec(draftAction(), turnAction())
		s.ExpiresAt = &exp
		s.Normalize()
		return s
	}
	h0 := ApprovalHash(profile, 1, base())
	if h0 != ApprovalHash(profile, 1, base()) {
		t.Fatal("hash is not deterministic")
	}
	later := exp.Add(time.Hour)
	mut := map[string]func(*Spec){
		"account":    func(s *Spec) { s.Accounts = append(s.Accounts, chatAcct) },
		"event":      func(s *Spec) { s.Events = append(s.Events, EventIncomingMessage) },
		"condition":  func(s *Spec) { s.When.Value = "bob@example.com" },
		"draft body": func(s *Spec) { s.Actions[1].Draft.Body = "Other text" },
		"ai account": func(s *Spec) { s.Actions[0].Turn.AccountID = "acct-muxai-2" },
		"ai budget":  func(s *Spec) { s.Actions[0].Turn.MaxTokens = 10000 },
		"ai calls":   func(s *Spec) { s.Actions[0].Turn.MaxCalls = 1 },
		"prompt":     func(s *Spec) { s.Actions[0].Turn.Prompt = "Draft a reply." },
		"daily runs": func(s *Spec) { s.Limits.DailyRuns = 3 },
		"cooldown":   func(s *Spec) { s.Limits.CooldownSeconds = 60 },
		"expiry":     func(s *Spec) { s.ExpiresAt = &later },
		"one-shot":   func(s *Spec) { s.OneShot = true },
	}
	for name, m := range mut {
		s := base()
		m(&s)
		s.Normalize()
		if ApprovalHash(profile, 1, s) == h0 {
			t.Errorf("%s does not change the hash", name)
		}
	}
	if ApprovalHash("p2", 1, base()) == h0 || ApprovalHash(profile, 2, base()) == h0 {
		t.Error("profile or revision does not change the hash")
	}
}

func TestConditionMatching(t *testing.T) {
	ev := Event{Type: EventIncomingMessage, AccountID: chatAcct, Network: "signal", ConversationID: "conv-7",
		SenderProviderID: bobPhone, Time: time.Date(2026, 12, 2, 4, 30, 0, 0, time.UTC)} // Tue 23:30 Toronto
	spec := Spec{Events: []EventType{EventIncomingMessage}, Accounts: []string{chatAcct},
		When: &Condition{All: []Condition{
			{Any: []Condition{{Field: FieldSenderAddress, Value: alice}, {Field: FieldSenderProviderID, Value: bobPhone}}},
			{Field: FieldActiveHours, Hours: &ActiveHours{TimeZone: "America/Toronto", Start: "22:00", End: "07:00", Days: []int{2}}},
		}}, Actions: []Action{draftAction()}}
	spec.Normalize()
	if err := spec.Validate(); err != nil {
		t.Fatal(err)
	}
	if !spec.Matches(ev) {
		t.Fatal("should match")
	}
	early := ev
	early.Time = time.Date(2026, 12, 2, 10, 30, 0, 0, time.UTC) // Wed 05:30 Toronto, window began Tuesday
	if !spec.Matches(early) {
		t.Fatal("wrapped window should belong to the starting day")
	}
	noon := ev
	noon.Time = time.Date(2026, 12, 2, 17, 0, 0, 0, time.UTC)
	if spec.Matches(noon) {
		t.Fatal("outside active hours")
	}
	other := ev
	other.SenderProviderID = "+16135550102"
	if spec.Matches(other) {
		t.Fatal("other sender matched")
	}
	wrongAcct := ev
	wrongAcct.AccountID = mailAcct
	if spec.Matches(wrongAcct) {
		t.Fatal("other account matched")
	}
	self := ev
	self.Network = "muxai"
	if spec.Matches(self) {
		t.Fatal("the mux assistant's own output must not trigger a rule")
	}
}

func TestRevisionEditRequiresApproval(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	r := f.addRule(mailSpec(draftAction()))
	if r.Revision != 1 || r.State != StateEnabled || !r.Approved() {
		t.Fatalf("saved %+v", r)
	}
	same := mailSpec(draftAction())
	if got, err := f.svc.Edit(ctx, r.ID, same); err != nil || got.Revision != 1 {
		t.Fatalf("no-op edit made a revision: %+v %v", got, err)
	}
	edited := mailSpec(draftAction())
	edited.When.Value = "bob@example.com"
	e, err := f.svc.Edit(ctx, r.ID, edited)
	if err != nil {
		t.Fatal(err)
	}
	if e.Revision != 2 || e.State != StateAwaitingApproval || e.Approved() {
		t.Fatalf("edit not inactive: %+v", e)
	}
	bob := mailEvent()
	bob.SenderAddress = "bob@example.com"
	if out := f.eval(bob); len(out) != 0 || len(f.drafts.reqs) != 0 {
		t.Fatalf("unapproved revision ran: %+v", out)
	}
	if err := f.svc.Resume(ctx, r.ID); err == nil {
		t.Fatal("resume bypassed approval")
	}
	rv := f.svc.ReviewRule(f.rule(r.ID))
	if _, err := f.svc.Approve(ctx, r.ID, 2, ApprovalHash(profile, 2, mailSpec(draftAction()))); !errors.Is(err, ErrConflict) {
		t.Fatalf("approval of a different hash: %v", err)
	}
	if _, err := f.svc.Approve(ctx, r.ID, 1, rv.Hash); !errors.Is(err, ErrConflict) {
		t.Fatalf("approval of a stale revision: %v", err)
	}
	if _, err := f.svc.Approve(ctx, r.ID, 2, rv.Hash); err != nil {
		t.Fatal(err)
	}
	bob2 := mailEvent()
	bob2.SenderAddress = "bob@example.com"
	if out := f.eval(bob2); len(out) != 1 || out[0].Status != StatusDone || out[0].Revision != 2 {
		t.Fatalf("approved revision did not run: %+v", out)
	}
	if !strings.Contains(rv.Summary, "Rule revision 2") {
		t.Fatalf("summary %q", rv.Summary)
	}
}

func TestTamperedRuleDoesNotRun(t *testing.T) {
	f := newFixture(t)
	r := f.addRule(mailSpec(draftAction()))
	// A spec changed underneath the approval (a bug or a tampered row) no longer matches the hash.
	if _, err := f.db.Exec(`UPDATE most_muxai_rule SET spec = replace(spec, ?, ?) WHERE id = ?`,
		alice, "bob@example.com", r.ID); err != nil {
		t.Fatal(err)
	}
	ev := mailEvent()
	ev.SenderAddress = "bob@example.com"
	if out := f.eval(ev); len(out) != 0 {
		t.Fatalf("tampered rule ran: %+v", out)
	}
	views, _ := f.svc.List(context.Background(), profile)
	if views[0].Display != "needs_approval" {
		t.Fatalf("display %q", views[0].Display)
	}
}

func TestOlderPolicyNeedsApprovalAgain(t *testing.T) {
	f := newFixture(t)
	r := f.addRule(mailSpec(draftAction()))
	if _, err := f.db.Exec(`UPDATE most_muxai_rule SET policy_version = 0 WHERE id = ?`, r.ID); err != nil {
		t.Fatal(err)
	}
	if out := f.eval(mailEvent()); len(out) != 0 {
		t.Fatalf("rule under an older policy ran: %+v", out)
	}
	if _, err := f.svc.Approve(context.Background(), r.ID, 1, f.svc.ReviewRule(f.rule(r.ID)).Hash); err != nil {
		t.Fatal(err)
	}
	if out := f.eval(mailEvent()); len(out) != 1 || out[0].Status != StatusDone {
		t.Fatalf("re-approved rule: %+v", out)
	}
}
