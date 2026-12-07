package tracking

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"time"

	"most/core/store"
	trk "most/core/tracking"
)

// Trips (tracking.md "Trips"): flights, stays, rentals, trains and buses that belong together are
// gathered into one trip chat of their own, which the hub lists in their place. The item chats
// stay; the trip is a view over them, like a merged person view.

// TripPrefix starts a trip conversation's native ID.
const TripPrefix = "tracking/trip/"

// TripGroup is one trip with its title ("Trip to Vienna, Aug 2026").
type TripGroup struct {
	IDs   []int64
	Convs []int64
	Title string
	Start int64
	End   int64
	Past  bool
}

type tripLeg struct {
	id, conv   int64
	native     string
	start, end int64
	archived   bool
	d          trk.Details
}

func (e *Engine) tripLegs(ctx context.Context) []tripLeg {
	rows, err := e.st().DB.QueryContext(ctx, `SELECT t.id, t.conversation_id, c.native_id, t.start_ts, t.end_ts, t.archived_ts > 0, t.card
		FROM most_tracking t JOIN most_conversation c ON c.id = t.conversation_id
		WHERE t.kind IN ('flight', 'lodging', 'car', 'train', 'bus', 'ride') ORDER BY t.start_ts, t.id`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var legs []tripLeg
	for rows.Next() {
		var l tripLeg
		var card string
		if rows.Scan(&l.id, &l.conv, &l.native, &l.start, &l.end, &l.archived, &card) == nil {
			_ = json.Unmarshal([]byte(card), &l.d)
			if l.end == 0 {
				l.end = l.start
			}
			legs = append(legs, l)
		}
	}
	return legs
}

// TripGroups groups the trackings into trips: the same booking code; a stay or rental overlapping
// another leg's dates (a day either side); a connection (a flight leaving, within a day, from where
// the previous one landed); a rental picked up or returned at a flight's airport within two days of
// it. The user's own splits and joins (SplitFromTrip, JoinTrip) win. Only groups of two or more are
// trips.
func (e *Engine) TripGroups(ctx context.Context) []TripGroup {
	legs := e.tripLegs(ctx)
	prefs, _ := e.st().Prefs(ctx, prefScope)
	split := map[string]bool{}
	joins := map[string]string{}
	for k, v := range prefs {
		if n, ok := strings.CutPrefix(k, "trip.split."); ok && v == "1" {
			split[n] = true
		}
		if n, ok := strings.CutPrefix(k, "trip.join."); ok && v != "" {
			joins[n] = v
		}
	}
	parent := make([]int, len(legs))
	for i := range parent {
		parent[i] = i
	}
	var find func(int) int
	find = func(i int) int {
		for parent[i] != i {
			parent[i] = parent[parent[i]]
			i = parent[i]
		}
		return i
	}
	union := func(i, j int) { parent[find(j)] = find(i) }
	day := int64(24 * time.Hour / time.Millisecond)
	for i := range legs {
		if split[legs[i].native] {
			continue
		}
		for j := i + 1; j < len(legs); j++ {
			if split[legs[j].native] {
				continue
			}
			if together(&legs[i], &legs[j], day) || together(&legs[j], &legs[i], day) {
				union(i, j)
			}
		}
	}
	byNative := map[string]int{}
	for i := range legs {
		byNative[legs[i].native] = i
	}
	for from, to := range joins {
		i, ok1 := byNative[from]
		j, ok2 := byNative[to]
		if ok1 && ok2 {
			union(j, i)
		}
	}
	groups := map[int][]int{}
	var order []int
	for i := range legs {
		r := find(i)
		if _, ok := groups[r]; !ok {
			order = append(order, r)
		}
		groups[r] = append(groups[r], i)
	}
	now := e.o.Now().UnixMilli()
	var out []TripGroup
	for _, r := range order {
		members := groups[r]
		if len(members) < 2 {
			continue
		}
		g := TripGroup{Past: true}
		var ds []trk.Details
		for _, i := range members {
			l := &legs[i]
			g.IDs = append(g.IDs, l.id)
			g.Convs = append(g.Convs, l.conv)
			ds = append(ds, l.d)
			if g.Start == 0 || l.start > 0 && l.start < g.Start {
				g.Start = l.start
			}
			g.End = max(g.End, l.end)
			if !l.archived && l.end >= now-day {
				g.Past = false
			}
		}
		g.Title = trk.TripTitle(ds, e.o.Loc())
		out = append(out, g)
	}
	return out
}

// together reports whether two legs belong to one trip, looking from a to b.
func together(a, b *tripLeg, day int64) bool {
	if a.d.PNR != "" && a.d.PNR == b.d.PNR {
		return true
	}
	bothFlights := a.d.Kind == trk.KindFlight && b.d.Kind == trk.KindFlight
	overlap := a.start > 0 && b.start > 0 && b.start <= a.end+day && b.end >= a.start-day
	if overlap && !bothFlights {
		return true
	}
	if bothFlights && a.d.To.Code != "" && a.d.To.Code == b.d.From.Code && b.start >= a.start && b.start-a.end <= day {
		return true
	}
	// A ride during a stay, or within six hours of a flight (an airport transfer).
	if a.d.Kind == trk.KindRide {
		switch b.d.Kind {
		case trk.KindLodging:
			return a.start > 0 && b.start > 0 && a.start >= b.start-day/4 && a.start <= b.end+day/4
		case trk.KindFlight, trk.KindTrain:
			six := day / 4
			return a.start > 0 && (abs64(a.start-b.start) <= six || b.end > 0 && abs64(a.start-b.end) <= six)
		}
		return false
	}
	if b.d.Kind == trk.KindRide {
		return false // looked at from the ride's side
	}
	// A rental picked up or returned at a flight's airport around the flight.
	if a.d.Kind == trk.KindCar && b.d.Kind == trk.KindFlight {
		for _, code := range []string{a.d.From.Code, a.d.To.Code} {
			if code == "" || code != b.d.From.Code && code != b.d.To.Code {
				continue
			}
			if b.start <= a.end+2*day && b.end >= a.start-2*day {
				return true
			}
		}
	}
	return false
}

// SyncTrips makes the trip chats match the groups: one conversation per trip, its title, activity,
// unread count and archive (all of its items past), and the item chats it gathers.
func (e *Engine) SyncTrips(ctx context.Context) error {
	st := e.st()
	want := map[int64]int64{}
	keep := map[int64]bool{}
	for _, g := range e.TripGroups(ctx) {
		anchor := g.Convs[0]
		low := g.IDs[0]
		for i, id := range g.IDs {
			if id < low {
				low, anchor = id, g.Convs[i]
			}
		}
		var anchorNative string
		if err := st.DB.QueryRowContext(ctx, `SELECT native_id FROM most_conversation WHERE id = ?`, anchor).Scan(&anchorNative); err != nil {
			continue
		}
		tripConv, _, err := st.EnsureConversation(ctx, TripPrefix+anchorNative, AccountID, "thread")
		if err != nil {
			return err
		}
		keep[tripConv] = true
		for _, m := range g.Convs {
			want[m] = tripConv
		}
		_ = st.SetConversationTitle(ctx, tripConv, "🧳 "+g.Title)
		in := placeholders(len(g.Convs))
		args := []any{}
		for _, m := range g.Convs {
			args = append(args, m)
		}
		archived := 0
		if g.Past {
			archived = 1
		}
		if _, err = st.DB.ExecContext(ctx, `UPDATE most_conversation SET
			last_activity_ts = (SELECT MAX(last_activity_ts) FROM most_conversation WHERE id IN (`+in+`)),
			unread_count = (SELECT COALESCE(SUM(unread_count), 0) FROM most_conversation WHERE id IN (`+in+`)),
			archived = ? WHERE id = ?`, append(append(append([]any{}, args...), args...), archived, tripConv)...); err != nil {
			return err
		}
	}
	rows, err := st.DB.QueryContext(ctx, `SELECT conversation_id, trip_conversation_id FROM most_tracking_trip`)
	if err != nil {
		return err
	}
	have := map[int64]int64{}
	for rows.Next() {
		var m, t int64
		if rows.Scan(&m, &t) == nil {
			have[m] = t
		}
	}
	rows.Close()
	for m, t := range have {
		if want[m] != t {
			_, _ = st.DB.ExecContext(ctx, `DELETE FROM most_tracking_trip WHERE conversation_id = ?`, m)
		}
	}
	for m, t := range want {
		if have[m] != t {
			if _, err = st.DB.ExecContext(ctx, `INSERT OR REPLACE INTO most_tracking_trip (conversation_id, trip_conversation_id) VALUES (?, ?)`, m, t); err != nil {
				return err
			}
		}
	}
	// Trips that no longer exist go; their items stay in their own chats.
	rows, err = st.DB.QueryContext(ctx, `SELECT id FROM most_conversation WHERE account_id = ? AND native_id LIKE ?`, AccountID, TripPrefix+"%")
	if err != nil {
		return err
	}
	var gone []int64
	for rows.Next() {
		var id int64
		if rows.Scan(&id) == nil && !keep[id] {
			gone = append(gone, id)
		}
	}
	rows.Close()
	for _, id := range gone {
		_, _ = st.DB.ExecContext(ctx, `DELETE FROM most_conversation WHERE id = ?`, id)
	}
	st.MarkThreadsDirty()
	return e.syncFolded(ctx)
}

// syncFolded lists the email threads and text chats whose every message is an authenticated source
// of a tracking chat: the hub shows the tracking chat in their place, unless the user asked to see
// them separately (tracking.md "Folded in the hub"). They stay in search and in their own threads.
func (e *Engine) syncFolded(ctx context.Context) error {
	db := e.st().DB
	if _, err := db.ExecContext(ctx, `DELETE FROM most_tracking_folded`); err != nil {
		return err
	}
	if s := e.Settings(ctx); !s.Enabled || s.ShowTrackedSeparately {
		return nil
	}
	_, err := db.ExecContext(ctx, `INSERT OR IGNORE INTO most_tracking_folded (conversation_id)
		SELECT c.id FROM most_conversation c WHERE c.kind IN ('email_thread', 'dm')
			AND EXISTS (SELECT 1 FROM most_item it JOIN most_tracking_source s ON s.item_native_id = it.native_id AND s.authenticated = 1
				WHERE it.conversation_id = c.id)
			AND NOT EXISTS (SELECT 1 FROM most_item it WHERE it.conversation_id = c.id AND it.relation_type = ''
				AND it.kind IN ('email', 'message')
				AND NOT EXISTS (SELECT 1 FROM most_tracking_source s WHERE s.item_native_id = it.native_id AND s.authenticated = 1))`)
	return err
}

func placeholders(n int) string {
	return strings.TrimSuffix(strings.Repeat("?, ", n), ", ")
}

// tripOf is the trip conversation an item chat belongs to, 0 for none.
func (e *Engine) tripOf(ctx context.Context, convID int64) int64 {
	var t int64
	_ = e.st().DB.QueryRowContext(ctx, `SELECT trip_conversation_id FROM most_tracking_trip WHERE conversation_id = ?`, convID).Scan(&t)
	return t
}

// tripMembers are a trip conversation's item chats, 0 for a conversation that is no trip.
func (e *Engine) tripMembers(ctx context.Context, tripConv int64) []int64 {
	rows, err := e.st().DB.QueryContext(ctx, `SELECT conversation_id FROM most_tracking_trip WHERE trip_conversation_id = ?`, tripConv)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if rows.Scan(&id) == nil {
			out = append(out, id)
		}
	}
	return out
}

// IsTrip reports a trip conversation.
func (e *Engine) IsTrip(ctx context.Context, convID int64) bool {
	var n string
	_ = e.st().DB.QueryRowContext(ctx, `SELECT native_id FROM most_conversation WHERE id = ?`, convID).Scan(&n)
	return strings.HasPrefix(n, TripPrefix)
}

// tripCard is a trip conversation's card: the compact itinerary.
func (e *Engine) tripCard(ctx context.Context, convID int64) (*trk.Card, error) {
	members := e.tripMembers(ctx, convID)
	conv, err := e.st().GetConversation(ctx, convID)
	if err != nil || conv == nil {
		return nil, err
	}
	c := &trk.Card{ConversationID: convID, Kind: "trip", Title: conv.Title, Stage: -1, Stages: []string{}, Rows: []trk.CardRow{},
		Links: []trk.CardLink{}, Segments: []trk.CardSegment{}, Trip: []trk.TripLink{}, Legs: []trk.TripLeg{}}
	type item struct {
		start int64
		leg   trk.TripLeg
		end   int64
	}
	var legs []item
	for _, m := range members {
		id := e.RowOfConversation(ctx, m)
		r, err := e.loadRow(ctx, id)
		if err != nil || r == nil {
			continue
		}
		d := r.card
		if d.Kind == "" {
			d.Kind = r.kind
		}
		label, tone := trk.StatusOf(&d)
		start, end := trk.Window(&d)
		legs = append(legs, item{start, trk.TripLeg{ConversationID: m, Kind: d.Kind, When: trk.LegWhen(&d), What: trk.LegWhat(&d),
			Code: firstNonEmpty(d.PNR, d.Confirmation), Status: label, Tone: tone}, end})
	}
	sort.SliceStable(legs, func(i, j int) bool { return legs[i].start < legs[j].start })
	now := e.o.Now().UnixMilli()
	var first, last int64
	for _, l := range legs {
		c.Legs = append(c.Legs, l.leg)
		if first == 0 || l.start > 0 && l.start < first {
			first = l.start
		}
		last = max(last, l.end)
	}
	c.Brief = trk.Brief{Lead: strings.TrimSpace(strings.TrimPrefix(conv.Title, "🧳 ")), When: tripDates(first, last, e.o.Loc())}
	if i := strings.LastIndex(c.Brief.Lead, ", "); i > 0 {
		c.Brief.Lead = c.Brief.Lead[:i] // "Trip to Vienna, Aug 2026": the dates say when
	}
	for _, l := range legs {
		if l.start > now {
			c.Brief.Extra = "Next: " + strings.TrimSpace(l.leg.What+" "+l.leg.When)
			c.Brief.CopyValue, c.Brief.CopyLabel = l.leg.Code, "Booking code"
			break
		}
	}
	if c.Brief.CopyValue == "" {
		c.Brief.CopyLabel = ""
	}
	switch {
	case last > 0 && last < now:
		c.Status, c.StatusLabel, c.Tone = trk.StatusCompleted, "Completed", "good"
	case first > 0 && first <= now:
		c.Status, c.StatusLabel, c.Tone = "in_progress", "In progress", "good"
	default:
		c.Status, c.StatusLabel, c.Tone = "upcoming", "Upcoming", "neutral"
	}
	return c, nil
}

// SplitFromTrip takes an item chat out of its trip, for good (tracking.md "Trips").
func (e *Engine) SplitFromTrip(ctx context.Context, convID int64) error {
	n, err := e.nativeOf(ctx, convID)
	if err != nil {
		return err
	}
	st := e.st()
	_ = st.SetPref(ctx, prefScope, "trip.join."+n, "")
	for k, v := range mustPrefs(ctx, st) {
		if strings.HasPrefix(k, "trip.join.") && v == n {
			_ = st.SetPref(ctx, prefScope, k, "")
		}
	}
	if err = st.SetPref(ctx, prefScope, "trip.split."+n, "1"); err != nil {
		return err
	}
	return e.SyncTrips(ctx)
}

// JoinTrip adds an item chat to the trip of another item chat, or to a trip, by hand.
func (e *Engine) JoinTrip(ctx context.Context, convID, intoConv int64) error {
	if e.IsTrip(ctx, intoConv) {
		ms := e.tripMembers(ctx, intoConv)
		if len(ms) == 0 {
			return errors.New("an empty trip")
		}
		intoConv = ms[0]
	}
	if e.RowOfConversation(ctx, convID) == 0 || e.RowOfConversation(ctx, intoConv) == 0 || convID == intoConv {
		return errors.New("not a tracking chat")
	}
	n, err := e.nativeOf(ctx, convID)
	if err != nil {
		return err
	}
	into, err := e.nativeOf(ctx, intoConv)
	if err != nil {
		return err
	}
	st := e.st()
	_ = st.SetPref(ctx, prefScope, "trip.split."+n, "")
	_ = st.SetPref(ctx, prefScope, "trip.split."+into, "")
	if err = st.SetPref(ctx, prefScope, "trip.join."+n, into); err != nil {
		return err
	}
	return e.SyncTrips(ctx)
}

// TripCandidates are the item chats that could be added to a trip by hand: flights, stays, rentals,
// trains and buses not already in it, newest first.
func (e *Engine) TripCandidates(ctx context.Context, tripConv int64) ([]trk.TripLink, error) {
	in := map[int64]bool{}
	for _, m := range e.tripMembers(ctx, tripConv) {
		in[m] = true
	}
	rows, err := e.st().DB.QueryContext(ctx, `SELECT c.id, c.title FROM most_tracking t JOIN most_conversation c ON c.id = t.conversation_id
		WHERE t.kind IN ('flight', 'lodging', 'car', 'train', 'bus') ORDER BY t.start_ts DESC LIMIT 100`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []trk.TripLink{}
	for rows.Next() {
		var l trk.TripLink
		if rows.Scan(&l.ConversationID, &l.Title) == nil && !in[l.ConversationID] {
			out = append(out, l)
		}
	}
	return out, nil
}

func (e *Engine) nativeOf(ctx context.Context, convID int64) (string, error) {
	var n string
	err := e.st().DB.QueryRowContext(ctx, `SELECT native_id FROM most_conversation WHERE id = ?`, convID).Scan(&n)
	return n, err
}

func mustPrefs(ctx context.Context, st *store.Store) map[string]string {
	p, _ := st.Prefs(ctx, prefScope)
	return p
}

// trip is an item chat's trip: its title, the trip chat, and the other chats of it.
func (e *Engine) trip(ctx context.Context, id int64) (string, int64, []trk.TripLink) {
	out := []trk.TripLink{}
	for _, g := range e.TripGroups(ctx) {
		for _, m := range g.IDs {
			if m != id {
				continue
			}
			var conv int64
			for i, other := range g.IDs {
				if other == id {
					conv = g.Convs[i]
					continue
				}
				c, err := e.st().GetConversation(ctx, g.Convs[i])
				if err == nil && c != nil {
					out = append(out, trk.TripLink{ConversationID: c.ID, Title: c.Title})
				}
			}
			return g.Title, e.tripOf(ctx, conv), out
		}
	}
	return "", 0, out
}

// Items lists a tracking chat or a trip as the view that gathers its sources (tracking.md "What
// is in a chat"): each source email and text itself, marked where it comes from, and the live
// updates and reminders, in time order. handled is false for any other conversation.
func (e *Engine) Items(ctx context.Context, convID, beforeTS int64, limit int) (items []*store.Item, handled bool, err error) {
	members := []int64{convID}
	if e.IsTrip(ctx, convID) {
		members = e.tripMembers(ctx, convID)
	} else if e.RowOfConversation(ctx, convID) == 0 {
		return nil, false, nil
	}
	if limit <= 0 {
		limit = 50
	}
	if beforeTS <= 0 {
		beforeTS = 1<<62 - 1
	}
	type ref struct {
		row  *store.Item
		src  string
		via  store.ItemVia
		auth bool
	}
	var refs []ref
	var natives []string
	for _, m := range members {
		own, err := e.st().ListItems(ctx, m, 0, 5000)
		if err != nil {
			return nil, true, err
		}
		for _, it := range own {
			var p struct {
				Source        string `json:"source"`
				SourceNative  string `json:"source_native_id"`
				SourceConv    int64  `json:"source_conversation_id"`
				Sender        string `json:"sender"`
				Authenticated *bool  `json:"authenticated"`
			}
			_ = json.Unmarshal(it.Payload, &p)
			r := ref{row: it}
			if (p.Source == "email" || p.Source == "sms") && p.SourceNative != "" {
				r.src = p.SourceNative
				kind := "email"
				if p.Source == "sms" {
					kind = "text"
				}
				r.via = store.ItemVia{Label: strings.TrimSpace("from " + shortSender(p.Sender) + " " + kind), ConversationID: p.SourceConv,
					Authenticated: p.Authenticated == nil || *p.Authenticated}
				natives = append(natives, p.SourceNative)
			}
			refs = append(refs, r)
		}
	}
	src, err := e.st().ItemsByNativeIDs(ctx, natives)
	if err != nil {
		return nil, true, err
	}
	byNative := map[string]*store.Item{}
	for _, it := range src {
		byNative[it.NativeID] = it
	}
	seen := map[int64]bool{}
	var out []*store.Item
	for _, r := range refs {
		it := r.row
		if r.src != "" {
			if s := byNative[r.src]; s != nil {
				cp := *s
				via := r.via
				via.ConversationID = s.ConversationID
				cp.Via = &via
				it = &cp
			}
		}
		if seen[it.ID] || it.TS >= beforeTS {
			continue
		}
		seen[it.ID] = true
		out = append(out, it)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].TS != out[j].TS {
			return out[i].TS < out[j].TS
		}
		return out[i].ID < out[j].ID
	})
	if len(out) > limit {
		out = out[len(out)-limit:]
	}
	if out == nil {
		out = []*store.Item{}
	}
	return out, true, nil
}

// shortSender is a sender's name for a label: "Amazon.ca" → "Amazon.ca", a long name cut.
func shortSender(s string) string {
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > 24 {
		return string(r[:23]) + "…"
	}
	return s
}

// MarkRead marks a trip's item chats read with it; nothing for other conversations.
func (e *Engine) MarkRead(ctx context.Context, convID int64) {
	for _, m := range e.tripMembers(ctx, convID) {
		_ = e.st().MarkConversationRead(ctx, m)
	}
	if t := e.tripOf(ctx, convID); t != 0 {
		_ = e.SyncTrips(ctx)
	}
}

// tripDates is a trip's span: "1–15 Aug", "30 Dec – 2 Jan".
func tripDates(first, last int64, loc *time.Location) string {
	if first == 0 {
		return ""
	}
	a := time.UnixMilli(first).In(loc).Format("2006-01-02")
	if last == 0 {
		return trk.RangeLabel(a, a)
	}
	return trk.RangeLabel(a, time.UnixMilli(last).In(loc).Format("2006-01-02"))
}

func abs64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}
