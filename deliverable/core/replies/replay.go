package replies

import (
	"sort"
	"time"
)

// Calibration (suggested-replies.md "Confidence"): replay the user's history in time order. For
// each message he answered, rank with only what was learned before it, then learn it. A shown
// suggestion is a hit when its group is the group he actually replied with.

// CalibrationRow is one threshold's outcome.
type CalibrationRow struct {
	MinConfidence float64
	MinSupport    float64
	// Turns are the answered messages replayed; Shown those that got at least one suggestion.
	Turns int
	Shown int
	// Hits are shown turns where one suggestion was his reply; Chips counts every shown suggestion.
	Hits  int
	Chips int
	// Reachable are turns whose reply's group was a candidate at all (at any confidence), Top1 those
	// where it ranked first: the ceiling of any threshold.
	Reachable int
	Top1      int
	// IntentHits are shown turns where a suggestion had the intent of his reply (not "other").
	IntentHits int
}

// Precision is the share of shown turns where a suggestion matched his reply.
func (r CalibrationRow) Precision() float64 { return ratio(r.Hits, r.Shown) }

// Coverage is the share of answered messages that got a suggestion.
func (r CalibrationRow) Coverage() float64 { return ratio(r.Shown, r.Turns) }

// ChipsPerShown is the average number of suggestions when any shows.
func (r CalibrationRow) ChipsPerShown() float64 { return ratio(r.Chips, r.Shown) }

func ratio(a, b int) float64 {
	if b == 0 {
		return 0
	}
	return float64(a) / float64(b)
}

// Calibrate replays sent messages (from Walk, any order) at each pair of thresholds. warmup turns
// are learned before any is scored.
func Calibrate(sents []Sent, halfLife time.Duration, n, show int, mins, supports []float64, warmup int) []CalibrationRow {
	return CalibrateWith(sents, halfLife, n, show, mins, supports, warmup, nil, nil)
}

// Blend is how the similar-message model joins the replay: its embedder and the weights of the
// neighbours' vote and of the regression (their sum is the share they take from naive Bayes).
type Blend struct {
	KNN, Reg float64
}

// DefaultBlend is the blend the ranker uses, from the replay (suggested-replies.md "Similar
// messages").
var DefaultBlend = Blend{KNN: 0.5, Reg: 0}

// SimilarOptions blends the similar-message model into ranking options for one message.
func SimilarOptions(sim *Similar, bl Blend, vec Vector, contact string, feats []string, groups map[string]bool, opt Options) Options {
	w := bl.KNN + bl.Reg
	if sim == nil || w <= 0 || len(vec) == 0 {
		return opt
	}
	vote, count := sim.Vote(vec, contact, groups)
	var reg map[string]float64
	if bl.Reg > 0 {
		reg = sim.Regression(vec, feats, groups)
	}
	d := map[string]float64{}
	for g := range groups {
		d[g] = (bl.KNN*vote[g] + bl.Reg*reg[g]) / w
	}
	opt.Similar, opt.SimilarCount, opt.SimilarWeight = d, count, w
	return opt
}

// CalibrateWith is Calibrate with the similar-message model blended in (nil for naive Bayes alone),
// its vectors from emb (nil for the lexical ones).
func CalibrateWith(sents []Sent, halfLife time.Duration, n, show int, mins, supports []float64, warmup int, bl *Blend,
	emb Embedder) []CalibrationRow {
	sorted := append([]Sent(nil), sents...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].TS.Before(sorted[j].TS) })
	var rows []CalibrationRow
	for _, sup := range supports {
		for _, min := range mins {
			rows = append(rows, CalibrationRow{MinConfidence: min, MinSupport: sup})
		}
	}
	b := NewBank(halfLife, nil)
	if emb != nil {
		b.Similar = NewSimilarWith(emb)
	}
	turn := 0
	for _, s := range sorted {
		if s.Answered != nil {
			turn++
			if turn > warmup {
				m := b.Model()
				opt := Options{N: n, Show: 10, All: true}
				var vec Vector
				if bl != nil {
					vec = b.Similar.Embedder.Embed(s.AnsweredText)
					groups := map[string]bool{}
					for _, g := range m.Candidates(s.TS, n) {
						groups[g.Norm] = true
					}
					opt = SimilarOptions(b.Similar, *bl, vec, s.Contact, s.Answered, groups, opt)
				}
				ranked := m.RankFeatures(s.Answered, LangOf(s.Answered), "", s.TS, opt)
				actual, actualIntent := "", ""
				if Eligible(s.Text) {
					// The group he replied with, as the bank names it now.
					actual = b.peekGroup(s.Text)
					actualIntent = IntentOf(Key(s.Text), s.Text)
				}
				for i := range rows {
					r := &rows[i]
					r.Turns++
					for k, x := range ranked {
						if actual != "" && x.Norm == actual {
							r.Reachable++
							if k == 0 {
								r.Top1++
							}
						}
					}
					chips, hit, ihit := 0, false, false
					for _, x := range ranked {
						if chips >= show || x.Confidence < r.MinConfidence {
							break
						}
						if x.Support >= r.MinSupport {
							chips++
							if actual != "" && x.Norm == actual {
								hit = true
							}
							if actualIntent != "" && actualIntent != IntentOther && x.Intent == actualIntent {
								ihit = true
							}
						}
					}
					if chips > 0 {
						r.Shown++
						r.Chips += chips
						if hit {
							r.Hits++
						}
						if ihit {
							r.IntentHits++
						}
					}
				}
			}
		}
		b.Add(s)
	}
	return rows
}

// SetNeighbours changes how many neighbours vote and the least similarity that counts, for
// calibration runs; it answers the previous values.
func SetNeighbours(k int, minSim float64) (int, float64) {
	pk, pm := knnK, knnMinSim
	knnK, knnMinSim = k, minSim
	return pk, pm
}

// SetTuning changes the posterior's tuning, for calibration runs.
func SetTuning(m, t, w float64) { mEst, temper, wFit = m, t, w }

// peekGroup names the group a text would join, without adding it.
func (b *Bank) peekGroup(text string) string {
	key := Key(text)
	name := Canonical(key)
	if b.Groups[name] != nil {
		return name
	}
	for other := range b.Groups {
		if Close(name, other) {
			return other
		}
	}
	return name
}
