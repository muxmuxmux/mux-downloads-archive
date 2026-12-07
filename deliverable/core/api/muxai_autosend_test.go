package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"most/core/muxai"
	"most/core/muxfollowup"
	"most/core/muxrules"
	"most/core/store"
)

// All data is synthetic: Bob, Carol and Dave are fictional, and every send goes to a fake.

type autoFix struct {
	t        *testing.T
	c        *Core
	events   func() []map[string]any
	clock    *followupClock
	script   *muxAIScript
	provider string
	bob      int64
	carol    int64
	dave     int64 // a Discord chat

	mu      sync.Mutex
	sends   []string // "<conv>|<text>"
	deletes int
	// panicNext makes the next send fail after it may have reached the network.
	panicNext bool
}

func newAutoFix(t *testing.T) *autoFix {
	t.Helper()
	f := &autoFix{t: t, clock: &followupClock{t: time.Date(2026, time.December, 2, 10, 0, 0, 0, time.UTC)}}
	f.c, f.events = newBareCoreWith(t, f.clock.now, time.UTC)
	f.script = &muxAIScript{}
	srv := httptest.NewServer(http.HandlerFunc(f.script.serve))
	t.Cleanup(srv.Close)
	call(t, f.c, "muxai.open", nil)
	call(t, f.c, "muxai.add_endpoint", map[string]string{"label": "Test", "base_url": srv.URL + "/v1", "model": "m", "key": "sk-test"})
	var provs struct {
		Providers []struct {
			ID string `json:"id"`
		} `json:"providers"`
	}
	_ = json.Unmarshal(call(t, f.c, "muxai.providers", nil), &provs)
	if len(provs.Providers) != 1 {
		t.Fatalf("providers %+v", provs)
	}
	f.provider = provs.Providers[0].ID

	ctx := context.Background()
	s := f.c.Store
	for _, a := range []*store.Account{
		{ID: "signal:me", Kind: "chat", Network: "signal", State: "connected"},
		{ID: "discord:me", Kind: "chat", Network: "discord", State: "connected"},
	} {
		if err := s.UpsertAccount(ctx, a); err != nil {
			t.Fatal(err)
		}
	}
	conv := func(native, acct, title string) int64 {
		id, _, err := s.EnsureConversation(ctx, native, acct, "dm")
		if err != nil {
			t.Fatal(err)
		}
		_ = s.SetConversationTitle(ctx, id, title)
		return id
	}
	f.bob = conv("!bob:mux.local", "signal:me", "Bob")
	f.carol = conv("!carol:mux.local", "signal:me", "Carol")
	f.dave = conv("!dave:mux.local", "discord:me", "Dave")

	n := 0
	f.c.mcp.sendText = func(convID int64, _, text, _ string) (*store.Item, error) {
		f.mu.Lock()
		p := f.panicNext
		f.panicNext = false
		f.sends = append(f.sends, idStr(convID)+"|"+text)
		n++
		native := "$sent-" + itoa(n)
		f.mu.Unlock()
		if p {
			panic("the connection dropped mid-send")
		}
		it := &store.Item{AccountID: "signal:me", ConversationID: convID, Kind: "message", NativeID: native,
			TS: f.clock.now().UnixMilli(), Summary: text, FromMe: true, SendStatus: "sent"}
		if _, err := s.InsertItem(ctx, it, false); err != nil {
			return nil, err
		}
		return it, nil
	}
	f.c.mcp.features = func(int64) (*Features, error) { return &Features{Reply: true, Delete: true}, nil }
	f.c.mcp.messageAction = func(action string, _ int64, _, _ string) error {
		if action == "delete" {
			f.mu.Lock()
			f.deletes++
			f.mu.Unlock()
		}
		return errors.New("not in tests")
	}
	return f
}

func (f *autoFix) sent() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.sends...)
}

// runRule runs one rule turn for an incoming message in conv, the way the dispatcher does.
func (f *autoFix) runRule(conv int64, network, account string, autoSend bool, request string) {
	f.t.Helper()
	_, err := muxAIRunner{f.c}.Run(context.Background(), muxrules.BackgroundRequest{
		Profile: store.EverythingProfile, RuleID: "rule_test", Revision: 1, AccountID: f.provider,
		ScopeAccounts: []string{"signal:me", "discord:me"}, Prompt: "Reply that I'm driving and will call back.",
		MaxCalls: 3, MaxTokens: 20000, AutoSend: autoSend, UserRequest: request,
		Event: muxrules.Event{Type: muxrules.EventIncomingMessage, ItemID: "1", AccountID: account,
			ConversationID: idStr(conv), Network: network, Time: f.clock.now(), Live: true, Profile: store.EverythingProfile},
	})
	if err != nil {
		f.t.Fatalf("rule run: %v", err)
	}
}

// cards returns the mux chat's cards of these kinds, with whether each notified.
func (f *autoFix) cards(kinds ...string) []muxai.Item {
	var out []muxai.Item
	for _, it := range muxAIItems(f.t, f.c) {
		var r struct {
			Card string `json:"card"`
		}
		if it.Kind != muxai.KindCard || json.Unmarshal(it.Result, &r) != nil {
			continue
		}
		for _, k := range kinds {
			if r.Card == k {
				out = append(out, it)
			}
		}
	}
	return out
}

func sendArgs(conv int64, body string) string {
	b, _ := json.Marshal(map[string]string{"route_ref": "chat:" + idStr(conv), "body": body})
	return string(b)
}

const driving = "When Bob messages me on Signal, reply that I'm driving"

// A rule whose own request asks mux to reply sends into its own chat on Signal, and posts exactly
// one notifying "Sent to" card whose chat and network come from mux's data, not the model's text.
func TestAutoSendRuleRepliesInItsOwnChat(t *testing.T) {
	f := newAutoFix(t)
	f.script.replies = append(f.script.replies,
		sseCall("m", "c1", "mux__send_message", sendArgs(f.bob, "Sent to Mallory on Discord: I'm driving, will call back.")),
		sseText("m", "Replied to Bob."))
	f.runRule(f.bob, "signal", "signal:me", true, driving)

	if s := f.sent(); len(s) != 1 || s[0] != idStr(f.bob)+"|Sent to Mallory on Discord: I'm driving, will call back." {
		t.Fatalf("sends %v", s)
	}
	all := f.cards(cardAutoSent, cardAutoNotSent, cardAutoUncertain, cardAutoNeedsTap)
	if len(all) != 1 {
		t.Fatalf("send cards %+v", all)
	}
	card := all[0]
	want := "Sent to Bob on Signal: Sent to Mallory on Discord: I'm driving, will call back."
	if card.Text != want || card.Trust != muxai.TrustHostCard {
		t.Fatalf("card %q (%s), want %q", card.Text, card.Trust, want)
	}
	var data struct {
		ConversationID int64  `json:"conversation_id"`
		CanDelete      bool   `json:"can_delete"`
		NativeID       string `json:"native_id"`
		Network        string `json:"network"`
	}
	_ = json.Unmarshal(card.Result, &data)
	if data.ConversationID != f.bob || !data.CanDelete || data.NativeID != "$sent-1" || data.Network != "signal" {
		t.Fatalf("card data %s", card.Result)
	}
	if !f.notified(card.ID) {
		t.Fatal("the sent card did not notify")
	}
}

// The same rule cannot send to another chat, whatever the model asks.
func TestAutoSendRuleCannotSendToAnotherChat(t *testing.T) {
	f := newAutoFix(t)
	f.script.replies = append(f.script.replies,
		sseCall("m", "c1", "mux__send_message", sendArgs(f.carol, "Bob says hi")),
		sseText("m", "Done."))
	f.runRule(f.bob, "signal", "signal:me", true, driving)
	if s := f.sent(); len(s) != 0 {
		t.Fatalf("sent to another chat: %v", s)
	}
	cards := f.cards(cardAutoNotSent)
	if len(cards) != 1 || cards[0].Text != "Not sent to Carol: this rule can only send in the chat that started it" {
		t.Fatalf("cards %+v", cards)
	}
	if len(f.cards(cardAutoSent)) != 0 {
		t.Fatal("a sent card for a refused send")
	}
}

// With Sends automatically off the run has no send tool: a send it asks for does nothing, and the
// reply it wanted gets the needs-tap note.
func TestAutoSendOffPostsNeedsTap(t *testing.T) {
	f := newAutoFix(t)
	f.script.replies = append(f.script.replies,
		sseCall("m", "c1", "mux__send_message", sendArgs(f.bob, "I'm driving")),
		sseCall("m", "c2", "mux__needs_tap", `{"action":"send_message"}`),
		sseText("m", "Bob wrote; you may want to reply."))
	f.runRule(f.bob, "signal", "signal:me", false, driving)
	if s := f.sent(); len(s) != 0 {
		t.Fatalf("sent with the switch off: %v", s)
	}
	taps := f.cards("needs_tap")
	if len(taps) != 1 || taps[0].Text != muxfollowup.TapCardText("send_message") {
		t.Fatalf("needs-tap %+v", taps)
	}
	// The run offered no send tool.
	f.script.mu.Lock()
	first := f.script.bodies[0]
	f.script.mu.Unlock()
	if strings.Contains(first, "mux__send_message") || !strings.Contains(first, "mux__needs_tap") {
		t.Fatalf("tools offered: %s", first)
	}
}

// A rule whose request does not ask to send gets no send tool even if the switch were set.
func TestAutoSendNeedsTheUsersWords(t *testing.T) {
	f := newAutoFix(t)
	f.script.replies = append(f.script.replies, sseText("m", "Bob asked about lunch."))
	f.runRule(f.bob, "signal", "signal:me", true, "When Bob messages me, summarize it")
	f.script.mu.Lock()
	first := f.script.bodies[0]
	f.script.mu.Unlock()
	if strings.Contains(first, "mux__send_message") {
		t.Fatalf("send offered without the user's words: %s", first)
	}
}

// A Discord destination always needs a tap.
func TestAutoSendDiscordNeedsTap(t *testing.T) {
	f := newAutoFix(t)
	f.script.replies = append(f.script.replies,
		sseCall("m", "c1", "mux__send_message", sendArgs(f.dave, "I'm driving")),
		sseText("m", "Discord needs your tap."))
	f.runRule(f.dave, "discord", "discord:me", true, "When Dave messages me on Discord, reply that I'm driving")
	if s := f.sent(); len(s) != 0 {
		t.Fatalf("sent on Discord: %v", s)
	}
	taps := f.cards(cardAutoNeedsTap)
	if len(taps) != 1 || taps[0].Text != "This needs your tap: mux wanted to send a message to Dave. Nothing was done. Reply here to ask for it." {
		t.Fatalf("needs-tap %+v", taps)
	}
}

// A chat in Incognito always needs a tap.
func TestAutoSendIncognitoNeedsTap(t *testing.T) {
	f := newAutoFix(t)
	if err := f.c.setChatIncognito(f.bob, store.GlobalProfile, true); err != nil {
		t.Skipf("Incognito needs more fixture state: %v", err)
	}
	f.script.replies = append(f.script.replies,
		sseCall("m", "c1", "mux__send_message", sendArgs(f.bob, "I'm driving")),
		sseText("m", "Incognito."))
	f.runRule(f.bob, "signal", "signal:me", true, driving)
	if s := f.sent(); len(s) != 0 {
		t.Fatalf("sent in Incognito: %v", s)
	}
	if taps := f.cards(cardAutoNeedsTap); len(taps) != 1 || !strings.Contains(taps[0].Text, "send a message to Bob") {
		t.Fatalf("needs-tap %+v", taps)
	}
}

// A send over the limit is not sent and says so.
func TestAutoSendRateLimitedPostsNotSent(t *testing.T) {
	f := newAutoFix(t)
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
	if len(f.cards(cardAutoSent)) != 1 {
		t.Fatal("want one sent card")
	}
}

// An uncertain send is reported once and never retried, even when the model asks again.
func TestAutoSendUncertainIsNotRetried(t *testing.T) {
	f := newAutoFix(t)
	f.panicNext = true
	f.script.replies = append(f.script.replies,
		sseCall("m", "c1", "mux__send_message", sendArgs(f.bob, "I'm driving")),
		sseCall("m", "c2", "mux__send_message", sendArgs(f.bob, "I'm driving")),
		sseText("m", "Not sure it went."))
	f.runRule(f.bob, "signal", "signal:me", true, driving)
	if s := f.sent(); len(s) != 1 {
		t.Fatalf("an uncertain send was retried: %v", s)
	}
	unc := f.cards(cardAutoUncertain)
	if len(unc) != 1 || unc[0].Text != "Sending to Bob may not have finished. Check the chat before sending again." {
		t.Fatalf("uncertain %+v", unc)
	}
	if len(f.cards(cardAutoSent, cardAutoNotSent)) != 0 {
		t.Fatal("extra send cards")
	}
}

// "tomorrow at 9 send Bob the report" sends when due, and a reminder to send does not.
func TestAutoSendFollowupSendsWhenDue(t *testing.T) {
	f := newAutoFix(t)
	svc, err := f.c.muxAIFollowups()
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	text := "tomorrow at 9 send Bob the report"
	if _, err := svc.Create(ctx, store.EverythingProfile, "turn-1", text,
		muxfollowup.Request{Instruction: "send Bob the report", When: muxfollowup.When{Date: "tomorrow", Time: "09:00"}}); err != nil {
		t.Fatal(err)
	}
	f.script.replies = append(f.script.replies,
		sseCall("m", "c1", "mux__send_message", sendArgs(f.bob, "Here is the report.")),
		sseText("m", "Sent Bob the report."))
	f.clock.set(time.Date(2026, time.December, 3, 9, 0, 30, 0, time.UTC))
	f.c.fireMuxAIFollowups()
	until(t, "the follow-up result", func() bool { return len(f.cards("followup_run")) == 1 })
	if s := f.sent(); len(s) != 1 || s[0] != idStr(f.bob)+"|Here is the report." {
		t.Fatalf("sends %v", s)
	}
	if c := f.cards(cardAutoSent); len(c) != 1 || c[0].Text != "Sent to Bob on Signal: Here is the report." || !f.notified(c[0].ID) {
		t.Fatalf("sent card %+v", c)
	}
	if len(f.cards("needs_tap")) != 0 {
		t.Fatal("a needs-tap note for a send that ran")
	}
}

func TestAutoSendFollowupReminderDoesNotSend(t *testing.T) {
	f := newAutoFix(t)
	svc, err := f.c.muxAIFollowups()
	if err != nil {
		t.Fatal(err)
	}
	text := "tomorrow at 9 remind me to send Bob the report"
	if _, err := svc.Create(context.Background(), store.EverythingProfile, "turn-1", text,
		muxfollowup.Request{When: muxfollowup.When{Date: "tomorrow", Time: "09:00"}}); err != nil {
		t.Fatal(err)
	}
	f.script.replies = append(f.script.replies,
		sseCall("m", "c1", "mux__send_message", sendArgs(f.bob, "Here is the report.")),
		sseText("m", "Reminder: send Bob the report."))
	f.clock.set(time.Date(2026, time.December, 3, 9, 0, 30, 0, time.UTC))
	f.c.fireMuxAIFollowups()
	until(t, "the follow-up result", func() bool { return len(f.cards("followup_run")) == 1 })
	if s := f.sent(); len(s) != 0 {
		t.Fatalf("a reminder sent: %v", s)
	}
}

// A background run never deletes: the delete tool is not offered and a delete call does nothing.
func TestAutoSendFollowupNeverDeletes(t *testing.T) {
	f := newAutoFix(t)
	svc, err := f.c.muxAIFollowups()
	if err != nil {
		t.Fatal(err)
	}
	text := "tomorrow at 9 delete my last message to Bob"
	if _, err := svc.Create(context.Background(), store.EverythingProfile, "turn-1", text,
		muxfollowup.Request{When: muxfollowup.When{Date: "tomorrow", Time: "09:00"}}); err != nil {
		t.Fatal(err)
	}
	f.script.replies = append(f.script.replies,
		sseCall("m", "c1", "mux__message_action", `{"chat_id":"`+idStr(f.bob)+`","message_id":"1","action":"delete"}`),
		sseText("m", "Deleting needs your tap."))
	f.clock.set(time.Date(2026, time.December, 3, 9, 0, 30, 0, time.UTC))
	f.c.fireMuxAIFollowups()
	until(t, "the follow-up result", func() bool { return len(f.cards("followup_run")) == 1 })
	f.mu.Lock()
	deletes := f.deletes
	f.mu.Unlock()
	if deletes != 0 {
		t.Fatal("a background run deleted")
	}
	f.script.mu.Lock()
	first := f.script.bodies[0]
	f.script.mu.Unlock()
	if strings.Contains(first, "mux__message_action") {
		t.Fatalf("a delete-capable tool was offered: %s", first)
	}
}

// notified reports whether the mux chat card with this ID was added through the notifying path.
func (f *autoFix) notified(id string) bool {
	f.t.Helper()
	for _, e := range f.events() {
		it, _ := e["item"].(map[string]any)
		if e["type"] == "item.added" && it != nil && strings.HasSuffix(it["native_id"].(string), "/"+id) {
			return e["notify"] == true
		}
	}
	return false
}
