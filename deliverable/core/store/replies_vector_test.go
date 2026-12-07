package store

import (
	"context"
	"testing"
	"time"

	"most/core/replies"
)

// The similar-message model's vectors survive a save and a load, in order, and Clear deletes them.
func TestReplyVectorsRoundTrip(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	hl := 60 * 24 * time.Hour
	b := replies.NewBank(hl, nil)
	at := time.Date(2026, 2, 1, 9, 0, 0, 0, time.UTC)
	feats := []string{replies.FQuestion, replies.ContactFeature("conv:!alice")}
	b.Add(replies.Sent{NativeID: "$1", Text: "Sure", TS: at, Contact: "conv:!alice", Answered: feats, AnsweredText: "lunch tomorrow?"})
	b.Add(replies.Sent{NativeID: "$2", Text: "a long answer about the whole plan for the weekend trip", TS: at.Add(time.Hour),
		Contact: "conv:!alice", Answered: feats, AnsweredText: "what's the plan?"})
	if err := s.ReplaceReplyBank(ctx, b); err != nil {
		t.Fatal(err)
	}
	got, err := s.LoadReplyBank(ctx, hl, nil)
	if err != nil || got.Similar.Len() != 2 || len(got.NewExamples) != 0 {
		t.Fatalf("loaded %v, %v", got, err)
	}
	e0, e1 := got.Similar.Examples[0], got.Similar.Examples[1]
	if e0.NativeID != "$1" || e0.Label != "sure" || e1.Label != "" || e0.Contact != "conv:!alice" || len(e0.Features) != 2 ||
		!e0.TS.Equal(at) {
		t.Fatalf("examples: %+v / %+v", e0, e1)
	}
	if d := replies.Dot(e0.Vec, replies.Lexical{}.Embed("lunch tomorrow?")); d < 0.999 {
		t.Fatalf("vector changed: %.3f", d)
	}
	// A live add is saved with the groups.
	got.Add(replies.Sent{NativeID: "$3", Text: "Sure", TS: at.Add(2 * time.Hour), Contact: "conv:!alice", Answered: feats,
		AnsweredText: "coffee later?"})
	if err = s.SaveReplyGroups(ctx, got, []string{"$3"}, nil); err != nil {
		t.Fatal(err)
	}
	var n int
	_ = s.DB.QueryRow(`SELECT COUNT(*) FROM most_reply_vector`).Scan(&n)
	if n != 3 {
		t.Fatalf("vectors = %d", n)
	}
	if err = s.ClearReplyBank(ctx); err != nil {
		t.Fatal(err)
	}
	_ = s.DB.QueryRow(`SELECT COUNT(*) FROM most_reply_vector`).Scan(&n)
	if n != 0 {
		t.Fatalf("clear kept %d vectors", n)
	}
}
