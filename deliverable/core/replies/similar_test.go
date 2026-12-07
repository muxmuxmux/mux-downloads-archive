package replies

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestLexicalVectorsFindSimilarMessages(t *testing.T) {
	e := Lexical{}
	a, b, c := e.Embed("Are you coming to the party tonight?"), e.Embed("are u coming to the party?"), e.Embed("The invoice is attached")
	if Dot(a, b) <= Dot(a, c) || Dot(a, b) < 0.5 {
		t.Fatalf("similar %.2f, different %.2f", Dot(a, b), Dot(a, c))
	}
	if d := Dot(a, a); d < 0.999 || d > 1.001 {
		t.Fatalf("not unit length: %.3f", d)
	}
	if e.Embed("  ") != nil || e.Embed("!!!") != nil {
		t.Fatal("an empty text has a vector")
	}
}

// A fictional history: Alice asks about dinner and the user says "Sure", asks to call and he says
// "Later", and sends long news he answers at length.
func similarHistory() []Sent {
	start := time.Date(2026, 1, 5, 18, 0, 0, 0, time.UTC)
	var out []Sent
	n := 0
	add := func(in, reply string) {
		n++
		at := start.Add(time.Duration(n) * 7 * time.Hour)
		out = append(out, Sent{NativeID: fmt.Sprintf("$s%d", n), Text: reply, TS: at, Contact: "conv:!alice",
			Answered: []string{FQuestion, ContactFeature("conv:!alice")}, AnsweredText: in})
	}
	for i := 0; i < 6; i++ {
		add("dinner at the pizza place tonight?", "Sure")
		add("can you call me when you are free", "Later")
		add("so the whole trip was long and the train broke down near the border and we waited for hours", strings.Repeat("long story ", 6))
		add("ok", "👍")
		add("👍", "ok")
	}
	return out
}

func TestSimilarMessagesBlendIntoConfidence(t *testing.T) {
	b := NewBank(60*24*time.Hour, nil)
	for _, s := range similarHistory() {
		b.Add(s)
	}
	if b.Similar.Len() != 30 || len(b.NewExamples) != 30 {
		t.Fatalf("examples %d, new %d", b.Similar.Len(), len(b.NewExamples))
	}
	// Counted once by native ID.
	b.Add(similarHistory()[0])
	if b.Similar.Len() != 30 {
		t.Fatalf("counted twice: %d", b.Similar.Len())
	}
	m := b.Model()
	now := time.Date(2026, 3, 1, 18, 0, 0, 0, time.UTC)
	in := Incoming{Text: "pizza place for dinner tonight?", MsgType: "m.text", TS: now}
	ctx := Context{Contact: "conv:!alice"}
	plain := m.Rank(in, ctx, now, Options{N: 20, Show: 5, All: true})
	blended := m.Rank(in, ctx, now, Options{N: 20, Show: 5, All: true, Blend: Blend{KNN: 0.5}})
	if len(plain) == 0 || len(blended) == 0 || blended[0].Text != "Sure" {
		t.Fatalf("plain %+v, blended %+v", plain, blended)
	}
	conf := func(l []Suggestion, text string) float64 {
		for _, x := range l {
			if x.Text == text {
				return x.Confidence
			}
		}
		return 0
	}
	if conf(blended, "Sure") <= conf(plain, "Sure") || conf(blended, "Later") >= conf(blended, "Sure") {
		t.Fatalf("Sure %.3f → %.3f, Later %.3f", conf(plain, "Sure"), conf(blended, "Sure"), conf(blended, "Later"))
	}
	if !strings.Contains(strings.Join(blended[0].Why, "|"), "you answered 6 similar messages with this") {
		t.Fatalf("reasons: %v", blended[0].Why)
	}
	// Long news like the ones he answered at length: something else wins, so no short reply clears
	// a threshold.
	long := Incoming{Text: "so the train broke down near the border and the whole trip was long", MsgType: "m.text", TS: now}
	if got := m.Rank(long, ctx, now, Options{N: 20, Show: 5, MinConfidence: 0.2, Blend: Blend{KNN: 0.5}}); len(got) != 0 {
		t.Fatalf("suggested after long news: %+v", got)
	}
}

func TestSimilarRegressionLearnsLabels(t *testing.T) {
	s := NewSimilar()
	e := Lexical{}
	for i := 0; i < 20; i++ {
		s.Add(Example{NativeID: fmt.Sprintf("$a%d", i), Vec: e.Embed("thank you so much"), Label: "welcome"})
		s.Add(Example{NativeID: fmt.Sprintf("$b%d", i), Vec: e.Embed("where are you now"), Label: "omw"})
	}
	p := s.Regression(e.Embed("thanks so much"), nil, map[string]bool{"welcome": true, "omw": true})
	if p["welcome"] <= p["omw"] || p["welcome"] <= p[""] {
		t.Fatalf("regression: %v", p)
	}
}

func TestReplayWithSimilarMessages(t *testing.T) {
	sents := similarHistory()
	plain := Calibrate(sents, 60*24*time.Hour, 20, 5, []float64{0.3}, []float64{0}, 5)
	blended := CalibrateWith(sents, 60*24*time.Hour, 20, 5, []float64{0.3}, []float64{0}, 5, &Blend{KNN: 0.5}, nil)
	if blended[0].Hits < plain[0].Hits || blended[0].Hits == 0 {
		t.Fatalf("plain %+v, blended %+v", plain[0], blended[0])
	}
}
