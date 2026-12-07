package replies

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

// The ranker (suggested-replies.md "The decision model"): a tempered naive-Bayes posterior over
// the candidate groups plus "something else", learned from what the user answered to which
// messages. A suggestion's confidence is its posterior, the estimated chance that the user would
// answer this message with this group; it is shown only above the user's threshold.

// Tuning of the posterior (variables only so the calibration can try others).
var (
	// mEst pulls a group's feature rates towards the baseline while it has little history.
	mEst = 2.0
	// temper softens naive Bayes' overconfidence: each feature counts this much.
	temper = 0.7
	// wFit weighs the hand-made intent table (in log odds).
	wFit = 0.5
)

const (
	// pinnedPrior is the history a pinned reply counts as having.
	pinnedPrior = 1.0
	// otherFloor is the least weight "something else" has, so a young bank stays humble.
	otherFloor = 3.0
	// DefaultMinConfidence is the default threshold, in percent, from the calibration on real
	// history (suggested-replies.md "Confidence").
	DefaultMinConfidence = 10
	// DefaultMinSupport is the context support a suggestion needs: the message must favour it.
	DefaultMinSupport = 0.0
)

// Options of one ranking.
type Options struct {
	// N is how many candidates by score are considered (pinned ones always are).
	N int
	// Show is the most suggestions shown.
	Show int
	// MinConfidence is the threshold in 0–1.
	MinConfidence float64
	// MinSupport is the context support a candidate needs: how much the message's features favour
	// it over an average answered message (log odds). A frequent reply with no support stays hidden.
	MinSupport float64
	// All also answers the candidates under the threshold, marked Hidden (Try a message).
	All bool
	// Similar is the similar-message model's distribution over group norms ("" for something
	// else), blended in at SimilarWeight; SimilarCount is how many similar answered messages each
	// group answered. Nil for the naive-Bayes model alone.
	Similar       map[string]float64
	SimilarCount  map[string]int
	SimilarWeight float64
	// Blend is how Rank blends in the model's similar messages (zero for naive Bayes alone).
	Blend Blend
	// PersonalUses counts recent eligible outgoing replies in the active merged person scope.
	PersonalUses map[string]int
}

// MinSimilar is how many similar answered messages make a group supported on their own.
const MinSimilar = 2

// Suggestion is one picked reply with why it was picked.
type Suggestion struct {
	Text       string  `json:"text"`
	GroupID    int64   `json:"group_id"`
	Norm       string  `json:"-"`
	Intent     string  `json:"intent"`
	Confidence float64 `json:"confidence"`
	Hidden     bool    `json:"hidden,omitempty"`
	// Supported is set when the message supports it (Options.MinSupport), whatever the threshold.
	Supported bool `json:"supported"`
	// Support is the context support (Options.MinSupport).
	Support float64  `json:"-"`
	Why     []string `json:"why"`
}

// Context is what the ranker knows about the conversation besides the message.
type Context struct {
	// Contact is the conversation's stable key.
	Contact string
	// LastMine is the key of the user's own last message there, or "".
	LastMine string
}

// ContactFeature is the feature naming the conversation a message came in.
func ContactFeature(contact string) string { return "who:" + contact }

type reason struct {
	text string
	w    float64
}

// Rank picks suggestions for an incoming message.
func (m *Model) Rank(in Incoming, ctx Context, now time.Time, opt Options) []Suggestion {
	feats := in.Features()
	if ctx.Contact != "" {
		feats = append(feats, ContactFeature(ctx.Contact))
	}
	if m.Similar != nil && m.Similar.Len() > 0 && opt.Similar == nil {
		if vec := m.Similar.Embedder.Embed(in.Text); len(vec) > 0 {
			groups := map[string]bool{}
			for _, g := range m.rankCandidates(now, opt) {
				groups[g.Norm] = true
			}
			opt = SimilarOptions(m.Similar, opt.Blend, vec, ctx.Contact, feats, groups, opt)
		}
	}
	return m.RankFeatures(feats, in.Lang, ctx.LastMine, now, opt)
}

// rankCandidates adds repeated contact phrases to the existing ranked bank candidates by group.
func (m *Model) rankCandidates(now time.Time, opt Options) []*Group {
	candidates := m.Candidates(now, opt.N)
	if len(opt.PersonalUses) == 0 {
		return candidates
	}
	seen := make(map[string]bool, len(candidates))
	for _, g := range candidates {
		seen[g.Norm] = true
	}
	for _, g := range m.Groups {
		if opt.PersonalUses[g.Norm] >= 2 && !seen[g.Norm] && m.StateOf(g, now) == StateCandidate {
			candidates = append(candidates, g)
			seen[g.Norm] = true
		}
	}
	return candidates
}

// LangOf is the language feature of a feature list, or "".
func LangOf(feats []string) string {
	for _, f := range feats {
		if strings.HasPrefix(f, "lang:") {
			return f[5:]
		}
	}
	return ""
}

// RankFeatures ranks for a message given by its features.
func (m *Model) RankFeatures(feats []string, lang, lastMine string, now time.Time, opt Options) []Suggestion {
	if opt.Show <= 0 {
		return nil
	}
	if lastMine != "" {
		lastMine = Canonical(lastMine)
	}
	var scored []*Group
	for _, g := range m.rankCandidates(now, opt) {
		if !SameLang(g.Lang, lang) {
			continue
		}
		if lastMine != "" && (g.Norm == lastMine || Close(g.Norm, lastMine)) {
			continue
		}
		scored = append(scored, g)
	}
	if len(scored) == 0 {
		return nil
	}
	// A feature no answered message ever had says nothing (a new contact, a new language).
	known := feats[:0:0]
	for _, f := range feats {
		if m.Context[f] > 0 {
			known = append(known, f)
		}
	}
	// The hand-made intent table still applies to every feature.
	allFeats := feats
	feats = known
	turns := float64(m.Turns)
	if turns < float64(m.Pairs) {
		turns = float64(m.Pairs)
	}
	base := func(f string) float64 { return (float64(m.Context[f]) + 1) / (turns + 2) }
	// "Something else": every answered message no scored group answered.
	otherN := turns
	otherF := map[string]float64{}
	for _, f := range feats {
		otherF[f] = float64(m.Context[f])
	}
	type cand struct {
		g       *Group
		log     float64
		support float64
		conf    float64
		why     []reason
	}
	cands := make([]cand, 0, len(scored))
	for _, g := range scored {
		otherN -= float64(g.Pairs)
		prior := float64(g.Pairs)
		if g.Pinned {
			prior += pinnedPrior
		}
		if prior <= 0 {
			prior = 0.1
		}
		l := math.Log(prior)
		support := 0.0
		var why []reason
		if n := opt.PersonalUses[g.Norm]; n >= 2 {
			boost := math.Log1p(float64(n) / 2)
			l += boost
			why = append(why, reason{"often used with this person", boost})
		}
		if g.Pairs > 0 {
			why = append(why, reason{fmt.Sprintf("answered %d messages", g.Pairs), 0.1})
		}
		if g.Pinned {
			why = append(why, reason{"pinned", 0.05})
		}
		for _, f := range feats {
			otherF[f] -= float64(g.Features[f])
			pf := base(f)
			pcf := (float64(g.Features[f]) + mEst*pf) / (float64(g.Pairs) + mEst)
			v := temper * math.Log(pcf/pf)
			l += temper * math.Log(pcf)
			support += v
			if v > 0.2 {
				label := "often answers " + labelOf(f)
				if strings.HasPrefix(f, "who:") {
					label = "often used in this chat"
				}
				why = append(why, reason{label, v})
			}
		}
		for _, f := range allFeats {
			if fit := intentFit[f][g.Intent]; fit != 0 {
				l += wFit * fit
				support += wFit * fit
				if fit > 0 {
					why = append(why, reason{"fits " + labelOf(f), wFit * fit})
				}
			}
		}
		cands = append(cands, cand{g: g, log: l, support: support, why: why})
	}
	otherN = math.Max(otherN, otherFloor)
	lo := math.Log(otherN)
	for _, f := range feats {
		pf := base(f)
		of := math.Max(otherF[f], 0)
		lo += temper * math.Log((of+mEst*pf)/(otherN+mEst))
	}
	// Normalise in log space.
	mx := lo
	for _, c := range cands {
		mx = math.Max(mx, c.log)
	}
	sum := math.Exp(lo - mx)
	for _, c := range cands {
		sum += math.Exp(c.log - mx)
	}
	// The similar-message model's distribution, when given, blends in (suggested-replies.md
	// "Similar messages"); its evidence also counts as support.
	for i := range cands {
		c := &cands[i]
		c.conf = math.Exp(c.log-mx) / sum
		if opt.Similar != nil && opt.SimilarWeight > 0 {
			c.conf = (1-opt.SimilarWeight)*c.conf + opt.SimilarWeight*opt.Similar[c.g.Norm]
			if n := opt.SimilarCount[c.g.Norm]; n > 0 {
				noun := "messages"
				if n == 1 {
					noun = "message"
				}
				c.why = append(c.why, reason{fmt.Sprintf("you answered %d similar %s with this", n, noun), 0.15 + 0.05*float64(n)})
				if n >= MinSimilar {
					c.support = math.Max(c.support, opt.MinSupport)
				}
			}
		}
	}
	sort.SliceStable(cands, func(i, j int) bool {
		if cands[i].conf != cands[j].conf {
			return cands[i].conf > cands[j].conf
		}
		return cands[i].g.ID < cands[j].g.ID
	})
	// Diverse: one per intent; "other" replies only need to differ by group.
	var out []Suggestion
	shown := 0
	seen := map[string]bool{}
	for _, c := range cands {
		conf := c.conf
		if !opt.All && (conf < opt.MinConfidence || shown >= opt.Show) {
			break
		}
		hidden := conf < opt.MinConfidence || shown >= opt.Show || c.support < opt.MinSupport
		if hidden && !opt.All {
			continue
		}
		if c.g.Intent != IntentOther && c.g.Intent != "" {
			if seen[c.g.Intent] {
				continue
			}
			seen[c.g.Intent] = true
		}
		if !hidden {
			shown++
		}
		sort.SliceStable(c.why, func(i, j int) bool { return c.why[i].w > c.why[j].w })
		why := make([]string, 0, 3)
		for _, r := range c.why {
			if len(why) == 3 {
				break
			}
			why = append(why, r.text)
		}
		out = append(out, Suggestion{Text: c.g.Text, GroupID: c.g.ID, Norm: c.g.Norm, Intent: c.g.Intent,
			Confidence: math.Round(conf*1000) / 1000, Hidden: hidden, Supported: c.support >= opt.MinSupport, Support: c.support, Why: why})
		if opt.All && len(out) >= 10 {
			break
		}
	}
	return out
}
