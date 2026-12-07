package replies

import (
	"fmt"
	"hash/fnv"
	"math"
	"sort"
	"strings"
	"time"
)

// The similar-message model (suggested-replies.md "Similar messages"): every message the user
// answered becomes a unit vector labelled with the reply group he answered it with, or "" for
// something else. An incoming message is ranked by its nearest answered messages (a vote) and by a
// small softmax regression trained online on the same vectors and the message's features; the two
// are blended with the naive-Bayes posterior. Vectors come from an Embedder: the built-in lexical
// one (hashed words and letter trigrams), or a sentence-embedding model's.

// Vector is a unit-length message vector.
type Vector []float32

// Embedder turns a message's text into a vector; nil when it has nothing to embed.
type Embedder interface {
	Name() string
	Dim() int
	Embed(text string) Vector
}

// Mix joins two embedders: its vector is both vectors side by side, scaled so that the
// similarity of two texts is Weight times the first one's plus (1 − Weight) times the second's.
// A text only one of them can embed keeps that one's part.
type Mix struct {
	A, B   Embedder
	Weight float64
}

func (x Mix) Name() string {
	return fmt.Sprintf("%s*%.2f+%s", x.A.Name(), x.Weight, x.B.Name())
}

func (x Mix) Embed(text string) Vector {
	a, b := x.A.Embed(text), x.B.Embed(text)
	if a == nil && b == nil {
		return nil
	}
	return mixVectors(a, b, x.Weight, x.A.Dim(), x.B.Dim())
}

func (x Mix) Dim() int { return x.A.Dim() + x.B.Dim() }

func (Lexical) Dim() int { return LexDim }

func mixVectors(a, b Vector, w float64, da, db int) Vector {
	out := make(Vector, da+db)
	wa, wb := float32(math.Sqrt(w)), float32(math.Sqrt(1-w))
	for i := 0; i < len(a) && i < da; i++ {
		out[i] = a[i] * wa
	}
	for i := 0; i < len(b) && i < db; i++ {
		out[da+i] = b[i] * wb
	}
	return out
}

// LexDim is the lexical vector's dimension.
const LexDim = 512

// Lexical is the built-in embedder: hashed folded words and letter trigrams, no model file.
type Lexical struct{}

func (Lexical) Name() string { return "lex1" }

// Embed hashes the folded words (weight 1) and the letter trigrams of each word (weight 0.5) into
// LexDim signed buckets and normalises the sum.
func (Lexical) Embed(text string) Vector {
	key := Key(text)
	if key == "" {
		return nil
	}
	v := make([]float64, LexDim)
	add := func(s string, w float64) {
		h := fnv.New32a()
		_, _ = h.Write([]byte(s))
		x := h.Sum32()
		sign := 1.0
		if x&1 == 1 {
			sign = -1
		}
		v[(x>>1)%LexDim] += sign * w
	}
	for _, w := range strings.Fields(key) {
		add("w:"+w, 1)
		r := []rune("^" + w + "$")
		for i := 0; i+3 <= len(r); i++ {
			add("t:"+string(r[i:i+3]), 0.5)
		}
	}
	return normalise(v)
}

func normalise(v []float64) Vector {
	var n float64
	for _, x := range v {
		n += x * x
	}
	if n == 0 {
		return nil
	}
	n = math.Sqrt(n)
	out := make(Vector, len(v))
	for i, x := range v {
		out[i] = float32(x / n)
	}
	return out
}

// Dot is the cosine similarity of two unit vectors (0 when either is missing or they differ in size).
func Dot(a, b Vector) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return 0
	}
	var s float32
	for i := range a {
		s += a[i] * b[i]
	}
	return float64(s)
}

// Example is one answered message: its vector, the group the user answered it with ("" for
// something else), when, the conversation's key and its features.
type Example struct {
	// NativeID is the user's sent message that answered it, so each counts once.
	NativeID string
	Vec      Vector
	Label    string
	TS       time.Time
	Contact  string
	Features []string
}

// Similar holds the answered messages and the online regression.
type Similar struct {
	// Embedder makes every vector it holds and compares; changing it needs a rebuild.
	Embedder Embedder
	Examples []Example
	seen     map[string]bool
	reg      *softmax
}

// NewSimilar answers an empty model.
func NewSimilar() *Similar { return NewSimilarWith(Lexical{}) }

// NewSimilarWith answers an empty model whose vectors come from emb.
func NewSimilarWith(emb Embedder) *Similar {
	return &Similar{Embedder: emb, reg: newSoftmax(), seen: map[string]bool{}}
}

// Add learns one answered message, once per native ID; it answers whether it was new. Add them
// oldest first: the regression learns in that order.
func (s *Similar) Add(e Example) bool {
	if len(e.Vec) == 0 || (e.NativeID != "" && s.seen[e.NativeID]) {
		return false
	}
	if e.NativeID != "" {
		s.seen[e.NativeID] = true
	}
	s.Examples = append(s.Examples, e)
	s.reg.learn(e)
	return true
}

// Len is how many answered messages it holds.
func (s *Similar) Len() int { return len(s.Examples) }

// Neighbour settings: how many neighbours vote, the least similarity that counts, and the weight
// of "something else" before any vote, so few votes stay humble.
var (
	knnK        = 12
	knnMinSim   = 0.25
	knnOtherPri = 1.0
	// sameChatW multiplies a neighbour from the same conversation.
	sameChatW = 1.5
)

// Vote is the neighbours' distribution over the labels in groups plus "" (something else), and how
// many similar answered messages each label had.
func (s *Similar) Vote(v Vector, contact string, groups map[string]bool) (map[string]float64, map[string]int) {
	dist := map[string]float64{"": knnOtherPri}
	count := map[string]int{}
	if len(v) == 0 || len(s.Examples) == 0 {
		return normaliseDist(dist), count
	}
	type nb struct {
		sim float64
		i   int
	}
	var top []nb
	for i, e := range s.Examples {
		if sim := Dot(v, e.Vec); sim >= knnMinSim {
			top = append(top, nb{sim, i})
		}
	}
	sort.Slice(top, func(a, b int) bool { return top[a].sim > top[b].sim })
	if len(top) > knnK {
		top = top[:knnK]
	}
	for _, n := range top {
		e := s.Examples[n.i]
		label := e.Label
		if !groups[label] {
			label = ""
		}
		w := n.sim * n.sim
		if contact != "" && e.Contact == contact {
			w *= sameChatW
		}
		dist[label] += w
		if label != "" {
			count[label]++
		}
	}
	return normaliseDist(dist), count
}

// Regression answers the online regression's distribution over the labels in groups plus "".
func (s *Similar) Regression(v Vector, feats []string, groups map[string]bool) map[string]float64 {
	return s.reg.predict(v, feats, groups)
}

func normaliseDist(d map[string]float64) map[string]float64 {
	var sum float64
	for _, x := range d {
		sum += x
	}
	for k := range d {
		d[k] /= sum
	}
	return d
}

// softmax is a multinomial logistic regression over the vector and the hashed features, trained
// by one SGD step per answered message, with L2 decay. Classes appear as groups are first used.
type softmax struct {
	w  map[string][]float64
	lr float64
	l2 float64
	// vdim is the vectors' size, set by the first one learned; dim adds the features and a bias.
	vdim, dim int
}

const featBuckets = 128

func newSoftmax() *softmax {
	return &softmax{w: map[string][]float64{}, lr: 0.5, l2: 1e-3}
}

func (m *softmax) input(v Vector, feats []string) []float64 {
	if m.dim == 0 {
		m.vdim = len(v)
		m.dim = m.vdim + featBuckets + 1
		m.w[""] = make([]float64, m.dim)
	}
	x := make([]float64, m.dim)
	for i := 0; i < len(v) && i < m.vdim; i++ {
		x[i] = float64(v[i])
	}
	for _, f := range feats {
		h := fnv.New32a()
		_, _ = h.Write([]byte(f))
		x[m.vdim+int(h.Sum32()%featBuckets)] += 0.3
	}
	x[m.dim-1] = 1
	return x
}

func (m *softmax) scores(x []float64, labels []string) []float64 {
	out := make([]float64, len(labels))
	mx := math.Inf(-1)
	for i, l := range labels {
		w := m.w[l]
		if w == nil {
			out[i] = -1
		} else {
			var s float64
			for j, xj := range x {
				s += w[j] * xj
			}
			out[i] = s
		}
		mx = math.Max(mx, out[i])
	}
	var sum float64
	for i := range out {
		out[i] = math.Exp(out[i] - mx)
		sum += out[i]
	}
	for i := range out {
		out[i] /= sum
	}
	return out
}

func (m *softmax) learn(e Example) {
	x := m.input(e.Vec, e.Features)
	if m.w[e.Label] == nil {
		m.w[e.Label] = make([]float64, m.dim)
	}
	labels := make([]string, 0, len(m.w))
	for l := range m.w {
		labels = append(labels, l)
	}
	sort.Strings(labels)
	p := m.scores(x, labels)
	for i, l := range labels {
		g := p[i]
		if l == e.Label {
			g -= 1
		}
		w := m.w[l]
		for j, xj := range x {
			w[j] -= m.lr * (g*xj + m.l2*w[j])
		}
	}
}

func (m *softmax) predict(v Vector, feats []string, groups map[string]bool) map[string]float64 {
	labels := []string{""}
	for g := range groups {
		if g != "" {
			labels = append(labels, g)
		}
	}
	sort.Strings(labels[1:])
	p := m.scores(m.input(v, feats), labels)
	out := map[string]float64{}
	for i, l := range labels {
		out[l] = p[i]
	}
	return out
}
