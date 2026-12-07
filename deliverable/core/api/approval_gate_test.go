package api

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"most/core/store"
	tb "most/core/toolbroker"
)

func (f *mcpFixture) openAssistant(t *testing.T) tb.Principal {
	t.Helper()
	p, err := f.c.broker.Open(tb.Session{Source: tb.SourceMuxAI, ID: "turn-" + t.Name(),
		Grant: tb.Grant{Profiles: []string{store.GlobalProfile}, AllAccounts: true,
			Scopes: []tb.Scope{tb.ScopeChats, tb.ScopeChatSend}, Policy: f.c.AssistantApprovalPolicy()},
		Limits: tb.Limits{ReadsPerMinute: 1000, ReadBurst: 1000}})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.c.broker.SetIntent(p, []tb.Scope{tb.ScopeChatSend}); err != nil {
		t.Fatal(err)
	}
	return p
}

func (f *mcpFixture) proposeSend(p tb.Principal, chat int64) *tb.Result {
	raw, _ := json.Marshal(map[string]any{"profile_id": store.GlobalProfile, "route_ref": "chat:" + idStr(chat), "body": "hi"})
	return f.c.broker.Propose(context.Background(), p, "mux.send_message", raw)
}

func allowAll(t *testing.T, c *Core) {
	t.Helper()
	pol := tb.Policy{}
	for _, g := range tb.Groups {
		pol[g] = tb.DecisionAllow
	}
	if err := c.setAssistantApprovalPolicy(pol); err != nil {
		t.Fatal(err)
	}
}

func TestInteractiveApprovalPolicyCoversNetworksAndIncognito(t *testing.T) {
	f := newMCPFixture(t)
	sent := f.fakeSend()
	allowAll(t, f.c)
	chats := f.bgChats(t, "whatsapp", "discord")
	if err := f.c.setChatIncognito(chats["whatsapp"], store.GlobalProfile, true); err != nil {
		t.Fatal(err)
	}

	p := f.openAssistant(t)
	for i, chat := range []int64{chats["whatsapp"], chats["discord"], f.signal} {
		if r := f.proposeSend(p, chat); r.Proposal != nil || r.Error != nil || sent.calls != i+1 {
			t.Fatalf("chat %d under Allow = %+v", chat, r)
		}
	}
	for _, d := range []tb.Decision{tb.DecisionAsk, tb.DecisionNever} {
		if err := f.c.broker.SetPolicy(p, tb.Policy{tb.GroupSend: d}); err != nil {
			t.Fatal(err)
		}
		r := f.proposeSend(p, chats["whatsapp"])
		if sent.calls != 3 {
			t.Fatalf("sent under %s: %+v", d, r)
		}
		if d == tb.DecisionAsk && (r.Proposal == nil || r.Proposal.Group != tb.GroupSend) {
			t.Fatalf("under Ask = %+v", r)
		}
		if d == tb.DecisionNever && (r.Error == nil || r.Error.Class != tb.ErrNotFound || r.Proposal != nil) {
			t.Fatalf("under Never = %+v", r)
		}
	}

	mcp := f.open(t, tb.Grant{Profiles: []string{store.GlobalProfile}, AllAccounts: true,
		Scopes: []tb.Scope{tb.ScopeChats, tb.ScopeChatSend}, Policy: tb.Policy{tb.GroupSend: tb.DecisionAllow}})
	if r := f.proposeSend(mcp, chats["whatsapp"]); r.Proposal == nil || sent.calls != 3 ||
		!strings.Contains(r.Proposal.Reason, "can ban accounts") {
		t.Fatalf("MCP WhatsApp under Allow = %+v", r)
	}
	if err := f.c.setChatIncognito(f.signal, store.GlobalProfile, true); err != nil {
		t.Fatal(err)
	}
	if r := f.proposeSend(mcp, f.signal); r.Proposal == nil || sent.calls != 3 ||
		!strings.Contains(r.Proposal.Reason, "Incognito") {
		t.Fatalf("MCP Incognito under Allow = %+v", r)
	}
}

// One unknown entry in the stored policy keeps the user's other choices.
func TestStoredPolicyKeepsValidChoicesPastAnUnknownGroup(t *testing.T) {
	f := newMCPFixture(t)
	if err := f.s.SetMeta(context.Background(), assistantPolicyKey, `{"send":"allow","organize":"allow","edit":"allow","delete":"sometimes"}`); err != nil {
		t.Fatal(err)
	}
	pol := f.c.AssistantApprovalPolicy()
	if pol.Decide(tb.GroupSend) != tb.DecisionAllow || pol.Decide(tb.GroupOrganize) != tb.DecisionAllow ||
		pol.Decide(tb.GroupDelete) != tb.DecisionAsk || len(pol) != 2 {
		t.Fatalf("policy = %v", pol)
	}
}
