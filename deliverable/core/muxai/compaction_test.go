package muxai

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func longHistory(s *memSession, n int) {
	for i := 0; i < n; i++ {
		s.items = append(s.items,
			Item{ID: "u" + string(rune('a'+i)), Kind: KindUser, Trust: TrustUserInstruction, Text: strings.Repeat("question ", 200)},
			Item{ID: "m" + string(rune('a'+i)), Kind: KindAssistant, Trust: TrustModelOutput, Text: strings.Repeat("answer ", 200)})
	}
}

func TestCompactionAtThreshold(t *testing.T) {
	for name := range adapters(newMockAPI(t)) {
		t.Run(name, func(t *testing.T) {
			m := newMockAPI(t,
				reply{text: "Summary of the early chat [item:ua].", model: "sum-model"},
				reply{text: "Here is the answer.", model: "main-model"},
			)
			s := &memSession{}
			longHistory(s, 10) // ~30 KB
			s.user("And now?")
			turn := newTurn(adapters(m)[name], s, &fakeRegistry{t: t}, "And now?")
			turn.ContextLimit = 6000
			res := turn.Run(context.Background())
			if res.Status != StatusCompleted {
				t.Fatalf("%s %v", res.Status, res.Err)
			}
			c := s.last(KindCompaction)
			if c == nil || c.Trust != TrustModelSummary || c.Model != "sum-model" || len(c.Sources) == 0 {
				t.Fatalf("compaction entry %+v", c)
			}
			// Originals stay in the Store; only the payload uses the summary.
			items, _ := s.Items(context.Background())
			if len(items) < 22 {
				t.Fatalf("history shrank to %d", len(items))
			}
			reqs := m.requests()
			main := mustJSON(reqs[len(reqs)-1])
			if !strings.Contains(main, "history_summary") {
				t.Fatal("payload lacks the summary")
			}
			if len(main) >= len(mustJSON(reqs[0])) {
				t.Fatal("payload did not shrink")
			}
		})
	}
}

func TestCompactionAfterContextLengthError(t *testing.T) {
	m := newMockAPI(t,
		reply{status: 400, code: "context_length_exceeded"},
		reply{text: "Short summary."},
		reply{text: "Answer."},
	)
	s := &memSession{}
	longHistory(s, 10)
	s.user("Next?")
	res := newTurn(adapters(m)["responses"], s, &fakeRegistry{t: t}, "Next?").Run(context.Background())
	if res.Status != StatusCompleted {
		t.Fatalf("%s %v", res.Status, res.Err)
	}
	if s.last(KindCompaction) == nil {
		t.Fatal("no compaction after a context-length error")
	}
}

func TestCompactionInvalidatedByDeletion(t *testing.T) {
	s := &memSession{}
	longHistory(s, 3)
	s.items = append(s.items, Item{ID: "cmp", Kind: KindCompaction, Trust: TrustModelSummary, Text: "old summary",
		CoversTo: "mb", Sources: []string{"item:ua", "item:ma", "item:ub", "item:mb"}})
	turn := &Turn{Estimator: &Estimator{}}
	st := &loopState{restricted: map[string]json.RawMessage{}}
	p, end := turn.assemble(st, s.items)
	if end != 3 || p[0].ID != "cmp" {
		t.Fatalf("valid summary not used: end %d first %s", end, p[0].ID)
	}
	s.items[1].Hidden = true // the user deleted message "ma"
	p, end = turn.assemble(st, s.items)
	if end != -1 || p[0].ID == "cmp" {
		t.Fatal("summary covering a deleted message was still used")
	}
	for _, it := range p {
		if it.ID == "ma" {
			t.Fatal("deleted message in payload")
		}
	}
}

func TestCompactionNotReusedAcrossIneligibleAccount(t *testing.T) {
	s := &memSession{}
	longHistory(s, 2)
	s.items = append(s.items, Item{ID: "cmp", Kind: KindCompaction, Trust: TrustModelSummary, Text: "s",
		CoversTo: "ma", Sources: []string{"item:ua", "item:ma"}, AccountID: "old"})
	turn := &Turn{Estimator: &Estimator{}, Eligible: func(it Item) bool { return it.ID != "ua" }}
	p, end := turn.assemble(&loopState{restricted: map[string]json.RawMessage{}}, s.items)
	if end != -1 {
		t.Fatal("summary reused although the new account may not receive its span")
	}
	for _, it := range p {
		if it.ID == "ua" {
			t.Fatal("ineligible item in payload")
		}
	}
}

func TestEstimatorCalibrates(t *testing.T) {
	e := &Estimator{}
	if e.Tokens(4000) != 1001 {
		t.Fatal(e.Tokens(4000))
	}
	e.Observe(4000, 2000)
	if got := e.Tokens(4000); got != 2001 {
		t.Fatalf("calibrated %d", got)
	}
}

// A host card stored between a tool call and its result (a rule run or a scheduled follow-up
// posting in the background) moves after the result in the payload, so every call is directly
// followed by its result.
func TestHostCardWhileCallsOpenMovesAfterTheirResults(t *testing.T) {
	turn := &Turn{}
	items := []Item{
		{ID: "u1", Kind: KindUser, Trust: TrustUserInstruction, Text: "In 2 hours check my mail"},
		{ID: "t1", Kind: KindToolCall, CallID: "c1", Tool: "mux.schedule_followup"},
		{ID: "t2", Kind: KindToolCall, CallID: "c2", Tool: "mux.search_email"},
		{ID: "card1", Kind: KindCard, Trust: TrustHostCard, Text: "Follow-up set"},
		{ID: "r1", Kind: KindToolResult, CallID: "c1"},
		{ID: "card2", Kind: KindCard, Trust: TrustHostCard, Text: "Rule run"},
		{ID: "r2", Kind: KindToolResult, CallID: "c2"},
		{ID: "a1", Kind: KindAssistant, Text: "Done."},
		{ID: "card3", Kind: KindCard, Trust: TrustHostCard, Text: "Later card"},
	}
	p, _ := turn.assemble(&loopState{restricted: map[string]json.RawMessage{}}, items)
	var ids []string
	for _, it := range p {
		ids = append(ids, it.ID)
	}
	if got := strings.Join(ids, ","); got != "u1,t1,t2,r1,r2,card1,card2,a1,card3" {
		t.Fatalf("payload order %s", got)
	}
}

type longPromptProvider struct {
	t       *testing.T
	prompt  string
	summary int
	main    int
}

func (p *longPromptProvider) Name() string { return "synthetic" }

func (p *longPromptProvider) Stream(_ context.Context, req Request, emit func(Event)) error {
	if req.Instructions == summaryInstructions {
		p.summary++
		for _, it := range req.Items {
			if strings.Contains(string(it.Result), "FINAL-CHUNK") {
				p.t.Fatal("the current prompt was sent for summarization")
			}
		}
		emit(Event{Type: EventTextDelta, Text: "Older conversation summary"})
		emit(Event{Type: EventDone})
		return nil
	}
	p.main++
	for _, it := range req.Items {
		if it.Kind == KindUser && it.Text == p.prompt {
			return &ProviderError{Class: ErrContextLength, Message: "synthetic model context limit"}
		}
	}
	p.t.Fatal("the complete prompt did not reach the model request")
	return nil
}

func TestLongCurrentPromptStaysVerbatimAtContextLimit(t *testing.T) {
	s := &memSession{}
	longHistory(s, 2)
	prompt := strings.Repeat("synthetic words ", 3000) + "FINAL-CHUNK"
	s.user(prompt)
	provider := &longPromptProvider{t: t, prompt: prompt}
	turn := newTurn(provider, s, &fakeRegistry{t: t}, prompt)
	turn.ContextLimit = 4096
	res := turn.Run(context.Background())
	if res.Status != StatusFailed || !IsClass(res.Err, ErrContextLength) {
		t.Fatalf("expected an explicit context error, got %s %v", res.Status, res.Err)
	}
	if provider.summary < 1 || provider.main < 1 {
		t.Fatalf("summary calls %d, prompt calls %d", provider.summary, provider.main)
	}
	if got := s.last(KindUser); got == nil || got.Text != prompt {
		t.Fatal("the original prompt was not preserved in history")
	}
}
