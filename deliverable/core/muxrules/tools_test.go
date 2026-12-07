package muxrules

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"most/core/muxai"
	"most/core/toolbroker"
)

const proposeArgsJSON = `{"profile_id":"p1","events":["incoming_mail"],"accounts":["acct-mail-1"],
	"when":{"field":"sender_address","value":"alice@example.com"},
	"actions":[{"draft_on_match":{"body":"Thanks, I will get back to you soon."}}]}`

func brokerFor(t *testing.T, f *fixture) *toolbroker.Broker {
	b := toolbroker.New(toolbroker.Options{Now: f.clk.now})
	if err := RegisterTools(b, f.svc); err != nil {
		t.Fatal(err)
	}
	return b
}

func openTurn(t *testing.T, b *toolbroker.Broker, src toolbroker.Source, prompt string, accounts ...string) toolbroker.Principal {
	g := toolbroker.Grant{Profiles: []string{profile}, Scopes: []toolbroker.Scope{muxai.ScopeRuleCreate}}
	if len(accounts) == 0 {
		g.AllAccounts = true
	}
	g.Accounts = accounts
	p, err := b.Open(toolbroker.Session{Source: src, ID: "turn-7", Grant: g})
	if err != nil {
		t.Fatal(err)
	}
	if src == toolbroker.SourceMuxAI {
		if err := b.SetIntent(p, muxai.DeriveIntent(prompt).BrokerScopes()); err != nil {
			t.Fatal(err)
		}
	}
	return p
}

func TestProposeRuleThroughBroker(t *testing.T) {
	f := newFixture(t)
	b := brokerFor(t, f)
	ctx := context.Background()
	p := openTurn(t, b, toolbroker.SourceMuxAI, "Whenever Alice emails me, draft a reply saying I will get back to her")

	res := b.Propose(ctx, p, ToolProposeRule, json.RawMessage(proposeArgsJSON))
	if res.Error != nil || res.Proposal == nil {
		t.Fatalf("no proposal: %+v", res.Error)
	}
	if rules, _ := f.svc.List(ctx, profile); len(rules) != 0 {
		t.Fatal("saved before approval")
	}
	prop, _ := b.Proposal(res.Proposal.ID)
	if !strings.HasPrefix(prop.Review.Summary, "New rule: on new mail in 1 account(s)") {
		t.Fatalf("summary %q", prop.Review.Summary)
	}
	var detail reviewDetail
	if err := json.Unmarshal(prop.Review.Detail, &detail); err != nil || detail.Revision != 1 || detail.ApprovalHash == "" ||
		detail.Spec.Limits.DailyRuns != DefaultDailyRuns {
		t.Fatalf("detail %+v %v", detail, err)
	}
	ref, err := b.Approve(res.Proposal.ID)
	if err != nil {
		t.Fatal(err)
	}
	out := b.Invoke(ctx, p, ToolProposeRule, json.RawMessage(proposeArgsJSON), ref)
	if out.Error != nil {
		t.Fatalf("execute: %+v", out.Error)
	}
	rules, _ := f.svc.List(ctx, profile)
	if len(rules) != 1 || rules[0].State != StateEnabled || rules[0].CreatingTurn != "turn-7" ||
		rules[0].ApprovalHash != detail.ApprovalHash || !rules[0].Approved() {
		t.Fatalf("rules %+v", rules)
	}
	if o := f.eval(mailEvent()); len(o) != 1 || o[0].Status != StatusDone {
		t.Fatalf("approved rule did not run: %+v", o)
	}

	// A new revision through the tool is saved at revision 2 once approved.
	rev := strings.Replace(proposeArgsJSON, `"profile_id":"p1",`, `"profile_id":"p1","rule_id":"`+rules[0].ID+`","limits":{"daily_runs":5},`, 1)
	res = b.Propose(ctx, p, ToolProposeRule, json.RawMessage(rev))
	if res.Error != nil {
		t.Fatal(res.Error)
	}
	ref, _ = b.Approve(res.Proposal.ID)
	if out := b.Invoke(ctx, p, ToolProposeRule, json.RawMessage(rev), ref); out.Error != nil {
		t.Fatal(out.Error)
	}
	if r := f.rule(rules[0].ID); r.Revision != 2 || r.State != StateEnabled || r.Spec.Limits.DailyRuns != 5 || !r.Approved() {
		t.Fatalf("revision %+v", r)
	}
}

func TestProposeRuleRefusals(t *testing.T) {
	f := newFixture(t)
	b := brokerFor(t, f)
	ctx := context.Background()

	// A read-only prompt has no rule intent; no proposal is created.
	ro := openTurn(t, b, toolbroker.SourceMuxAI, "Summarize my email from Alice")
	if res := b.Propose(ctx, ro, ToolProposeRule, json.RawMessage(proposeArgsJSON)); res.Error == nil ||
		res.Error.Class != toolbroker.ErrApprovalRequired {
		t.Fatalf("read-only prompt: %+v", res)
	}

	// Background turns never see the tool.
	bg := openTurn(t, b, toolbroker.SourceMuxAIBackground, "")
	if ds, _ := b.List(ctx, bg); len(ds) != 0 {
		t.Fatalf("background turn sees %+v", ds)
	}
	if res := b.Propose(ctx, bg, ToolProposeRule, json.RawMessage(proposeArgsJSON)); res.Error == nil ||
		res.Error.Class != toolbroker.ErrNotFound {
		t.Fatalf("background: %+v", res)
	}

	ok := openTurn(t, b, toolbroker.SourceMuxAI, "From now on draft a reply when Alice emails me")
	bad := map[string]string{
		"unknown field": strings.Replace(proposeArgsJSON, `"events"`, `"script":"send()","events"`, 1),
		"body match":    strings.Replace(proposeArgsJSON, `"field":"sender_address"`, `"field":"body"`, 1),
		"unknown acct":  strings.Replace(proposeArgsJSON, `acct-mail-1`, `acct-unknown`, 1),
		"no profile":    strings.Replace(proposeArgsJSON, `"profile_id":"p1",`, ``, 1),
		"other profile": strings.Replace(proposeArgsJSON, `"p1"`, `"p2"`, 1),
	}
	for name, args := range bad {
		res := b.Propose(ctx, ok, ToolProposeRule, json.RawMessage(args))
		if res.Error == nil {
			t.Errorf("%s: accepted", name)
		}
	}

	// An account outside the session grant is refused.
	narrow := openTurn(t, b, toolbroker.SourceMuxAI, "Whenever Alice emails me, draft a reply", chatAcct)
	if res := b.Propose(ctx, narrow, ToolProposeRule, json.RawMessage(proposeArgsJSON)); res.Error == nil ||
		res.Error.Class != toolbroker.ErrInvalidArgument {
		t.Fatalf("outside grant: %+v", res)
	}
}

func TestProposalStaleWhenRuleChanged(t *testing.T) {
	f := newFixture(t)
	b := brokerFor(t, f)
	ctx := context.Background()
	r := f.addRule(mailSpec(draftAction()))
	p := openTurn(t, b, toolbroker.SourceMuxAI, "From now on, group notifications from Alice instead")
	rev := strings.Replace(proposeArgsJSON, `"profile_id":"p1",`, `"profile_id":"p1","rule_id":"`+r.ID+`",`, 1)
	res := b.Propose(ctx, p, ToolProposeRule, json.RawMessage(rev))
	if res.Error != nil {
		t.Fatal(res.Error)
	}
	ref, _ := b.Approve(res.Proposal.ID)
	// The user edits the rule in the Rules list before the approved proposal executes.
	other := mailSpec(groupAction())
	if _, err := f.svc.Edit(ctx, r.ID, other); err != nil {
		t.Fatal(err)
	}
	out := b.Invoke(ctx, p, ToolProposeRule, json.RawMessage(rev), ref)
	if out.Error == nil || out.Error.Class != toolbroker.ErrStaleReview {
		t.Fatalf("stale proposal executed: %+v", out)
	}
	if got := f.rule(r.ID); got.Revision != 2 || got.State != StateAwaitingApproval {
		t.Fatalf("rule %+v", got)
	}
}
