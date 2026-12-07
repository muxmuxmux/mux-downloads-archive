package replies

import (
	"fmt"
	"testing"
	"time"
)

// confidenceBank: the user answers short statements with "ok", yes/no questions with yes or no,
// and long messages and links with long replies of his own.
func confidenceBank() (*Bank, []Sent) {
	var sents []Sent
	n := 0
	add := func(text string, times int, answered ...string) {
		for i := 0; i < times; i++ {
			n++
			sents = append(sents, Sent{NativeID: fmt.Sprint("c", n), Text: text, TS: t0.Add(time.Duration(n) * time.Minute),
				Contact: "conv:bob", Answered: append([]string{}, answered...)})
		}
	}
	add("ok", 20, FNoQ, FShort)
	add("Yes", 8, FQuestion, FYesNo, FShort)
	add("No", 6, FQuestion, FYesNo, FShort)
	add("I had a look and I think we should move it to next week", 25, FNoQ, FLong)
	add("That one is fine but the other link is broken for me", 10, FNoQ, FLink)
	b := NewBank(60*24*time.Hour, nil)
	for _, s := range sents {
		b.Add(s)
	}
	return b, sents
}

func TestConfidenceThreshold(t *testing.T) {
	b, _ := confidenceBank()
	m := b.Model()
	opt := Options{N: 20, Show: 3, MinConfidence: DefaultMinConfidence / 100.0, MinSupport: DefaultMinSupport}
	// A short statement: "ok" is likely.
	got := m.RankFeatures([]string{FNoQ, FShort}, "", "", t0, opt)
	if len(got) != 1 || got[0].Text != "ok" || got[0].Confidence < 0.4 || got[0].Confidence > 1 {
		t.Fatalf("short statement: %+v", got)
	}
	// A yes/no question: yes or no, never the frequent "ok" without support.
	got = m.RankFeatures([]string{FQuestion, FYesNo, FShort}, "", "", t0, opt)
	if has(got, "ok") || len(got) == 0 || len(got) > 2 {
		t.Fatalf("question: %+v", got)
	}
	// A long message or a link usually gets a long reply: nothing shows.
	if got = m.RankFeatures([]string{FNoQ, FLong}, "", "", t0, opt); len(got) != 0 {
		t.Fatalf("long message: %+v", got)
	}
	if got = m.RankFeatures([]string{FNoQ, FLink}, "", "", t0, opt); len(got) != 0 {
		t.Fatalf("link: %+v", got)
	}
	// Try a message: every candidate with its confidence, the ones under the threshold hidden.
	all := m.RankFeatures([]string{FNoQ, FLong}, "", "", t0, Options{N: 20, Show: 3, MinConfidence: 0.4, All: true})
	sum := 0.0
	for _, s := range all {
		if !s.Hidden || s.Confidence < 0 || s.Confidence >= 0.4 {
			t.Fatalf("hidden candidate: %+v", s)
		}
		sum += s.Confidence
	}
	if len(all) == 0 || sum > 1.0001 {
		t.Fatalf("all candidates: %+v", all)
	}
	// A lower threshold shows more.
	if got = m.RankFeatures([]string{FNoQ, FLong}, "", "", t0, Options{N: 20, Show: 3, MinConfidence: 0.01, MinSupport: -100}); len(got) == 0 {
		t.Fatal("nothing at a 1% threshold")
	}
}

func TestCalibrateReplaysInOrder(t *testing.T) {
	_, sents := confidenceBank()
	rows := Calibrate(sents, 60*24*time.Hour, 20, 3, []float64{0, 0.4}, []float64{-100}, 10)
	if len(rows) != 2 || rows[0].Turns != len(sents)-10 || rows[0].Shown < rows[1].Shown || rows[1].Hits == 0 {
		t.Fatalf("calibration: %+v", rows)
	}
	if p := rows[1].Precision(); p < 0.5 {
		t.Fatalf("precision at 40%%: %.2f (%+v)", p, rows[1])
	}
}
