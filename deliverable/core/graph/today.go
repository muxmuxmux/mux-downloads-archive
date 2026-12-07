package graph

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"most/core/graph/geo"
)

// Today (graph.md "Today"): day sections for the coming week, then Reconnect.

// Days is how far ahead Today looks: today and the 7 days after it.
const Days = 7

// Card is one card of Today.
type Card struct {
	// Key is the card's stable signal key, which actions name.
	Key  string `json:"key"`
	Kind string `json:"kind"`
	// Day is the local day the card is about, YYYY-MM-DD.
	Day string `json:"day"`
	// TS is when it happens (an event's start, a birthday's midnight).
	TS int64 `json:"ts"`
	// Person is who the card is about; People lists an event's people.
	Person *Person  `json:"person,omitempty"`
	People []Person `json:"people,omitempty"`
	Title  string   `json:"title"`
	// Line says what is happening in one line; Detail adds a reason or a place.
	Line   string `json:"line"`
	Detail string `json:"detail,omitempty"`
	// Source names where it came from, in small type.
	Source string     `json:"source"`
	Why    []Evidence `json:"why"`
	// Actions are the card's actions: message, open, dismiss, snooze, fine, hide_person.
	Actions []string `json:"actions"`
	// New is true until the card is seen.
	New bool `json:"new"`
	// An event's thread, for Open.
	ConversationID int64  `json:"conversation_id,omitempty"`
	ThreadKind     string `json:"thread_kind,omitempty"`
	ThreadPersonID int64  `json:"thread_person_id,omitempty"`
	// LastTS is a Reconnect card's last conversation, passed back with "fine".
	LastTS int64 `json:"last_ts,omitempty"`
	// PointerURL opens the network's own app, for a pointer.
	PointerURL string `json:"pointer_url,omitempty"`
}

// Section is one day (or Reconnect).
type Section struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Day   string `json:"day,omitempty"`
	Cards []Card `json:"cards"`
}

// Feed is the whole Today screen.
type Feed struct {
	State    string    `json:"state"`
	Sections []Section `json:"sections"`
	// Unseen is the number of cards not seen yet (the rail's dot).
	Unseen int `json:"unseen"`
}

// Today builds the feed. While Graph is off or paused it is empty with that state.
func (g *Graph) Today(ctx context.Context) (*Feed, error) {
	state := g.State()
	feed := &Feed{State: state, Sections: []Section{}}
	if state != StateOn {
		return feed, nil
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
	nowMS := now.UnixMilli()
	days := make([][]Card, Days+1)
	birthdaySoon := map[int64]time.Time{}

	if g.SourceOn(ctx, SourceContacts) {
		cards, err := g.dateCards(ctx, day0, hidden)
		if err != nil {
			return nil, err
		}
		for _, c := range cards {
			if s, ok := states[c.Key]; ok && s.hides(nowMS, 0) {
				continue
			}
			off := dayOffset(day0, c.TS, loc)
			days[off] = append(days[off], c)
			if c.Kind == KindBirthday {
				birthdaySoon[c.Person.ID] = time.UnixMilli(c.TS).In(loc)
			}
		}
	}
	if g.SourceOn(ctx, SourceCalendar) {
		cards, err := g.eventCards(ctx, day0, now, hidden)
		if err != nil {
			return nil, err
		}
		for _, c := range cards {
			if s, ok := states[c.Key]; ok && s.hides(nowMS, 0) {
				continue
			}
			off := dayOffset(day0, c.TS, loc)
			if off < 0 {
				off = 0 // started before today and still on
			}
			days[off] = append(days[off], c)
		}
	}
	if feedCards, err := g.feedEventCards(ctx, day0, hidden); err != nil {
		return nil, err
	} else {
		for _, c := range feedCards {
			if s, ok := states[c.Key]; ok && s.hides(nowMS, 0) {
				continue
			}
			off := dayOffset(day0, c.TS, loc)
			if off >= 0 {
				days[off] = append(days[off], c)
			}
		}
	}
	if g.SourceOn(ctx, SourceNearby) {
		inTown, trips, err := g.nearbyCards(ctx, day0, now, hidden)
		if err != nil {
			return nil, err
		}
		for _, c := range append(inTown, trips...) {
			if s, ok := states[c.Key]; ok && s.hides(nowMS, 0) {
				continue
			}
			off := dayOffset(day0, c.TS, loc)
			if off < 0 {
				off = 0
			}
			days[off] = append(days[off], c)
		}
	}
	for off, list := range days {
		list = visibleDiscoveryCards(list, excluded)
		if len(list) == 0 {
			continue
		}
		sort.SliceStable(list, func(i, j int) bool {
			if kindOrder(list[i].Kind) != kindOrder(list[j].Kind) {
				return kindOrder(list[i].Kind) < kindOrder(list[j].Kind)
			}
			if list[i].TS != list[j].TS {
				return list[i].TS < list[j].TS
			}
			return list[i].Title < list[j].Title
		})
		d := day0.AddDate(0, 0, off)
		feed.Sections = append(feed.Sections, Section{ID: "day:" + d.Format(time.DateOnly), Title: dayTitle(off, d),
			Day: d.Format(time.DateOnly), Cards: list})
	}
	if g.SourceOn(ctx, SourceHistory) {
		cards, err := g.reconnectCards(ctx, now, day0, hidden, states, birthdaySoon, excluded)
		if err != nil {
			return nil, err
		}
		if len(cards) > 0 {
			feed.Sections = append(feed.Sections, Section{ID: "reconnect", Title: "Reconnect", Cards: cards})
		}
	}
	// Recently: the last 14 days' facts from text, network pointers and statuses, newest first.
	if moments, err := g.AllMoments(ctx); err == nil {
		var recent []Card
		for i := len(moments) - 1; i >= 0; i-- {
			m := moments[i]
			if m.Kind != KindFact || excluded[m.PersonID] {
				continue
			}
			pp, err := g.loadPeople(ctx, []int64{m.PersonID}, nil)
			if err != nil || pp.byID[m.PersonID] == nil {
				continue
			}
			p := pp.byID[m.PersonID]
			actions := []string{"message"}
			if m.PointerURL != "" {
				actions = append(actions, "pointer")
			}
			if m.ConversationID != 0 {
				actions = append(actions, "open")
			}
			actions = append(actions, m.Actions...)
			recent = append(recent, Card{Key: m.Key, Kind: KindFact, Day: time.UnixMilli(m.TS).In(loc).Format(time.DateOnly), TS: m.TS,
				Person: p, Title: p.Name, Line: m.Line, Source: m.Source, Why: m.Why, Actions: actions, PointerURL: m.PointerURL,
				ConversationID: m.ConversationID})
		}
		if len(recent) > 0 {
			feed.Sections = append(feed.Sections, Section{ID: "recently", Title: "Recently", Cards: recent})
		}
	}
	for si := range feed.Sections {
		for ci := range feed.Sections[si].Cards {
			c := &feed.Sections[si].Cards[ci]
			if _, ok := states[c.Key]; !ok {
				c.New = true
				feed.Unseen++
			}
			if c.Why == nil {
				c.Why = []Evidence{}
			}
		}
	}
	return feed, nil
}

func visibleDiscoveryCards(cards []Card, excluded map[int64]bool) []Card {
	if len(excluded) == 0 {
		return cards
	}
	shown := cards[:0]
	for _, card := range cards {
		if card.Person == nil || !excluded[card.Person.ID] {
			shown = append(shown, card)
		}
	}
	return shown
}

func kindOrder(k string) int {
	switch k {
	case KindBirthday:
		return 0
	case KindAnniversary:
		return 1
	case KindInTown:
		return 2
	case KindTrip:
		return 3
	}
	return 4
}

func dayOffset(day0 time.Time, ts int64, loc *time.Location) int {
	t := time.UnixMilli(ts).In(loc)
	d := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, loc)
	// Calendar days, not 24-hour spans, so a DST change does not shift a day.
	off := 0
	for cur := day0; cur.Before(d) && off <= Days; cur = cur.AddDate(0, 0, 1) {
		off++
	}
	if d.Before(day0) {
		return -1
	}
	if off > Days {
		off = Days
	}
	return off
}

func dayTitle(off int, d time.Time) string {
	switch off {
	case 0:
		return "Today"
	case 1:
		return "Tomorrow"
	}
	return fmt.Sprintf("%s, %d %s", d.Weekday(), d.Day(), d.Month().String()[:3])
}

// occursOn reports whether a yearly date (month, day) falls on d; 29 February falls on 28 February
// in a year that is not a leap year (graph.md "Birthdays and anniversaries").
func occursOn(month, day int, d time.Time) bool {
	if month == 2 && day == 29 && !isLeap(d.Year()) {
		return d.Month() == 2 && d.Day() == 28
	}
	return int(d.Month()) == month && d.Day() == day
}

func isLeap(y int) bool { return y%4 == 0 && (y%100 != 0 || y%400 == 0) }

// dateCards are the birthdays and anniversaries of today and the coming 7 days.
func (g *Graph) dateCards(ctx context.Context, day0 time.Time, hidden map[string]bool) ([]Card, error) {
	claims, err := g.activeClaims(ctx, []string{PredBornOn, PredAnniversaryOn}, nil)
	if err != nil || len(claims) == 0 {
		return nil, err
	}
	nets := map[string]bool{}
	for _, c := range claims {
		n, _, _ := strings.Cut(c.subject, "/")
		nets[n] = true
	}
	var netList []string
	for n := range nets {
		netList = append(netList, n)
	}
	ps, err := g.loadPeople(ctx, nil, netList)
	if err != nil {
		return nil, err
	}
	describeEvidence(claims, ps)
	type key struct {
		person int64
		pred   string
	}
	grouped := map[key][]*claim{}
	var order []key
	for _, c := range claims {
		p := ps.byAnchor[c.subject]
		if !p.shown(hidden) {
			continue
		}
		k := key{p.ID, c.predicate}
		if _, ok := grouped[k]; !ok {
			order = append(order, k)
		}
		grouped[k] = append(grouped[k], c)
	}
	var out []Card
	for _, k := range order {
		p := ps.byID[k.person]
		list := resolve(grouped[k])
		if k.pred == PredBornOn {
			list = list[:1] // the resolved fact; disagreeing values are listed in its evidence
		}
		seen := map[string]bool{}
		for _, c := range list {
			m, d, y := c.num("month"), c.num("day"), c.num("year")
			dedupe := fmt.Sprintf("%d-%d-%s", m, d, c.qual("label"))
			if seen[dedupe] {
				continue
			}
			seen[dedupe] = true
			for off := 0; off <= Days; off++ {
				date := day0.AddDate(0, 0, off)
				if !occursOn(m, d, date) {
					continue
				}
				source := "From your phone contacts"
				if len(c.sources) > 0 && c.sources[0] != SourceContacts {
					source = factSource(c.sources[0], c)
				}
				card := Card{Day: date.Format(time.DateOnly), TS: date.UnixMilli(), Person: p, Title: p.Name,
					Source: source, Actions: []string{"message", "dismiss", "hide_person"}}
				card.Why = append(card.Why, c.evidence...)
				if k.pred == PredBornOn {
					card.Kind = KindBirthday
					card.Key = fmt.Sprintf("%s:%s:%d", KindBirthday, c.subject, date.Year())
					card.Line = "Birthday"
					if y > 0 {
						card.Line = fmt.Sprintf("Birthday · turns %d", date.Year()-y)
					}
					for _, other := range resolve(grouped[k])[1:] {
						if t := claimText(other, date); t != "" && (other.num("month") != m || other.num("day") != d) {
							for _, e := range other.evidence {
								e.Note = "Says " + t
								card.Why = append(card.Why, e)
							}
						}
					}
				} else {
					card.Kind = KindAnniversary
					card.Key = fmt.Sprintf("%s:%s:%d:%02d-%02d", KindAnniversary, c.subject, date.Year(), m, d)
					label := c.qual("label")
					if label == "" {
						label = "Anniversary"
						if c.qual("type") == "other" {
							label = "Date"
						}
					} else {
						label = strings.ToUpper(label[:1]) + label[1:]
					}
					card.Line = label
					if y > 0 && date.Year() > y {
						n := date.Year() - y
						unit := "years"
						if n == 1 {
							unit = "year"
						}
						card.Line = fmt.Sprintf("%s · %d %s", label, n, unit)
					}
				}
				out = append(out, card)
				break
			}
		}
	}
	return out, nil
}

// eventPayload is the part of an event item's payload Today reads.
type eventPayload struct {
	Calendar   string `json:"calendar"`
	Title      string `json:"title"`
	Start      int64  `json:"start"`
	End        int64  `json:"end"`
	AllDay     bool   `json:"all_day"`
	Location   string `json:"location"`
	SelfStatus string `json:"self_status"`
	Cancelled  bool   `json:"cancelled"`
}

// upcomingEvent is one phone calendar event instance of the coming week.
type upcomingEvent struct {
	itemID int64
	native string
	ts     int64
	p      eventPayload
	convID int64
	title  string
	kind   string
	person int64
}

// upcomingEvents are the phone calendar's events of today and the coming 7 days that are not over,
// cancelled or declined, with the persons attending each (host or attendee).
func (g *Graph) upcomingEvents(ctx context.Context, day0, now time.Time) ([]upcomingEvent, map[int64][]int64, *people, error) {
	end := day0.AddDate(0, 0, Days+1)
	rows, err := g.main.QueryContext(ctx, `SELECT it.id, it.native_id, it.ts, it.payload, c.id, c.title, c.thread_kind,
			COALESCE(c.thread_person_id, 0)
		FROM most_conversation c JOIN most_item it ON it.conversation_id = c.id
		WHERE c.kind = 'event' AND it.relation_type = '' AND it.ts >= ? AND it.ts < ?
		ORDER BY it.ts, it.id LIMIT 500`, day0.AddDate(0, 0, -1).UnixMilli(), end.UnixMilli())
	if err != nil {
		return nil, nil, nil, err
	}
	var evs []upcomingEvent
	for rows.Next() {
		var e upcomingEvent
		var payload string
		if err = rows.Scan(&e.itemID, &e.native, &e.ts, &payload, &e.convID, &e.title, &e.kind, &e.person); err != nil {
			rows.Close()
			return nil, nil, nil, err
		}
		_ = json.Unmarshal([]byte(payload), &e.p)
		if e.p.Cancelled || e.p.SelfStatus == "declined" {
			continue
		}
		// An event that is over is left out; one with no length counts as on for its whole day.
		if e.p.End > e.ts {
			if e.p.End < now.UnixMilli() {
				continue
			}
		} else if e.ts < day0.UnixMilli() {
			continue
		}
		evs = append(evs, e)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return nil, nil, nil, err
	}
	byItem := map[int64][]int64{}
	if len(evs) == 0 {
		return nil, byItem, &people{byID: map[int64]*Person{}, byAnchor: map[string]*Person{}, name: map[string]string{}}, nil
	}
	ids := make([]any, len(evs))
	for i, e := range evs {
		ids[i] = e.itemID
	}
	prow, err := g.main.QueryContext(ctx, `SELECT DISTINCT ii.item_id, pi.person_id FROM most_item_identity ii
		JOIN most_person_identity pi ON pi.identity_id = ii.identity_id
		WHERE ii.role IN ('host', 'attendee') AND ii.item_id IN (`+placeholders(len(ids))+`)`, ids...)
	if err != nil {
		return nil, nil, nil, err
	}
	var personIDs []int64
	seenPerson := map[int64]bool{}
	for prow.Next() {
		var item, pid int64
		if err = prow.Scan(&item, &pid); err != nil {
			prow.Close()
			return nil, nil, nil, err
		}
		byItem[item] = append(byItem[item], pid)
		if !seenPerson[pid] {
			seenPerson[pid] = true
			personIDs = append(personIDs, pid)
		}
	}
	prow.Close()
	ps, err := g.loadPeople(ctx, personIDs, nil)
	if err != nil {
		return nil, nil, nil, err
	}
	return evs, byItem, ps, nil
}

// eventCards are the phone calendar's events of today and the coming 7 days with people shown in
// Today, other than the user.
func (g *Graph) eventCards(ctx context.Context, day0, now time.Time, hidden map[string]bool) ([]Card, error) {
	evs, byItem, ps, err := g.upcomingEvents(ctx, day0, now)
	if err != nil {
		return nil, err
	}
	loc := now.Location()
	// People an email or a feed says are going to an event with the same title (graph.md "Events
	// from email and calendar feeds").
	going, err := g.goingByTitle(ctx)
	if err != nil {
		return nil, err
	}
	var out []Card
	for _, e := range evs {
		var people []Person
		seen := map[int64]bool{}
		for _, pid := range byItem[e.itemID] {
			if p := ps.byID[pid]; p.shown(hidden) && !seen[pid] {
				seen[pid] = true
				people = append(people, *p)
			}
		}
		var extra []string
		for _, a := range going[geo.Fold(titleOf(e))] {
			if a != SelfAnchor {
				extra = append(extra, a)
			}
		}
		if len(extra) > 0 {
			pids := g.personsOfAnchors(ctx, dedupe(extra))
			more, err := g.loadPeople(ctx, pids, nil)
			if err != nil {
				return nil, err
			}
			for _, pid := range pids {
				if p := more.byID[pid]; p.shown(hidden) && !seen[pid] {
					seen[pid] = true
					people = append(people, *p)
				}
			}
		}
		if len(people) == 0 {
			continue
		}
		sort.SliceStable(people, func(i, j int) bool { return people[i].Name < people[j].Name })
		when := "All day"
		if !e.p.AllDay {
			when = time.UnixMilli(e.ts).In(loc).Format("15:04")
		}
		cal := "Phone calendar"
		if e.p.Calendar != "" {
			cal = fmt.Sprintf("Phone calendar '%s'", e.p.Calendar)
		}
		out = append(out, Card{Key: KindEvent + ":" + e.native, Kind: KindEvent, Day: time.UnixMilli(e.ts).In(loc).Format(time.DateOnly),
			TS: e.ts, Person: &people[0], People: people, Title: titleOf(e), Line: when + " · with " + names(people), Detail: e.p.Location,
			Source: "From your phone calendar", Why: []Evidence{{Source: SourceCalendar, Label: cal}},
			Actions: []string{"open", "dismiss"}, ConversationID: e.convID, ThreadKind: e.kind, ThreadPersonID: e.person})
	}
	return out, nil
}

func names(ps []Person) string {
	switch len(ps) {
	case 1:
		return ps[0].Name
	case 2:
		return ps[0].Name + " and " + ps[1].Name
	}
	return fmt.Sprintf("%s and %d others", ps[0].Name, len(ps)-1)
}

// candidate is one person Reconnect may suggest.
type candidate struct {
	p    *Person
	r    *Rhythm
	keep Keep
}

// manual reports whether the user starred the person or set their cadence.
func (c *candidate) manual() bool { return c.keep.Starred || c.keep.CadenceDays > 0 }

// due reports whether a person is fading or due (graph.md "Reconnect", "Starred and cadence").
func due(r *Rhythm, k Keep, now time.Time) bool {
	if r == nil || k.CadenceDays < 0 {
		return false
	}
	silence := now.Sub(time.UnixMilli(r.LastTS))
	if k.CadenceDays > 0 {
		return r.Sessions >= 1 && silence >= time.Duration(k.CadenceDays)*24*time.Hour
	}
	if k.Starred {
		need := time.Duration(float64(r.Rhythm) * fadeFactor)
		if need < minSilence {
			need = minSilence
		}
		return r.Sessions >= 2 && silence >= need && silence <= maxSilence
	}
	return r.Fading
}

// reconnectCandidates are everyone fading or due, shown in Graph and not snoozed or fine.
func (g *Graph) reconnectCandidates(ctx context.Context, now time.Time, hidden map[string]bool,
	states map[string]signalState, excluded map[int64]bool) ([]*candidate, map[int64]*Rhythm, map[string]Keep, error) {
	all, err := g.rhythms(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	keeps, err := g.keeps(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	var ids []int64
	seen := map[int64]bool{}
	for id, r := range all {
		if r.Fading {
			ids = append(ids, id)
			seen[id] = true
		}
	}
	var keepAnchors []string
	for a, k := range keeps {
		if k.Starred || k.CadenceDays != 0 {
			keepAnchors = append(keepAnchors, a)
		}
	}
	for _, id := range g.personsOfAnchors(ctx, keepAnchors) {
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil, all, keeps, nil
	}
	ps, err := g.loadPeople(ctx, ids, nil)
	if err != nil {
		return nil, nil, nil, err
	}
	nowMS := now.UnixMilli()
	var out []*candidate
	for _, id := range ids {
		p := ps.byID[id]
		r := all[id]
		if !p.shown(hidden) || r == nil || excluded[id] {
			continue
		}
		k := keepOf(p, keeps)
		if !due(r, k, now) {
			continue
		}
		hiddenByState := false
		for _, a := range p.anchors {
			if s, ok := states[KindFading+":"+a]; ok && s.hides(nowMS, r.LastTS) {
				hiddenByState = true
			}
		}
		if !hiddenByState {
			out = append(out, &candidate{p: p, r: r, keep: k})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].p.ID < out[j].p.ID })
	return out, all, keeps, nil
}

// reconnectCard is one candidate's card.
func reconnectCard(c *candidate, now, day0 time.Time, birthdaySoon map[int64]time.Time) Card {
	loc := now.Location()
	r := c.r
	last := time.UnixMilli(r.LastTS).In(loc)
	silence := now.Sub(last)
	line := fmt.Sprintf("You used to talk %s; last %s ago", every(r.Rhythm), span(silence))
	if c.keep.CadenceDays > 0 {
		line = fmt.Sprintf("You wanted to keep in touch %s; last %s ago", every(time.Duration(c.keep.CadenceDays)*24*time.Hour), span(silence))
	} else if r.Sessions < 2 {
		line = fmt.Sprintf("Last talked %s ago", span(silence))
	}
	detail := "You wrote last"
	if d, ok := birthdaySoon[c.p.ID]; ok {
		detail = "Birthday " + relDay(day0, d)
	} else if r.LastFromThem {
		detail = fmt.Sprintf("Their message from %d %s is unanswered", last.Day(), last.Month().String()[:3])
	}
	why := []Evidence{{Source: SourceHistory, Label: "Your message history", TS: r.LastTS,
		Note: fmt.Sprintf("%d conversations in %d years, usually %s; last %d %s %d", r.Sessions, historyYears,
			every(r.Rhythm), last.Day(), last.Month().String()[:3], last.Year())}}
	if c.keep.Starred {
		why = append(why, Evidence{Source: "user", Label: "You starred them"})
	}
	if c.keep.CadenceDays > 0 {
		why = append(why, Evidence{Source: "user", Label: "You set Keep in touch " + every(time.Duration(c.keep.CadenceDays)*24*time.Hour)})
	}
	return Card{Key: KindFading + ":" + c.p.anchor(), Kind: KindFading, Day: day0.Format(time.DateOnly), TS: r.LastTS, Person: c.p,
		Title: c.p.Name, Line: line, Detail: detail, Source: "From your message history", Why: why,
		Actions: []string{"message", "snooze", "fine", "hide_person"}, LastTS: r.LastTS}
}

// reconnectCards are the day's Reconnect picks (graph.md "Reconnect").
func (g *Graph) reconnectCards(ctx context.Context, now, day0 time.Time, hidden map[string]bool, states map[string]signalState,
	birthdaySoon map[int64]time.Time, excluded map[int64]bool) ([]Card, error) {
	cands, _, _, err := g.reconnectCandidates(ctx, now, hidden, states, excluded)
	if err != nil || len(cands) == 0 {
		return nil, err
	}
	db, err := g.conn(true)
	if err != nil {
		return nil, err
	}
	byAnchor := map[string]*candidate{}
	for _, c := range cands {
		for _, a := range c.p.anchors {
			byAnchor[a] = c
		}
	}
	today := day0.Format(time.DateOnly)
	var picks []*candidate
	if day, _ := metaGet(ctx, db, "reconnect/day"); day == today {
		raw, _ := metaGet(ctx, db, "reconnect/picks")
		var anchors []string
		_ = json.Unmarshal([]byte(raw), &anchors)
		for _, a := range anchors {
			if c := byAnchor[a]; c != nil {
				picks = append(picks, c)
			}
		}
	} else {
		reason := func(c *candidate) int {
			if _, ok := birthdaySoon[c.p.ID]; ok {
				return 2
			}
			if c.r.LastFromThem {
				return 1
			}
			return 0
		}
		sorted := append([]*candidate(nil), cands...)
		sort.SliceStable(sorted, func(i, j int) bool {
			a, b := sorted[i], sorted[j]
			if reason(a) != reason(b) {
				return reason(a) > reason(b)
			}
			if a.manual() != b.manual() {
				return a.manual()
			}
			if a.r.Peak != b.r.Peak {
				return a.r.Peak > b.r.Peak
			}
			return a.p.ID < b.p.ID
		})
		if len(sorted) > maxPicks {
			sorted = sorted[:maxPicks]
		}
		picks = sorted
		anchors := make([]string, 0, len(picks))
		for _, c := range picks {
			anchors = append(anchors, c.p.anchor())
		}
		raw, _ := json.Marshal(anchors)
		if err = metaSet(ctx, db, "reconnect/day", today); err != nil {
			return nil, err
		}
		if err = metaSet(ctx, db, "reconnect/picks", string(raw)); err != nil {
			return nil, err
		}
	}
	out := make([]Card, 0, len(picks))
	for _, c := range picks {
		out = append(out, reconnectCard(c, now, day0, birthdaySoon))
	}
	return out, nil
}

func relDay(day0, d time.Time) string {
	switch dayOffset(day0, d.UnixMilli(), d.Location()) {
	case 0:
		return "today"
	case 1:
		return "tomorrow"
	}
	return "on " + d.Weekday().String()
}

// every says a rhythm in words: "every day", "every 2 weeks".
func every(d time.Duration) string {
	if d <= 36*time.Hour {
		return "every day"
	}
	s := span(d)
	if n, unit, ok := strings.Cut(s, " "); ok && n == "1" {
		return "every " + unit
	}
	return "every " + s
}

// span says a duration in words: "9 days", "2 weeks", "4 months", "2 years".
func span(d time.Duration) string {
	day := 24 * time.Hour
	plural := func(n int, unit string) string {
		if n == 1 {
			return "1 " + unit
		}
		return fmt.Sprintf("%d %ss", n, unit)
	}
	switch {
	case d < 14*day:
		n := int((d + day/2) / day)
		if n < 1 {
			n = 1
		}
		if n == 7 {
			return "1 week"
		}
		return plural(n, "day")
	case d < 28*day:
		return plural(int((d+3*day)/(7*day)), "week")
	case d < 730*day:
		return plural(int((d+15*day)/(30*day)), "month")
	}
	return plural(int((d+182*day)/(365*day)), "year")
}
