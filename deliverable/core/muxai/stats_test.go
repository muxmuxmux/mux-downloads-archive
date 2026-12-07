package muxai

import (
	"context"
	"testing"
)

// The mux profile's usage and context totals (core-api.md "muxai.usage").
func TestStatsSumUsageAndDescribeTheLatestSummary(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)
	conv, err := EnsureHost(ctx, st)
	if err != nil {
		t.Fatal(err)
	}
	h := &History{Store: st, ConvID: conv}
	empty, err := h.Stats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if empty != (Stats{}) {
		t.Fatalf("empty history %+v", empty)
	}
	add := func(it Item) {
		t.Helper()
		if it.Trust == "" {
			it.Trust = TrustModelOutput
		}
		if err := h.Append(ctx, it); err != nil {
			t.Fatal(err)
		}
	}
	add(Item{ID: "u1", Kind: KindUser, Trust: TrustUserInstruction, Text: "Find the lunch email"})
	// A model call that wrote no text reports its usage on its first tool call.
	add(Item{ID: "c1", Kind: KindToolCall, CallID: "k1", Tool: "mux__search_email", Usage: &Usage{InputTokens: 100, OutputTokens: 10}})
	add(Item{ID: "r1", Kind: KindToolResult, CallID: "k1", Tool: "mux__search_email", Trust: TrustUntrustedData})
	add(Item{ID: "a1", Kind: KindAssistant, Text: "Bob wrote at noon.",
		Usage: &Usage{InputTokens: 200, OutputTokens: 20, TotalTokens: 230, CachedTokens: 64, ReasoningTokens: 5}})
	add(Item{ID: "u2", Kind: KindUser, Trust: TrustUserInstruction, Text: "Thanks"})
	add(Item{ID: "a2", Kind: KindAssistant, Text: "You're welcome."}) // usage not reported

	s, err := h.Stats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := Stats{Replies: 2, ModelCalls: 2, InputTokens: 300, OutputTokens: 30, TotalTokens: 340,
		CachedTokens: 64, ReasoningTokens: 5, MessagesAfterSummary: 4}
	if s != want {
		t.Fatalf("stats %+v, want %+v", s, want)
	}

	// A summary covering up to a1 leaves u2, a2 and what follows; an invalid one is ignored.
	add(Item{ID: "s1", Kind: KindCompaction, Trust: TrustModelSummary, Text: "Lunch with Bob.", CoversTo: "a1"})
	add(Item{ID: "u3", Kind: KindUser, Trust: TrustUserInstruction, Text: "And dinner?"})
	add(Item{ID: "h1", Kind: KindAssistant, Text: "hidden", Hidden: true})
	add(Item{ID: "s2", Kind: KindCompaction, Trust: TrustModelSummary, Text: "stale", CoversTo: "u3", Invalid: true})
	s, err = h.Stats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if s.Summaries != 1 || s.LastSummaryTS == 0 || s.MessagesAfterSummary != 3 || s.Replies != 3 {
		t.Fatalf("after a summary %+v", s)
	}

	// A summary whose covered item is gone counts the messages after the summary itself.
	add(Item{ID: "s3", Kind: KindCompaction, Trust: TrustModelSummary, Text: "later", CoversTo: "missing"})
	add(Item{ID: "u4", Kind: KindUser, Trust: TrustUserInstruction, Text: "Ok"})
	s, err = h.Stats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if s.Summaries != 2 || s.MessagesAfterSummary != 1 {
		t.Fatalf("after a dangling summary %+v", s)
	}
}
