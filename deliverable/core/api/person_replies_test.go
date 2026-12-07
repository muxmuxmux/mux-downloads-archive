package api

import (
	"testing"

	"most/core/replies"
	"most/core/store"
)

func TestPersonReplyWeightsRequireThirtyEligibleSettledTexts(t *testing.T) {
	msg := func(text, kind string, mine, settled bool) store.PersonReplyMessage {
		return store.PersonReplyMessage{SentMessage: store.SentMessage{
			Text: text, MsgType: kind, FromMe: mine,
		}, Settled: settled}
	}
	rows := []store.PersonReplyMessage{
		msg("Yes", "m.text", false, true),
		msg("Yes", "m.text", true, false),
		msg("Yes", "m.image", true, true),
		msg("Code 1234", "m.text", true, true),
	}
	for range 29 {
		rows = append(rows, msg("Yes", "m.text", true, true))
	}
	if got := personReplyWeights(rows); got != nil {
		t.Fatalf("warm-up completed early: %v", got)
	}
	rows = append(rows, msg("Yeah!", "m.text", true, true), msg("No", "m.text", true, true))
	if got := personReplyWeights(rows); len(got) != 1 || got[replies.Canonical(replies.Key("Yes"))] != 30 {
		t.Fatalf("eligible newest sample: %v", got)
	}
}
