package replies

import (
	"errors"
	"sort"
	"strings"
	"time"
)

// Variant is one exact form of a group the user sent.
type Variant struct {
	Uses   int
	LastTS time.Time
}

// BankGroup is a group with everything the bank keeps about it.
type BankGroup struct {
	Group
	// PinText is the pinned phrase as the user typed it.
	PinText  string
	Variants map[string]*Variant
	Langs    map[string]int
	// Dirty marks a group changed since it was saved.
	Dirty bool
}

// Use is one counted sent message: its group and time.
type Use struct {
	Norm string
	TS   time.Time
}

// Sent is one message the user sent, as the bank reads it.
type Sent struct {
	NativeID string
	Text     string
	TS       time.Time
	// Contact is the conversation's stable key.
	Contact string
	// Answered lists the features of the message it answered, or nil when it answered none.
	Answered []string
	// AnsweredText is the text of the message it answered, in memory only, for its vector.
	AnsweredText string
}

// Bank is the reply bank in memory (suggested-replies.md "The reply bank").
type Bank struct {
	HalfLife time.Duration
	Groups   map[string]*BankGroup
	// Uses holds each counted message by native ID, so a message counts once.
	Uses    map[string]Use
	grouper *Grouper
	// Turns counts every message the user answered, whatever the reply, and Context their features
	// (Model.Turns, Model.Context). ContextDirty holds the keys changed since the last save ("" is
	// Turns).
	Turns        int
	Context      map[string]int
	ContextDirty map[string]bool
	turnsSeen    map[string]bool
	// Similar holds the answered messages' vectors (suggested-replies.md "Similar messages"), and
	// NewExamples the ones added since the last save.
	Similar     *Similar
	NewExamples []Example
}

// NewBank starts an empty bank, or one holding the given groups.
func NewBank(halfLife time.Duration, groups []*BankGroup) *Bank {
	b := &Bank{HalfLife: halfLife, Groups: map[string]*BankGroup{}, Uses: map[string]Use{}, grouper: NewGrouper(nil),
		Context: map[string]int{}, ContextDirty: map[string]bool{}, turnsSeen: map[string]bool{}, Similar: NewSimilar()}
	for _, g := range groups {
		b.put(g)
	}
	return b
}

func (b *Bank) put(g *BankGroup) {
	if g.Variants == nil {
		g.Variants = map[string]*Variant{}
	}
	if g.Langs == nil {
		g.Langs = map[string]int{}
	}
	if g.Features == nil {
		g.Features = map[string]int{}
	}
	if g.Contacts == nil {
		g.Contacts = map[string]int{}
	}
	b.Groups[g.Norm] = g
	b.grouper.Add(g.Norm)
}

// Curated is a fresh bank holding only the groups the user curated (pinned or deleted), with their
// counts cleared: the start of a rebuild.
func (b *Bank) Curated() *Bank {
	var keep []*BankGroup
	for _, g := range b.Groups {
		if !g.Pinned && !g.Suppressed {
			continue
		}
		c := &BankGroup{Group: Group{ID: g.ID, Norm: g.Norm, Pinned: g.Pinned, Suppressed: g.Suppressed}, PinText: g.PinText}
		keep = append(keep, c)
	}
	sort.Slice(keep, func(i, j int) bool { return keep[i].Norm < keep[j].Norm })
	nb := NewBank(b.HalfLife, keep)
	for _, g := range nb.Groups {
		nb.Refresh(g)
	}
	return nb
}

// Add counts one sent message, and answers its group, or nil when it is not eligible or already
// counted.
func (b *Bank) Add(s Sent) *BankGroup {
	text := strings.TrimSpace(s.Text)
	if s.NativeID == "" {
		return nil
	}
	// Every answered message is a turn, whatever the reply: the baseline of the ranker.
	turn := false
	if _, counted := b.Uses[s.NativeID]; s.Answered != nil && !counted && !b.turnsSeen[s.NativeID] {
		turn = true
		b.turnsSeen[s.NativeID] = true
		b.Turns++
		b.ContextDirty[""] = true
		for _, f := range s.Answered {
			b.Context[f]++
			b.ContextDirty[f] = true
		}
	}
	if !Eligible(text) {
		if turn {
			b.addExample(s, "")
		}
		return nil
	}
	if _, done := b.Uses[s.NativeID]; done {
		return nil
	}
	name, _ := b.grouper.Assign(Key(text))
	if turn {
		defer b.addExample(s, name)
	}
	g := b.Groups[name]
	if g == nil {
		g = &BankGroup{Group: Group{Norm: name}}
		b.put(g)
	}
	g.Uses++
	g.Score, g.ScoreTS = AddUse(g.Score, g.ScoreTS, s.TS, b.HalfLife)
	if s.TS.After(g.LastTS) {
		g.LastTS = s.TS
	}
	v := g.Variants[text]
	if v == nil {
		v = &Variant{}
		g.Variants[text] = v
	}
	v.Uses++
	if s.TS.After(v.LastTS) {
		v.LastTS = s.TS
	}
	if l := DetectLang(text); l != "" {
		g.Langs[l]++
	}
	if s.Contact != "" {
		g.Contacts[s.Contact]++
	}
	if s.Answered != nil {
		g.Pairs++
		for _, f := range s.Answered {
			g.Features[f]++
		}
	}
	b.Uses[s.NativeID] = Use{Norm: name, TS: s.TS}
	b.Refresh(g)
	return g
}

// addExample learns the message a sent message answered, labelled with its group ("" for
// something else), into the similar-message model.
func (b *Bank) addExample(s Sent, label string) {
	vec := b.Similar.Embedder.Embed(s.AnsweredText)
	if len(vec) == 0 {
		return
	}
	e := Example{NativeID: s.NativeID, Vec: vec, Label: label, TS: s.TS, Contact: s.Contact, Features: s.Answered}
	if b.Similar.Add(e) {
		b.NewExamples = append(b.NewExamples, e)
	}
}

// Refresh recomputes a group's display form, intent and language.
func (b *Bank) Refresh(g *BankGroup) {
	g.Dirty = true
	display, best := "", -1
	var bestTS time.Time
	for t, v := range g.Variants {
		if v.Uses > best || (v.Uses == best && (v.LastTS.After(bestTS) || (v.LastTS.Equal(bestTS) && t < display))) {
			display, best, bestTS = t, v.Uses, v.LastTS
		}
	}
	if g.Pinned && g.PinText != "" {
		display = g.PinText
	}
	if display == "" {
		display = g.Norm
	}
	g.Text = display
	g.Intent = IntentOf(g.Norm, display)
	if l, ok := LangOfSynonym(g.Norm); ok {
		g.Lang = l
		return
	}
	langs := map[string]int{}
	for l, n := range g.Langs {
		if l == "cs" {
			l = "sk"
		}
		langs[l] += n
	}
	if len(g.Langs) == 0 && display != "" {
		if l := DetectLang(display); l != "" {
			langs[l]++
		}
	}
	g.Lang, best = "", 0
	for _, l := range []string{"sk", "en", "de", "ru", "uk", "mn"} {
		if langs[l] > best {
			g.Lang, best = l, langs[l]
		}
	}
}

// ByID finds a group by its ID.
func (b *Bank) ByID(id int64) *BankGroup {
	for _, g := range b.Groups {
		if g.ID == id {
			return g
		}
	}
	return nil
}

// ErrEmptyPhrase is a pinned phrase with nothing in it.
var ErrEmptyPhrase = errors.New("the phrase is empty")

// Pin adds a phrase the user typed as a pinned reply, into its group. It restores a deleted group.
func (b *Bank) Pin(text string) (*BankGroup, error) {
	text = strings.TrimSpace(text)
	key := Key(text)
	if key == "" {
		return nil, ErrEmptyPhrase
	}
	name, _ := b.grouper.Assign(key)
	g := b.Groups[name]
	if g == nil {
		g = &BankGroup{Group: Group{Norm: name}}
		b.put(g)
	}
	g.Pinned, g.PinText, g.Suppressed = true, text, false
	b.Refresh(g)
	return g, nil
}

// Unpin turns a pinned reply back into a learned group; it answers whether the group is gone
// (it had no uses).
func (b *Bank) Unpin(g *BankGroup) bool {
	g.Pinned, g.PinText = false, ""
	if g.Uses == 0 && !g.Suppressed {
		delete(b.Groups, g.Norm)
		return true
	}
	b.Refresh(g)
	return false
}

// SetSuppressed deletes (suppresses) or restores a group.
func (b *Bank) SetSuppressed(g *BankGroup, on bool) {
	g.Suppressed = on
	if on {
		g.Pinned, g.PinText = false, ""
	}
	b.Refresh(g)
}

// Recompute recounts every score from the uses, for a new half-life.
func (b *Bank) Recompute(halfLife time.Duration) {
	b.HalfLife = halfLife
	uses := make([]Use, 0, len(b.Uses))
	for _, u := range b.Uses {
		uses = append(uses, u)
	}
	sort.Slice(uses, func(i, j int) bool { return uses[i].TS.Before(uses[j].TS) })
	for _, g := range b.Groups {
		g.Score, g.ScoreTS = 0, time.Time{}
		g.Dirty = true
	}
	for _, u := range uses {
		if g := b.Groups[u.Norm]; g != nil {
			g.Score, g.ScoreTS = AddUse(g.Score, g.ScoreTS, u.TS, halfLife)
		}
	}
}

// Model is the bank as the ranker sees it.
func (b *Bank) Model() *Model {
	groups := make([]*Group, 0, len(b.Groups))
	for _, g := range b.Groups {
		groups = append(groups, &g.Group)
	}
	sort.Slice(groups, func(i, j int) bool { return groups[i].Norm < groups[j].Norm })
	m := NewModel(groups, b.HalfLife, b.Turns, b.Context)
	m.Similar = b.Similar
	return m
}
