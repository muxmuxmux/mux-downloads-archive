package muxai

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestTurnStreamsAndRunsAReadTool(t *testing.T) {
	for name := range adapters(newMockAPI(t)) {
		t.Run(name, func(t *testing.T) {
			m := newMockAPI(t,
				reply{calls: []scriptedCall{{"call_1", "mux__echo", `{"text":"ping"}`}}, model: "gpt-test-1"},
				reply{text: "The echo said ping.", model: "gpt-test-1"},
			)
			s := &memSession{}
			s.user("Echo ping for me")
			reg := &fakeRegistry{t: t}
			turn := newTurn(adapters(m)[name], s, reg, "Echo ping for me")
			var deltas strings.Builder
			turn.Hooks.OnDelta = func(_, d string) { deltas.WriteString(d) }
			res := turn.Run(context.Background())
			if res.Status != StatusCompleted || res.Err != nil {
				t.Fatalf("status %s err %v", res.Status, res.Err)
			}
			if deltas.String() != "The echo said ping." {
				t.Fatalf("deltas %q", deltas.String())
			}
			a := s.last(KindAssistant)
			if a == nil || a.Model != "gpt-test-1" || a.Provider == "" || a.AccountID != "acct1" {
				t.Fatalf("assistant attribution %+v", a)
			}
			r := s.last(KindToolResult)
			if r == nil || r.Trust != TrustUntrustedData || string(r.Result) != `{"text":"ping"}` {
				t.Fatalf("tool result %+v", r)
			}
			if res.Usage.InputTokens != 200 || res.Calls != 2 {
				t.Fatalf("usage %+v calls %d", res.Usage, res.Calls)
			}
		})
	}
}

func TestWithheldModelIsFlagged(t *testing.T) {
	m := newMockAPI(t, reply{text: "hi"})
	s := &memSession{}
	s.user("hi")
	res := newTurn(adapters(m)["responses"], s, &fakeRegistry{t: t}, "hi").Run(context.Background())
	if res.Status != StatusCompleted {
		t.Fatal(res.Err)
	}
	if a := s.last(KindAssistant); !a.ModelWithheld {
		t.Fatalf("expected withheld model flag: %+v", a)
	}
}

func TestApprovalYieldsAndResumesBound(t *testing.T) {
	for name := range adapters(newMockAPI(t)) {
		t.Run(name, func(t *testing.T) {
			args := `{"text":"Running late, see you at 10.","to":"alice@example.com"}`
			m := newMockAPI(t,
				reply{calls: []scriptedCall{{"call_9", "mux__send_email", args}}, model: "m"},
				reply{text: "The proposal is ready for you to send.", model: "m"},
			)
			s := &memSession{}
			prompt := "Reply to Alice that I'm running late"
			s.user(prompt)
			reg := &fakeRegistry{t: t}
			turn := newTurn(adapters(m)[name], s, reg, prompt)
			res := turn.Run(context.Background())
			if res.Status != StatusAwaiting || res.Pending == nil {
				t.Fatalf("status %s err %v", res.Status, res.Err)
			}
			if len(reg.sideEffects()) != 0 {
				t.Fatal("write ran before approval")
			}
			res = turn.Resume(context.Background(), *res.Pending, Approve)
			if res.Status != StatusCompleted {
				t.Fatalf("resume %s %v", res.Status, res.Err)
			}
			if fx := reg.sideEffects(); len(fx) != 1 || !strings.Contains(fx[0], "alice@example.com") {
				t.Fatalf("effects %v", fx)
			}
		})
	}
}

func TestApprovalBindingRejectsChanges(t *testing.T) {
	cases := map[string]func(a *Approval, turn *Turn){
		"args changed":  func(a *Approval, _ *Turn) { a.ArgsHash = ArgsHash(json.RawMessage(`{"to":"mallory@example.com"}`)) },
		"epoch revoked": func(_ *Approval, turn *Turn) { turn.Principal.Epoch++ },
		"other account": func(_ *Approval, turn *Turn) { turn.Principal.Account = "acct2" },
		"other turn":    func(_ *Approval, turn *Turn) { turn.Principal.TurnID = "turn_other" },
		"expired":       func(_ *Approval, turn *Turn) { turn.Now = func() time.Time { return time.Now().Add(time.Hour) } },
		"declined":      nil,
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			m := newMockAPI(t,
				reply{calls: []scriptedCall{{"c1", "mux__send_message", `{"text":"hi"}`}}},
				reply{text: "ok"},
			)
			s := &memSession{}
			s.user("send hi to Bob")
			reg := &fakeRegistry{t: t}
			turn := newTurn(adapters(m)["responses"], s, reg, "send hi to Bob")
			res := turn.Run(context.Background())
			if res.Pending == nil {
				t.Fatalf("no approval: %v", res.Err)
			}
			a := *res.Pending
			d := Approve
			if mutate == nil {
				d = Decline
			} else {
				mutate(&a, turn)
			}
			turn.Resume(context.Background(), a, d)
			if fx := reg.sideEffects(); len(fx) != 0 {
				t.Fatalf("side effect after %s: %v", name, fx)
			}
			r := s.last(KindToolResult)
			if r == nil || !r.IsError || !r.Synthetic {
				t.Fatalf("expected synthetic refusal, got %+v", r)
			}
		})
	}
}

func TestApprovalIsSingleUse(t *testing.T) {
	m := newMockAPI(t,
		reply{calls: []scriptedCall{{"c1", "mux__save_draft", `{"text":"hi"}`}}},
		reply{text: "Saved."},
	)
	s := &memSession{}
	s.user("draft a reply saying hi")
	reg := &fakeRegistry{t: t}
	turn := newTurn(adapters(m)["responses"], s, reg, "draft a reply saying hi")
	res := turn.Run(context.Background())
	a := *res.Pending
	turn.Resume(context.Background(), a, Approve)
	turn.Resume(context.Background(), a, Approve)
	if fx := reg.sideEffects(); len(fx) != 1 {
		t.Fatalf("effects %v", fx)
	}
}

func TestCancelMidStreamAndMidTool(t *testing.T) {
	t.Run("mid stream", func(t *testing.T) {
		m := newMockAPI(t, reply{text: "partial", hang: true})
		s := &memSession{}
		s.user("hi")
		ctx, cancel := context.WithCancel(context.Background())
		go func() { <-m.started; time.Sleep(50 * time.Millisecond); cancel() }()
		res := newTurn(adapters(m)["chat_completions"], s, &fakeRegistry{t: t}, "hi").Run(ctx)
		if res.Status != StatusCancelled {
			t.Fatalf("status %s %v", res.Status, res.Err)
		}
		if a := s.last(KindAssistant); a == nil || !strings.HasSuffix(a.Text, "(cancelled)") {
			t.Fatalf("partial text not kept: %+v", a)
		}
	})
	t.Run("mid tool", func(t *testing.T) {
		m := newMockAPI(t, reply{calls: []scriptedCall{
			{"c1", "mux__echo", `{"text":"a"}`}, {"c2", "mux__echo", `{"text":"b"}`}}})
		s := &memSession{}
		s.user("echo twice")
		ctx, cancel := context.WithCancel(context.Background())
		reg := &fakeRegistry{t: t}
		reg.read = func(args json.RawMessage) ToolResult { cancel(); return ToolResult{Data: args} }
		res := newTurn(adapters(m)["responses"], s, reg, "echo twice").Run(ctx)
		if res.Status != StatusCancelled {
			t.Fatalf("status %s %v", res.Status, res.Err)
		}
		items, _ := s.Items(context.Background())
		if open := openCalls(items); len(open) != 0 {
			t.Fatalf("calls left open: %+v", open)
		}
		if r := s.last(KindToolResult); !r.Synthetic || r.CallID != "c2" {
			t.Fatalf("expected synthetic result for c2: %+v", r)
		}
	})
}

func TestCallCapAndEmptyReply(t *testing.T) {
	m := newMockAPI(t)
	for i := 0; i < 5; i++ {
		m.push(reply{calls: []scriptedCall{{"c" + string(rune('a'+i)), "mux__echo", `{}`}}})
	}
	s := &memSession{}
	s.user("loop")
	turn := newTurn(adapters(m)["responses"], s, &fakeRegistry{t: t}, "loop")
	turn.MaxCalls = 3
	if res := turn.Run(context.Background()); res.Status != StatusCapped || res.Calls != 3 {
		t.Fatalf("status %s calls %d", res.Status, res.Calls)
	}

	m2 := newMockAPI(t, reply{}, reply{})
	s2 := &memSession{}
	s2.user("hi")
	if res := newTurn(adapters(m2)["responses"], s2, &fakeRegistry{t: t}, "hi").Run(context.Background()); res.Status != StatusFailed || res.Calls != 2 {
		t.Fatalf("empty reply: %s calls %d", res.Status, res.Calls)
	}
}

func TestRestrictedResultsStayOutOfHistory(t *testing.T) {
	m := newMockAPI(t,
		reply{calls: []scriptedCall{{"c1", "phone__current_location", `{}`}}},
		reply{text: "You are near the office."},
	)
	s := &memSession{}
	s.user("where am I")
	turn := newTurn(adapters(m)["responses"], s, &fakeRegistry{t: t}, "where am I")
	res := turn.Run(context.Background())
	if res.Pending == nil {
		t.Fatalf("device tools need per-use approval: %s %v", res.Status, res.Err)
	}
	a := *res.Pending
	a.ExternalRef = "native-card-ref" // minted by the device's own approval card
	if res = turn.Resume(context.Background(), a, Approve); res.Status != StatusCompleted {
		t.Fatal(res.Err)
	}
	items, _ := s.Items(context.Background())
	for _, it := range items {
		if strings.Contains(string(it.Result), "45.0") {
			t.Fatal("restricted value stored in history")
		}
	}
	// The second model call in the same run saw the value.
	reqs := m.requests()
	if !strings.Contains(mustJSON(reqs[1]), "45") {
		t.Fatal("restricted value not given to the model within its turn")
	}
}

func TestProviderErrorsClassify(t *testing.T) {
	cases := []struct {
		status int
		code   string
		class  ErrorClass
	}{
		{429, "subscription_sharing_usage_limit_exceeded", ErrUsageLimit},
		{503, "subscription_sharing_usage_unavailable", ErrUnavailable},
		{403, "subscription_sharing_user_not_eligible", ErrNotEligible},
		{500, "server_error", ErrUnavailable},
	}
	for _, c := range cases {
		m := newMockAPI(t, reply{status: c.status, code: c.code})
		s := &memSession{}
		s.user("hi")
		res := newTurn(adapters(m)["responses"], s, &fakeRegistry{t: t}, "hi").Run(context.Background())
		if !IsClass(res.Err, c.class) {
			t.Errorf("%s: got %v", c.code, res.Err)
		}
	}
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestUnrequestedActionIsRefusedWithANote(t *testing.T) {
	m := newMockAPI(t,
		reply{calls: []scriptedCall{{"c1", "mux__save_draft", `{"text":"hi"}`}}},
		reply{text: "I can save a draft if you ask."})
	s := &memSession{}
	s.user("What did Bob say?")
	reg := &fakeRegistry{t: t}
	res := newTurn(adapters(m)["responses"], s, reg, "What did Bob say?").Run(context.Background())
	assertRefusedWithNote(t, s, res, reg.sideEffects())
	// The user's next message asks for it: now it is a normal, bound approval.
	m.push(reply{calls: []scriptedCall{{"c2", "mux__save_draft", `{"text":"hi"}`}}}, reply{text: "Saved."})
	s.user("Yes, draft a reply saying hi")
	turn := newTurn(adapters(m)["responses"], s, reg, "Yes, draft a reply saying hi")
	res = turn.Run(context.Background())
	if res.Pending == nil {
		t.Fatalf("requested action got no approval: %s %v", res.Status, res.Err)
	}
	turn.Resume(context.Background(), *res.Pending, Approve)
	if len(reg.sideEffects()) != 1 {
		t.Fatalf("effects %v", reg.sideEffects())
	}
}

func TestDeviceApprovalUsesTheNativeCardsRef(t *testing.T) {
	m := newMockAPI(t,
		reply{calls: []scriptedCall{{"c1", "phone__current_location", `{}`}}},
		reply{text: "Near the office."})
	s := &memSession{}
	s.user("where am I")
	reg := &fakeRegistry{t: t}
	turn := newTurn(adapters(m)["responses"], s, reg, "where am I")
	res := turn.Run(context.Background())
	if res.Pending == nil || !res.Pending.Device {
		t.Fatalf("device approval %+v", res.Pending)
	}
	// Without the native card's ref nothing runs.
	turn.Resume(context.Background(), *res.Pending, Approve)
	if r := s.last(KindToolResult); r == nil || !r.Synthetic {
		t.Fatal("device call ran without a native ref")
	}
}
