package store

import "testing"

func TestPollOfStableAndResults(t *testing.T) {
	stable := PollOf([]byte(`{"m.poll":{"kind":"m.disclosed","max_selections":1,"question":{"m.text":[{"body":"Lunch?"}]},
		"answers":[{"m.id":"a","m.text":[{"body":"Pizza"}]}]}}`))
	if stable == nil || stable.Question != "Lunch?" || len(stable.Options) != 1 || stable.Options[0].ID != "a" {
		t.Fatalf("stable = %+v", stable)
	}
	// Telegram's results-only edit.
	edit := []byte(`{"m.new_content":{"msgtype":"m.text","io.most.poll.results":{"total_voters":4,"closed":true,
		"answers":[{"id":"a","voters":4,"chosen":true}]}}}`)
	if PollOf(edit) != nil {
		t.Fatal("results alone are not a poll start")
	}
	stable.applyResults(PollResultsOf(edit))
	if stable.Voters != 4 || !stable.Closed || stable.Options[0].Votes != 4 || !stable.Options[0].Mine {
		t.Fatalf("results = %+v", stable)
	}
}
