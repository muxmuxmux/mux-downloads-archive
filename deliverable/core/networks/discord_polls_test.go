//go:build !no_discord

package networks

import (
	"encoding/json"
	"testing"

	"github.com/bwmarrin/discordgo"

	"most/core/store"
)

func TestDiscordPollPart(t *testing.T) {
	poll := &discordgo.Poll{Question: discordgo.PollMedia{Text: "Lunch?"}, Answers: []discordgo.PollAnswer{
		{AnswerID: 1, Media: &discordgo.PollMedia{Text: "Pizza"}}, {AnswerID: 2, Media: &discordgo.PollMedia{Text: "Salad"}},
	}, Results: &discordgo.PollResults{Finalized: true, AnswerCounts: []*discordgo.PollAnswerCount{{ID: 1, Count: 2, MeVoted: true}, {ID: 2, Count: 1}}}}
	if !discordPollOnly(&discordgo.Message{Poll: poll}) || discordPollOnly(&discordgo.Message{Poll: poll, Content: "hi"}) {
		t.Fatal("poll-only detection")
	}
	part := discordPollPart(poll)
	raw, _ := json.Marshal(part.Extra)
	p := store.PollOf(raw)
	if p == nil || p.Question != "Lunch?" || len(p.Options) != 2 || p.Options[0].Votes != 2 || !p.Options[0].Mine ||
		p.Voters != 3 || !p.Closed {
		t.Fatalf("poll = %+v", p)
	}
}
