package store

import (
	"bytes"
	"encoding/json"
	"slices"
)

// Relation types of poll votes and poll ends (chat-networks.md "Polls").
const (
	RelationVote    = "vote"
	RelationPollEnd = "poll_end"
)

// Poll is a poll message's question, options and the live results the network delivered
// (chat-networks.md "Polls"). Results come only from votes that arrived; mux never votes.
type Poll struct {
	Question      string       `json:"question"`
	Options       []PollOption `json:"options"`
	MaxSelections int          `json:"max_selections,omitempty"`
	// Undisclosed polls hide results until they close.
	Undisclosed bool `json:"undisclosed,omitempty"`
	// Voters counts the people whose latest vote selects at least one option.
	Voters int  `json:"voters"`
	Closed bool `json:"closed,omitempty"`
}

type PollOption struct {
	ID    string `json:"id"`
	Text  string `json:"text"`
	Votes int    `json:"votes"`
	// Mine marks the user's own current choice, voted from the network's own app.
	Mine bool `json:"mine,omitempty"`
}

type pollStartContent struct {
	Poll *struct {
		Kind          string `json:"kind"`
		MaxSelections int    `json:"max_selections"`
		Question      struct {
			Text string `json:"org.matrix.msc1767.text"`
			Body string `json:"body"`
		} `json:"question"`
		Answers []struct {
			ID   string `json:"id"`
			Text string `json:"org.matrix.msc1767.text"`
			Body string `json:"body"`
		} `json:"answers"`
	} `json:"org.matrix.msc3381.poll.start"`
	// Stable is the stable MSC3381 shape (m.poll), used by Matrix clients.
	Stable *struct {
		Kind          string `json:"kind"`
		MaxSelections int    `json:"max_selections"`
		Question      struct {
			Text []struct {
				Body string `json:"body"`
			} `json:"m.text"`
		} `json:"question"`
		Answers []struct {
			ID   string `json:"m.id"`
			Text []struct {
				Body string `json:"body"`
			} `json:"m.text"`
		} `json:"answers"`
	} `json:"m.poll"`
	Results    *pollResults    `json:"io.most.poll.results"`
	NewContent json.RawMessage `json:"m.new_content"`
}

// pollResults are a network's aggregate results, when it reports counts rather than each vote
// (Telegram, through mux's connector fork).
type pollResults struct {
	TotalVoters int  `json:"total_voters"`
	Closed      bool `json:"closed"`
	Answers     []struct {
		ID     string `json:"id"`
		Voters int    `json:"voters"`
		Chosen bool   `json:"chosen"`
	} `json:"answers"`
}

// PollResultsOf reads a network's aggregate poll results from content or an edit's new content.
func PollResultsOf(content []byte) *pollResults {
	if !bytes.Contains(content, []byte("io.most.poll.results")) {
		return nil
	}
	var c pollStartContent
	if json.Unmarshal(content, &c) != nil {
		return nil
	}
	if len(c.NewContent) > 0 {
		if r := PollResultsOf(c.NewContent); r != nil {
			return r
		}
	}
	return c.Results
}

// applyResults sets the counts a network reported.
func (p *Poll) applyResults(r *pollResults) {
	if r == nil {
		return
	}
	for i := range p.Options {
		p.Options[i].Votes, p.Options[i].Mine = 0, false
		for _, a := range r.Answers {
			if a.ID == p.Options[i].ID {
				p.Options[i].Votes, p.Options[i].Mine = a.Voters, a.Chosen
			}
		}
	}
	p.Voters = r.TotalVoters
	p.Closed = p.Closed || r.Closed
}

// PollOf reads a poll start from event content, an edit's m.new_content included, or nil.
// Bridges put it on m.room.message events too (WhatsApp and Signal) or on their own poll.start type.
func PollOf(content []byte) *Poll {
	if !bytes.Contains(content, []byte("org.matrix.msc3381.poll.start")) && !bytes.Contains(content, []byte(`"m.poll"`)) {
		return nil
	}
	var c pollStartContent
	if json.Unmarshal(content, &c) != nil {
		return nil
	}
	if len(c.NewContent) > 0 {
		if p := PollOf(c.NewContent); p != nil {
			return p
		}
	}
	if c.Poll == nil && c.Stable != nil {
		p := &Poll{MaxSelections: c.Stable.MaxSelections, Options: []PollOption{}, Undisclosed: c.Stable.Kind == "m.undisclosed"}
		if len(c.Stable.Question.Text) > 0 {
			p.Question = c.Stable.Question.Text[0].Body
		}
		for _, a := range c.Stable.Answers {
			if a.ID != "" && len(a.Text) > 0 {
				p.Options = append(p.Options, PollOption{ID: a.ID, Text: a.Text[0].Body})
			}
		}
		p.applyResults(c.Results)
		return p
	}
	if c.Poll == nil {
		return nil
	}
	p := &Poll{Question: c.Poll.Question.Text, MaxSelections: c.Poll.MaxSelections, Options: []PollOption{},
		Undisclosed: c.Poll.Kind == "org.matrix.msc3381.poll.undisclosed" || c.Poll.Kind == "m.poll.undisclosed"}
	if p.Question == "" {
		p.Question = c.Poll.Question.Body
	}
	for _, a := range c.Poll.Answers {
		text := a.Text
		if text == "" {
			text = a.Body
		}
		if a.ID != "" {
			p.Options = append(p.Options, PollOption{ID: a.ID, Text: text})
		}
	}
	if p.Question == "" && len(p.Options) == 0 {
		return nil
	}
	p.applyResults(c.Results)
	return p
}

// PollAnswers reads a poll response's selected option IDs. An empty list withdraws the vote.
func PollAnswers(content []byte) ([]string, bool) {
	var c struct {
		Unstable *struct {
			Answers []string `json:"answers"`
		} `json:"org.matrix.msc3381.poll.response"`
		Stable *struct {
			Answers []string `json:"answers"`
		} `json:"m.selections"`
	}
	if json.Unmarshal(content, &c) != nil {
		return nil, false
	}
	switch {
	case c.Unstable != nil:
		return c.Unstable.Answers, true
	case c.Stable != nil:
		return c.Stable.Answers, true
	}
	return nil, false
}

// pollTally collects each voter's latest selection for one poll, in arrival order.
type pollTally struct {
	order []string
	votes map[string][]string
	mine  string
}

func (t *pollTally) add(voter string, fromMe bool, answers []string) {
	if t.votes == nil {
		t.votes = map[string][]string{}
	}
	if _, seen := t.votes[voter]; !seen {
		t.order = append(t.order, voter)
	}
	t.votes[voter] = answers
	if fromMe {
		t.mine = voter
	}
}

// apply counts the votes into the poll's options. Answers naming no known option are ignored, as
// are repeats of one option in one vote; a vote is capped at the poll's max selections.
func (t *pollTally) apply(p *Poll) {
	for i := range p.Options {
		p.Options[i].Votes, p.Options[i].Mine = 0, false
	}
	p.Voters = 0
	for _, voter := range t.order {
		var counted []string
		for _, a := range t.votes[voter] {
			if slices.Contains(counted, a) || p.MaxSelections > 0 && len(counted) >= p.MaxSelections {
				continue
			}
			i := slices.IndexFunc(p.Options, func(o PollOption) bool { return o.ID == a })
			if i < 0 {
				continue
			}
			counted = append(counted, a)
			p.Options[i].Votes++
			if voter == t.mine {
				p.Options[i].Mine = true
			}
		}
		if len(counted) > 0 {
			p.Voters++
		}
	}
}
