package api

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"most/core/store"
	tb "most/core/toolbroker"
)

// bgChats adds one DM per network to the MCP fixture and returns their IDs by network.
func (f *mcpFixture) bgChats(t *testing.T, nets ...string) map[string]int64 {
	t.Helper()
	ctx := context.Background()
	out := map[string]int64{}
	for _, n := range nets {
		acct := n + ":me"
		if err := f.s.UpsertAccount(ctx, &store.Account{ID: acct, Kind: "chat", Network: n, State: "connected"}); err != nil {
			t.Fatal(err)
		}
		id, _, err := f.s.EnsureConversation(ctx, "!"+n+"-dm:mux.local", acct, "dm")
		if err != nil {
			t.Fatal(err)
		}
		out[n] = id
	}
	return out
}

func (f *mcpFixture) openBackground(t *testing.T, policy tb.Policy) tb.Principal {
	t.Helper()
	p, err := f.c.broker.Open(tb.Session{Source: tb.SourceMuxAIBackground, ID: "bg-" + t.Name(),
		Grant: tb.Grant{Profiles: []string{store.GlobalProfile}, AllAccounts: true,
			Scopes: []tb.Scope{tb.ScopeChats, tb.ScopeChatSend}, Policy: policy},
		Limits: tb.Limits{ReadsPerMinute: 1000, ReadBurst: 1000}})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func (f *mcpFixture) invokeSend(p tb.Principal, chat int64, body string) *tb.Result {
	raw, _ := json.Marshal(map[string]any{"profile_id": store.GlobalProfile, "route_ref": "chat:" + idStr(chat), "body": body})
	return f.c.broker.Invoke(context.Background(), p, "mux.send_message", raw, "")
}

func TestBackgroundPolicyAllowsSendWhateverTheInteractiveSetting(t *testing.T) {
	f := newMCPFixture(t)
	if err := f.c.setAssistantApprovalPolicy(tb.Policy{tb.GroupSend: tb.DecisionNever, tb.GroupDelete: tb.DecisionAllow}); err != nil {
		t.Fatal(err)
	}
	bg := f.c.BackgroundApprovalPolicy()
	if bg.Decide(tb.GroupSend) != tb.DecisionAllow || bg.Decide(tb.GroupDelete) != tb.DecisionAsk {
		t.Fatalf("background policy = %v", bg)
	}
	if f.c.AssistantApprovalPolicy().Decide(tb.GroupSend) != tb.DecisionNever {
		t.Fatal("the background policy changed the interactive setting")
	}
}

func TestBackgroundSendsRunOnlyToAllowedNetworks(t *testing.T) {
	f := newMCPFixture(t)
	sent := f.fakeSend()
	chats := f.bgChats(t, "whatsapp", "messenger", "gmessages", "discord", "instagram")
	p := f.openBackground(t, f.c.BackgroundApprovalPolicy())
	for _, chat := range []int64{f.signal, f.group, chats["whatsapp"], chats["messenger"], chats["gmessages"]} {
		before := sent.calls
		if r := f.invokeSend(p, chat, "on my way"); r.Error != nil || r.Proposal != nil || sent.calls != before+1 {
			t.Fatalf("background send to chat %d = %+v", chat, r)
		}
	}
	for _, n := range []string{"discord", "instagram"} {
		before := sent.calls
		r := f.invokeSend(p, chats[n], "on my way")
		if r.Error == nil || r.Error.Class != tb.ErrApprovalRequired || r.Proposal != nil || sent.calls != before {
			t.Fatalf("background send on %s = %+v", n, r)
		}
	}
}

func TestInteractiveMetaSendKeepsTheTapUnderAllow(t *testing.T) {
	f := newMCPFixture(t)
	sent := f.fakeSend()
	chats := f.bgChats(t, "whatsapp")
	p := f.open(t, tb.Grant{Profiles: []string{store.GlobalProfile}, AllAccounts: true,
		Scopes: []tb.Scope{tb.ScopeChats, tb.ScopeChatSend}, Policy: tb.Policy{tb.GroupSend: tb.DecisionAllow}})
	r := f.call(t, p, "mux.send_message", map[string]any{"profile_id": store.GlobalProfile, "route_ref": "chat:" + idStr(chats["whatsapp"]), "body": "hi"})
	if r.Proposal == nil || sent.calls != 0 {
		t.Fatalf("interactive WhatsApp send under Allow = %+v", r)
	}
}

func TestBackgroundSendSkipsIncognitoChats(t *testing.T) {
	f := newMCPFixture(t)
	sent := f.fakeSend()
	if err := f.c.setChatIncognito(f.signal, store.GlobalProfile, true); err != nil {
		t.Skipf("Incognito needs more fixture state: %v", err)
	}
	p := f.openBackground(t, f.c.BackgroundApprovalPolicy())
	r := f.invokeSend(p, f.signal, "hi")
	if r.Error == nil || r.Error.Class != tb.ErrApprovalRequired || sent.calls != 0 {
		t.Fatalf("background send in Incognito = %+v", r)
	}
}

func TestBackgroundSendsAreRateLimited(t *testing.T) {
	f := newMCPFixture(t)
	sent := f.fakeSend()
	now := time.Unix(1_800_000_000, 0)
	f.c.cfg.Now = func() time.Time { return now }
	p := f.openBackground(t, f.c.BackgroundApprovalPolicy())
	r := f.invokeSend(p, f.signal, "first")
	var data struct {
		Network   string `json:"network"`
		MessageID string `json:"message_id"`
		ChatID    string `json:"chat_id"`
	}
	if r.Error != nil || json.Unmarshal(r.Data, &data) != nil || data.Network != "signal" || data.MessageID == "" || data.ChatID != idStr(f.signal) {
		t.Fatalf("first send = %+v %s", r, r.Data)
	}
	r = f.invokeSend(p, f.signal, "too soon")
	if r.Error == nil || r.Error.Class != tb.ErrRateLimited || !strings.Contains(r.Error.Message, "next allowed at 2027-01-15T08:10:00Z") || sent.calls != 1 {
		t.Fatalf("second send in 10 minutes = %+v calls=%d", r, sent.calls)
	}
	// Another chat still has room, and ten minutes free this one.
	if r := f.invokeSend(p, f.group, "other chat"); r.Error != nil {
		t.Fatalf("other chat = %+v", r)
	}
	now = now.Add(10 * time.Minute)
	if r := f.invokeSend(p, f.signal, "later"); r.Error != nil {
		t.Fatalf("after 10 minutes = %+v", r)
	}
	// Interactive sends without a tap are not counted or limited here.
	ip := f.open(t, tb.Grant{Profiles: []string{store.GlobalProfile}, AllAccounts: true,
		Scopes: []tb.Scope{tb.ScopeChats, tb.ScopeChatSend}, Policy: tb.Policy{tb.GroupSend: tb.DecisionAllow}})
	for i := range 3 {
		if r := f.call(t, ip, "mux.send_message", map[string]any{"profile_id": store.GlobalProfile, "route_ref": "chat:" + idStr(f.signal), "body": "hand " + itoa(i)}); r.Error != nil || r.Proposal != nil {
			t.Fatalf("interactive send %d = %+v", i, r)
		}
	}
}

func memLimits() (func() (string, error), func(string) error) {
	var saved string
	return func() (string, error) { return saved, nil }, func(raw string) error { saved = raw; return nil }
}

func TestAutoSendLimiterDailyAndMetaPacing(t *testing.T) {
	load, save := memLimits()
	var l autoSendLimiter
	now := time.Unix(1_800_000_000, 0)
	for i := range autoSendPerDay {
		if why := l.take(now.Add(time.Duration(i)*time.Hour), []string{itoa(i)}, []string{"signal"}, load, save); why != "" {
			t.Fatalf("send %d: %s", i, why)
		}
	}
	if why := l.take(now.Add(20*time.Hour), []string{"new"}, []string{"signal"}, load, save); !strings.Contains(why, "daily limit") {
		t.Fatalf("daily cap = %q", why)
	}
	if why := l.take(now.Add(24*time.Hour+time.Second), []string{"new"}, []string{"signal"}, load, save); why != "" {
		t.Fatalf("after the oldest send left the day: %q", why)
	}

	load, save = memLimits()
	var m autoSendLimiter
	if m.take(now, []string{"a"}, []string{"whatsapp"}, load, save) != "" {
		t.Fatal("first WhatsApp send refused")
	}
	if why := m.take(now.Add(90*time.Second), []string{"b"}, []string{"whatsapp"}, load, save); !strings.Contains(why, "2 minutes apart") {
		t.Fatalf("Meta pacing = %q", why)
	}
	if m.take(now.Add(90*time.Second), []string{"c"}, []string{"telegram"}, load, save) != "" {
		t.Fatal("Meta pacing held up Telegram")
	}
	at := now
	for i := 1; i < autoSendMetaPerDay; i++ {
		at = at.Add(3 * time.Minute)
		if why := m.take(at, []string{"w" + itoa(i)}, []string{"whatsapp"}, load, save); why != "" {
			t.Fatalf("WhatsApp send %d: %s", i, why)
		}
	}
	if why := m.take(at.Add(3*time.Minute), []string{"w-last"}, []string{"whatsapp"}, load, save); !strings.Contains(why, "daily limit of 10 background sends on Whatsapp") {
		t.Fatalf("WhatsApp daily cap = %q", why)
	}
	if m.take(at.Add(3*time.Minute), []string{"m"}, []string{"messenger"}, load, save) != "" {
		t.Fatal("the WhatsApp cap held up Messenger")
	}

	load, save = memLimits()
	chats := make([]string, autoSendPerDay+1)
	for i := range chats {
		chats[i] = "x" + itoa(i)
	}
	var g autoSendLimiter
	if g.take(now, chats, nil, load, save) == "" {
		t.Fatal("a send to more chats than the daily cap ran")
	}
	if g.take(now, chats[:autoSendPerDay], nil, load, save) != "" {
		t.Fatal("a refused send was counted")
	}
}

func TestAutoSendLimitsFailClosedOnStoreErrors(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	var l autoSendLimiter
	bad := func() (string, error) { return "", errors.New("disk") }
	if l.take(now, []string{"a"}, nil, bad, func(string) error { return nil }) == "" {
		t.Fatal("ran without reading the limits")
	}
	load, _ := memLimits()
	if l.take(now, []string{"a"}, nil, load, func(string) error { return errors.New("disk") }) == "" {
		t.Fatal("ran without saving the limits")
	}
}

// The limits survive a Core restart: a new Core on the same Store still refuses the second send.
func TestBackgroundSendLimitsSurviveARestart(t *testing.T) {
	f := newMCPFixture(t)
	sent := f.fakeSend()
	now := time.Unix(1_800_000_000, 0)
	f.c.cfg.Now = func() time.Time { return now }
	p := f.openBackground(t, f.c.BackgroundApprovalPolicy())
	if r := f.invokeSend(p, f.signal, "first"); r.Error != nil {
		t.Fatalf("first send = %+v", r)
	}
	// Restart: a fresh Core and broker over the same database.
	f.c = &Core{Store: f.s, reads: f.s, ctx: context.Background()}
	f.c.cfg.Now = func() time.Time { return now.Add(5 * time.Minute) }
	f.c.broker = f.c.newBroker()
	sent = f.fakeSend()
	p = f.openBackground(t, f.c.BackgroundApprovalPolicy())
	if r := f.invokeSend(p, f.signal, "after restart"); r.Error == nil || r.Error.Class != tb.ErrRateLimited || sent.calls != 0 {
		t.Fatalf("send after restart = %+v calls=%d", r, sent.calls)
	}
}
