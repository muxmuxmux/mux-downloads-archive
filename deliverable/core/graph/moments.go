package graph

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// Moments (graph.md "Moments"): dated facts shown where the person already is, read from Graph
// when a view is drawn.

// Moment is one moment of one person.
type Moment struct {
	PersonID int64  `json:"person_id"`
	Key      string `json:"key"`
	Kind     string `json:"kind"`
	TS       int64  `json:"ts"`
	// Line is the moment in one line: "Birthday today · turns 38".
	Line   string     `json:"line"`
	Source string     `json:"source"`
	Why    []Evidence `json:"why"`
	// Lift is true for the two kinds that lift an inbox row: today's birthday and in town.
	Lift bool `json:"lift"`
	// PointerURL opens the network's own app, for a pointer.
	PointerURL string `json:"pointer_url,omitempty"`
	// Actions on the moment: dismiss, and confirm and reject for an inferred fact.
	Actions []string `json:"actions"`
	// ConversationID opens the item a fact came from (an email, a message), when it has one.
	ConversationID int64 `json:"conversation_id,omitempty"`
}

// MomentSource produces moments for a day, so later sources (text, email pointers, Nearby) add
// their own without touching the hub or the person view.
type MomentSource func(ctx context.Context, g *Graph, day0 time.Time, hidden map[string]bool) ([]Moment, error)

var (
	momentSourcesMu sync.Mutex
	momentSources   []MomentSource
)

// RegisterMoments adds a moment source.
func RegisterMoments(f MomentSource) {
	momentSourcesMu.Lock()
	momentSources = append(momentSources, f)
	momentSourcesMu.Unlock()
}

type momentCache struct {
	at      time.Time
	day     string
	gen     int64
	moments []Moment
}

var momentTTL = time.Minute

// dropMoments invalidates the moment cache. It takes no lock, so any writer may call it.
func (g *Graph) dropMoments() { g.gen.Add(1) }

// AllMoments are every person's moments of today and recent days (cached for a minute, since the
// hub asks on every refresh). Empty while Graph is off or paused.
func (g *Graph) AllMoments(ctx context.Context) ([]Moment, error) {
	if g.State() != StateOn {
		return []Moment{}, nil
	}
	loc := g.loc()
	now := g.now().In(loc)
	day0 := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	g.momentMu.Lock()
	defer g.momentMu.Unlock()
	gen := g.gen.Load()
	if c := g.moments; c != nil && c.gen == gen && c.day == day0.Format(time.DateOnly) && now.Sub(c.at) < momentTTL && !now.Before(c.at) {
		return c.moments, nil
	}
	hidden, err := g.hiddenAnchors(ctx)
	if err != nil {
		return nil, err
	}
	states, err := g.signalStates(ctx)
	if err != nil {
		return nil, err
	}
	out := []Moment{}
	if g.SourceOn(ctx, SourceContacts) {
		cards, err := g.dateCards(ctx, day0, hidden)
		if err != nil {
			return nil, err
		}
		for _, c := range cards {
			if c.Day != day0.Format(time.DateOnly) || c.Person == nil {
				continue
			}
			line := strings.Replace(c.Line, "Birthday", "Birthday today", 1)
			if c.Kind != KindBirthday {
				line += " today"
			}
			out = append(out, Moment{PersonID: c.Person.ID, Key: c.Key, Kind: c.Kind, TS: c.TS, Line: line, Source: c.Source,
				Why: c.Why, Lift: c.Kind == KindBirthday, Actions: []string{"dismiss"}})
		}
	}
	momentSourcesMu.Lock()
	srcs := append([]MomentSource(nil), momentSources...)
	momentSourcesMu.Unlock()
	for _, f := range srcs {
		ms, err := f(ctx, g, day0, hidden)
		if err != nil {
			return nil, err
		}
		out = append(out, ms...)
	}
	nowMS := now.UnixMilli()
	kept := out[:0]
	for _, m := range out {
		if s, ok := states[m.Key]; ok && s.hides(nowMS, 0) {
			continue
		}
		if m.Why == nil {
			m.Why = []Evidence{}
		}
		if m.Actions == nil {
			m.Actions = []string{"dismiss"}
		}
		kept = append(kept, m)
	}
	sort.SliceStable(kept, func(i, j int) bool { return kept[i].TS < kept[j].TS })
	g.moments = &momentCache{at: now, day: day0.Format(time.DateOnly), gen: gen, moments: kept}
	return kept, nil
}

// PersonMoments are one person's moments, oldest first, for the person view: today's, and every
// fact from text and pointers at its time.
func (g *Graph) PersonMoments(ctx context.Context, personID int64) ([]Moment, error) {
	all, err := g.AllMoments(ctx)
	if err != nil {
		return nil, err
	}
	out := []Moment{}
	seen := map[string]bool{}
	for _, m := range all {
		if m.PersonID == personID {
			out = append(out, m)
			seen[m.Key] = true
		}
	}
	ps, err := g.loadPeople(ctx, []int64{personID}, nil)
	if err != nil || ps.byID[personID] == nil {
		return out, err
	}
	hidden, err := g.hiddenAnchors(ctx)
	if err != nil {
		return nil, err
	}
	states, err := g.signalStates(ctx)
	if err != nil {
		return nil, err
	}
	older, err := g.factMoments(ctx, 0, ps.byID[personID].anchors, hidden)
	if err != nil {
		return nil, err
	}
	nowMS := g.now().UnixMilli()
	for _, m := range older {
		if s, ok := states[m.Key]; (ok && s.hides(nowMS, 0)) || seen[m.Key] {
			continue
		}
		out = append(out, m)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].TS < out[j].TS })
	return out, nil
}

// Decoration is one person's mark in the hub (graph.md "Inbox lifts and the Moments filter").
type Decoration struct {
	PersonID int64  `json:"person_id"`
	Line     string `json:"line"`
	Kind     string `json:"kind"`
	// Lift moves the person's row up, at most once per person per day.
	Lift bool `json:"lift"`
}

// Decorate is the hub's moments: one per person, a lifting one first.
func (g *Graph) Decorate(ctx context.Context) ([]Decoration, error) {
	all, err := g.AllMoments(ctx)
	if err != nil {
		return nil, err
	}
	best := map[int64]Moment{}
	var order []int64
	week := g.now().AddDate(0, 0, -7).UnixMilli()
	for _, m := range all {
		if !m.Lift && m.TS < week {
			continue // a fact's line shows on the row for 7 days
		}
		cur, ok := best[m.PersonID]
		if !ok {
			order = append(order, m.PersonID)
		}
		if !ok || (m.Lift && !cur.Lift) || (m.Lift == cur.Lift && m.TS > cur.TS) {
			best[m.PersonID] = m
		}
	}
	out := make([]Decoration, 0, len(order))
	for _, id := range order {
		m := best[id]
		out = append(out, Decoration{PersonID: id, Line: m.Line, Kind: m.Kind, Lift: m.Lift})
	}
	return out, nil
}

// ReconnectScreen is the Reconnect screen (graph.md "The Reconnect screen").
type ReconnectScreen struct {
	State   string `json:"state"`
	Fading  []Card `json:"fading"`
	Waiting []Card `json:"waiting"`
	Starred []Card `json:"starred"`
}

// waitingWindow is how recent an unanswered message must be for Waiting on you.
const waitingWindow = 30 * 24 * time.Hour

// Reconnect builds the Reconnect screen.
func (g *Graph) Reconnect(ctx context.Context) (*ReconnectScreen, error) {
	res := &ReconnectScreen{State: g.State(), Fading: []Card{}, Waiting: []Card{}, Starred: []Card{}}
	if res.State != StateOn || !g.SourceOn(ctx, SourceHistory) {
		return res, nil
	}
	loc := g.loc()
	now := g.now().In(loc)
	day0 := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	hidden, err := g.hiddenAnchors(ctx)
	if err != nil {
		return nil, err
	}
	states, err := g.signalStates(ctx)
	if err != nil {
		return nil, err
	}
	excluded := g.DiscoveryHidden(ctx)
	cands, all, keeps, err := g.reconnectCandidates(ctx, now, hidden, states, excluded)
	if err != nil {
		return nil, err
	}
	sort.SliceStable(cands, func(i, j int) bool { return cands[i].r.LastTS < cands[j].r.LastTS })
	for _, c := range cands {
		res.Fading = append(res.Fading, reconnectCard(c, now, day0, nil))
	}
	// Waiting on you: their last message, in the last 30 days, unanswered.
	var waitIDs []int64
	for id, r := range all {
		if !excluded[id] && r.LastFromThem && now.Sub(time.UnixMilli(r.LastTS)) <= waitingWindow {
			waitIDs = append(waitIDs, id)
		}
	}
	// Starred: everyone starred.
	var starAnchors []string
	for a, k := range keeps {
		if k.Starred {
			starAnchors = append(starAnchors, a)
		}
	}
	starIDs := g.personsOfAnchors(ctx, starAnchors)
	ps, err := g.loadPeople(ctx, append(append([]int64{}, waitIDs...), starIDs...), nil)
	if err != nil {
		return nil, err
	}
	sort.Slice(waitIDs, func(i, j int) bool { return all[waitIDs[i]].LastTS > all[waitIDs[j]].LastTS })
	for _, id := range waitIDs {
		p := ps.byID[id]
		if !p.shown(hidden) {
			continue
		}
		last := time.UnixMilli(all[id].LastTS).In(loc)
		res.Waiting = append(res.Waiting, Card{Key: "waiting:" + p.anchor(), Kind: "waiting", TS: all[id].LastTS, Person: p,
			Title: p.Name, Line: fmt.Sprintf("Their message from %d %s is unanswered", last.Day(), last.Month().String()[:3]),
			Source: "From your message history", Why: []Evidence{{Source: SourceHistory, Label: "Your message history", TS: all[id].LastTS}},
			Actions: []string{"message"}})
	}
	for _, id := range starIDs {
		p := ps.byID[id]
		if !p.shown(hidden) {
			continue
		}
		k := keepOf(p, keeps)
		if !k.Starred {
			continue
		}
		line := "Keep in touch: automatic"
		switch {
		case k.CadenceDays > 0:
			line = "Keep in touch " + every(time.Duration(k.CadenceDays)*24*time.Hour)
		case k.CadenceDays < 0:
			line = "Keep in touch: never"
		}
		card := Card{Key: "starred:" + p.anchor(), Kind: "starred", Person: p, Title: p.Name, Line: line,
			Source: "You starred them", Why: []Evidence{{Source: "user", Label: "You starred them"}}, Actions: []string{"message"}}
		if r := all[id]; r != nil {
			card.TS = r.LastTS
			card.Detail = "Last talked " + span(now.Sub(time.UnixMilli(r.LastTS))) + " ago"
		}
		res.Starred = append(res.Starred, card)
	}
	sort.SliceStable(res.Starred, func(i, j int) bool { return res.Starred[i].Title < res.Starred[j].Title })
	return res, nil
}

// Birthday notifications (graph.md "Birthday notifications").

const (
	notifyHour = 9
	notifyLast = 21
)

// NotifyBirthdays reports whether Notify me of birthdays is on (off by default).
func (g *Graph) NotifyBirthdays(ctx context.Context) bool {
	db, err := g.conn(false)
	if err != nil {
		return false
	}
	v, _ := metaGet(ctx, db, "notify/birthdays")
	return v != "off" // on by default (graph.md "Notifications")
}

// NotifyInTown reports whether Notify me when someone is in town is on (on by default).
func (g *Graph) NotifyInTown(ctx context.Context) bool {
	db, err := g.conn(false)
	if err != nil {
		return false
	}
	v, _ := metaGet(ctx, db, "notify/in_town")
	return v != "off"
}

// SetNotifyInTown sets Notify me when someone is in town.
func (g *Graph) SetNotifyInTown(ctx context.Context, on bool) error {
	db, err := g.conn(false)
	if err != nil {
		return err
	}
	v := "off"
	if on {
		v = "on"
	}
	return metaSet(ctx, db, "notify/in_town", v)
}

// SetNotifyBirthdays sets Notify me of birthdays.
func (g *Graph) SetNotifyBirthdays(ctx context.Context, on bool) error {
	db, err := g.conn(false)
	if err != nil {
		return err
	}
	v := "off"
	if on {
		v = "on"
	}
	return metaSet(ctx, db, "notify/birthdays", v)
}

// NextNotifyDue is when the birthday notification is next due, 0 for never.
func (g *Graph) NextNotifyDue(ctx context.Context) int64 {
	if g.State() != StateOn || (!g.NotifyBirthdays(ctx) && !g.NotifyInTown(ctx)) {
		return 0
	}
	db, err := g.conn(true)
	if err != nil {
		return 0
	}
	loc := g.loc()
	now := g.now().In(loc)
	at := time.Date(now.Year(), now.Month(), now.Day(), notifyHour, 0, 0, 0, loc)
	if done, _ := metaGet(ctx, db, "notify/day"); done == now.Format(time.DateOnly) || now.Hour() >= notifyLast {
		at = at.AddDate(0, 0, 1)
	}
	// Wake the phone only for a day with something to announce, so Graph never pulls the core's
	// next timer forward for nothing.
	if !g.hasNoticeOn(ctx, at) {
		return 0
	}
	return at.UnixMilli()
}

type noticeCache struct {
	gen  int64
	days map[string]bool
}

// hasNoticeOn reports whether a day has a birthday (or, today, a visitor) to announce, cached
// until Graph's data changes.
func (g *Graph) hasNoticeOn(ctx context.Context, day time.Time) bool {
	key := day.Format(time.DateOnly)
	gen := g.gen.Load()
	g.noticeMu.Lock()
	if c := g.notices; c != nil && c.gen == gen {
		if v, ok := c.days[key]; ok {
			g.noticeMu.Unlock()
			return v
		}
	}
	g.noticeMu.Unlock()
	loc := g.loc()
	now := g.now().In(loc)
	day0 := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	found := false
	if g.NotifyBirthdays(ctx) {
		if hidden, err := g.hiddenAnchors(ctx); err == nil {
			if cards, err := g.dateCards(ctx, day0, hidden); err == nil {
				for _, c := range cards {
					if c.Kind == KindBirthday && c.Day == key {
						found = true
						break
					}
				}
			}
		}
	}
	if !found && g.NotifyInTown(ctx) && key == day0.Format(time.DateOnly) {
		if ms, err := g.AllMoments(ctx); err == nil {
			for _, m := range ms {
				if m.Kind == KindInTown {
					found = true
					break
				}
			}
		}
	}
	g.noticeMu.Lock()
	if g.notices == nil || g.notices.gen != gen {
		g.notices = &noticeCache{gen: gen, days: map[string]bool{}}
	}
	g.notices.days[key] = found
	g.noticeMu.Unlock()
	return found
}

// BirthdayNotice is one birthday to announce.
type BirthdayNotice struct {
	Key string `json:"key"`
	// Kind is birthday or in_town.
	Kind     string `json:"kind"`
	PersonID int64  `json:"person_id"`
	Name     string `json:"name"`
	Avatar   string `json:"avatar,omitempty"`
	Text     string `json:"text"`
}

// DueBirthdays returns today's birthdays to announce once it is notification time, and marks the
// day done; nil otherwise.
func (g *Graph) DueBirthdays(ctx context.Context) ([]BirthdayNotice, error) {
	out, day, err := g.PendingBirthdays(ctx)
	if err != nil || day == "" {
		return nil, err
	}
	return out, g.MarkBirthdaysDone(ctx, day)
}

// PendingBirthdays returns today's birthdays to announce once it is notification time and the day
// (its date) they are for; "" when nothing is due. The caller announces them and then marks the day
// with MarkBirthdaysDone, so a stop in between announces them again rather than never.
func (g *Graph) PendingBirthdays(ctx context.Context) ([]BirthdayNotice, string, error) {
	birthdays, inTown := g.NotifyBirthdays(ctx), g.NotifyInTown(ctx)
	if g.State() != StateOn || (!birthdays && !inTown) {
		return nil, "", nil
	}
	db, err := g.conn(true)
	if err != nil {
		return nil, "", nil
	}
	loc := g.loc()
	now := g.now().In(loc)
	today := now.Format(time.DateOnly)
	if now.Hour() < notifyHour || now.Hour() >= notifyLast {
		return nil, "", nil
	}
	if done, _ := metaGet(ctx, db, "notify/day"); done == today {
		return nil, "", nil
	}
	moments, err := g.AllMoments(ctx)
	if err != nil {
		return nil, "", err
	}
	var out []BirthdayNotice
	ps := map[string]bool{}
	for _, m := range moments {
		want := (m.Kind == KindBirthday && birthdays) || (m.Kind == KindInTown && inTown)
		key := fmt.Sprint(m.Kind, m.PersonID)
		if !want || ps[key] {
			continue
		}
		ps[key] = true
		pp, err := g.loadPeople(ctx, []int64{m.PersonID}, nil)
		if err != nil || pp.byID[m.PersonID] == nil {
			continue
		}
		p := pp.byID[m.PersonID]
		text := strings.Replace(m.Line, "Birthday today", p.Name+"'s birthday", 1)
		if m.Kind == KindInTown {
			text = p.Name + " is " + strings.Replace(strings.ToLower(m.Line[:1])+m.Line[1:], "in ", "in ", 1)
		}
		out = append(out, BirthdayNotice{Key: m.Key, Kind: m.Kind, PersonID: p.ID, Name: p.Name, Avatar: p.Avatar, Text: text})
	}
	return out, today, nil
}

// MarkBirthdaysDone records that day's birthdays as announced.
func (g *Graph) MarkBirthdaysDone(ctx context.Context, day string) error {
	db, err := g.conn(true)
	if err != nil {
		return err
	}
	return metaSet(ctx, db, "notify/day", day)
}
