package replies

import (
	"math"
	"sort"
	"time"
)

// Defaults and bounds of the settings (suggested-replies.md "Settings → Suggested replies").
const (
	DefaultCandidates = 20
	// MaxShow is the most suggestions shown at once; the confidence threshold keeps it lower.
	MaxShow             = 5
	DefaultHalfLifeDays = 60
	// MinUses is how many uses make a group a candidate.
	MinUses = 2
	// FadeThreshold is the decayed score below which a group fades out of the candidates.
	FadeThreshold = 0.5
	// PairWindow is how long after their message the user's message still answers it.
	PairWindow = 6 * time.Hour
)

// Decay is a score as of scoreTS, decayed to now.
func Decay(score float64, scoreTS, now time.Time, halfLife time.Duration) float64 {
	if score == 0 || halfLife <= 0 || !now.After(scoreTS) {
		return score
	}
	return score * math.Pow(0.5, float64(now.Sub(scoreTS))/float64(halfLife))
}

// AddUse adds one use at ts to a score kept as of scoreTS, and answers the new score and its time.
func AddUse(score float64, scoreTS, ts time.Time, halfLife time.Duration) (float64, time.Time) {
	if !ts.Before(scoreTS) {
		return Decay(score, scoreTS, ts, halfLife) + 1, ts
	}
	return score + Decay(1, ts, scoreTS, halfLife), scoreTS
}

// Group is one reply group as the model sees it.
type Group struct {
	ID         int64
	Text       string // the display form
	Norm       string
	Intent     string
	Lang       string
	Uses       int
	Score      float64 // as of ScoreTS
	ScoreTS    time.Time
	LastTS     time.Time
	Pinned     bool
	Suppressed bool
	// Pairs is how often it answered someone's message; Features counts their features.
	Pairs    int
	Features map[string]int
	// Contacts counts its uses per conversation key.
	Contacts map[string]int
}

// Model is the reply bank in memory, with the totals the ranker needs.
type Model struct {
	Groups   []*Group
	HalfLife time.Duration
	// Pairs and Features total every group's pairs and feature counts.
	Pairs    int
	Features map[string]int
	// Turns counts every message the user answered, with any reply (short or not), and Context
	// its features: the baseline the ranker compares each group against.
	Turns   int
	Context map[string]int
	// Similar is the similar-message model, or nil (suggested-replies.md "Similar messages").
	Similar *Similar
}

// NewModel computes the totals of a bank. turns and context are the answered messages' counts.
func NewModel(groups []*Group, halfLife time.Duration, turns int, context map[string]int) *Model {
	if context == nil {
		context = map[string]int{}
	}
	m := &Model{Groups: groups, HalfLife: halfLife, Features: map[string]int{}, Turns: turns, Context: context}
	for _, g := range groups {
		m.Pairs += g.Pairs
		for f, n := range g.Features {
			m.Features[f] += n
		}
	}
	return m
}

// State of a group on the Settings page.
const (
	StateCandidate = "candidate"
	StateFaded     = "faded"
	StateSingle    = "single"
	StatePinned    = "pinned"
	StateDeleted   = "deleted"
)

// StateOf says whether a group is a candidate now, and if not, why.
func (m *Model) StateOf(g *Group, now time.Time) string {
	switch {
	case g.Suppressed:
		return StateDeleted
	case g.Pinned:
		return StatePinned
	case g.Uses < MinUses:
		return StateSingle
	case Decay(g.Score, g.ScoreTS, now, m.HalfLife) < FadeThreshold:
		return StateFaded
	}
	return StateCandidate
}

// Candidates are the top n candidates by decayed score, then every pinned reply.
func (m *Model) Candidates(now time.Time, n int) []*Group {
	type scored struct {
		g *Group
		s float64
	}
	var top []scored
	var pinned []*Group
	for _, g := range m.Groups {
		switch m.StateOf(g, now) {
		case StateCandidate:
			top = append(top, scored{g, Decay(g.Score, g.ScoreTS, now, m.HalfLife)})
		case StatePinned:
			pinned = append(pinned, g)
		}
	}
	sort.SliceStable(top, func(i, j int) bool {
		if top[i].s != top[j].s {
			return top[i].s > top[j].s
		}
		return top[i].g.ID < top[j].g.ID
	})
	if n > 0 && len(top) > n {
		top = top[:n]
	}
	out := make([]*Group, 0, len(top)+len(pinned))
	for _, t := range top {
		out = append(out, t.g)
	}
	return append(out, pinned...)
}

// intentFit is the hand-made table of how well an intent answers a feature.
var intentFit = map[string]map[string]float64{
	FYesNo:      {IntentAffirmative: 1.4, IntentNegative: 1.1, IntentUnsure: 0.4, IntentAck: 0.2, IntentThanks: -0.6, IntentGreeting: -0.6, IntentWelcome: -0.6},
	FOpen:       {IntentUnsure: 0.6, IntentLater: 0.4, IntentThanks: -0.6, IntentWelcome: -0.6, IntentAffirmative: -0.2},
	FQuestion:   {IntentFarewell: -0.4},
	FNoQ:        {IntentAck: 0.3, IntentLaugh: 0.1, IntentAffirmative: -0.2, IntentNegative: -0.3},
	FThanks:     {IntentWelcome: 2.0, IntentLove: 0.4, IntentAck: 0.2, IntentThanks: -1.0},
	FGreet:      {IntentGreeting: 1.6, IntentWelcome: -0.4},
	FSorry:      {IntentWelcome: 1.0, IntentAck: 0.7, IntentApology: -0.5},
	FTime:       {IntentAffirmative: 0.4, IntentAck: 0.4, IntentLater: 0.2},
	FOnMyWay:    {IntentAck: 0.9, IntentThanks: 0.2},
	FLate:       {IntentAck: 0.9, IntentWelcome: 0.4},
	FPhoto:      {IntentPraise: 0.9, IntentLove: 0.6, IntentLaugh: 0.6, IntentEmoji: 0.4},
	FFile:       {IntentThanks: 0.6, IntentAck: 0.4},
	FLocation:   {IntentOnMyWay: 0.6, IntentAck: 0.4},
	FReaction:   {IntentEmoji: 0.3, IntentLaugh: 0.2, IntentLove: 0.2},
	"tod:night": {IntentFarewell: 0.5},
	"gap:long":  {IntentGreeting: 0.4},
}

// featureLabel names a feature in a reason.
var featureLabel = map[string]string{
	FQuestion: "questions", FYesNo: "yes/no questions", FOpen: "open questions", FNoQ: "statements", FGreet: "greetings",
	FThanks: "thanks", FSorry: "apologies", FTime: "plans and times", FOnMyWay: "on-my-way messages", FLate: "running late",
	FPhoto: "photos", FFile: "files", FLocation: "locations", FReaction: "reactions",
	"tod:morning": "mornings", "tod:day": "daytime", "tod:evening": "evenings", "tod:night": "nights",
	FShort: "short messages", FLong: "long messages", FLink: "links",
	"gap:recent": "quick exchanges", "gap:today": "same-day replies", "gap:long": "first messages in a while",
}

func labelOf(f string) string {
	if l, ok := featureLabel[f]; ok {
		return l
	}
	if len(f) > 5 && f[:5] == "lang:" {
		return f[5:] + " messages"
	}
	return f
}
