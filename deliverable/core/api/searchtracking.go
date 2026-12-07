package api

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"most/core/people"
	trk "most/core/tracking"
)

// Tracking items in hub search (views.md "Hub search", tracking.md "In search"): deliveries,
// flights, stays, car rentals, bookings and trips, found by their stores, numbers, codes, airlines,
// places and names, ranked like conversations, with an exact code at the top.

// Tracking chip types (views.md "Search and filters"), the tracking package's types.
const (
	TypeDeliveries = trk.TypeDeliveries
	TypeFlights    = trk.TypeFlights
	TypeStays      = trk.TypeStays
	TypeCars       = trk.TypeCars
	TypeRides      = trk.TypeRides
	TypeBookings   = trk.TypeBookings
	TypeTrips      = trk.TypeTrips
)

// TrackingTypes are the tracking chips, in their order.
// Price watches and marketplace chats have no chip of their own.
var TrackingTypes = func() []string {
	var out []string
	for _, t := range trk.Types {
		if t != trk.TypePriceWatch && t != trk.TypeMarketplace {
			out = append(out, t)
		}
	}
	return out
}()

// trackingType is the chip a tracking kind belongs to.
func trackingType(kind string) string { return trk.TypeOf(kind) }

// TrackingHit is a tracking item or trip in the results: its chat, its one-line summary ("✈️ AC
// 856 YYZ→LHR · Fri 12 Dec · Landed") and whether it is still active.
type TrackingHit struct {
	ConversationID int64  `json:"conversation_id"`
	Kind           string `json:"kind"`
	Summary        string `json:"summary"`
	Status         string `json:"status,omitempty"`
	Tone           string `json:"tone,omitempty"`
	Active         bool   `json:"active"`
	// Matched is the code or field that matched, when it is not in the summary.
	Matched string `json:"matched,omitempty"`
}

type trackingRow struct {
	id, conv         int64
	kind, title      string
	start, end, done int64
	archived         bool
	d                trk.Details
}

func (r *trackingRow) active(now int64) bool {
	if r.archived || r.done > 0 {
		return false
	}
	if r.kind == trk.KindDelivery {
		return true // a parcel is under way until it is delivered
	}
	end := r.end
	if end == 0 {
		end = r.start
	}
	return end == 0 || end >= now-24*3600*1000
}

func (c *Core) trackingRows(ctx context.Context) ([]*trackingRow, error) {
	rows, err := c.reads.DB.QueryContext(ctx, `SELECT t.id, t.conversation_id, t.kind, c.title, t.start_ts, t.end_ts, t.done_ts,
		t.archived_ts > 0, t.card FROM most_tracking t JOIN most_conversation c ON c.id = t.conversation_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*trackingRow
	for rows.Next() {
		r := &trackingRow{}
		var card string
		if err = rows.Scan(&r.id, &r.conv, &r.kind, &r.title, &r.start, &r.end, &r.done, &r.archived, &card); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(card), &r.d)
		if r.d.Kind == "" {
			r.d.Kind = r.kind
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// SearchTypesAvailable are the tracking chips the user has items for.
func (c *Core) searchTypesAvailable() ([]string, error) {
	out := []string{}
	rows, err := c.trackingRows(c.ctx)
	if err != nil {
		return nil, err
	}
	have := map[string]bool{}
	for _, r := range rows {
		have[trk.TypeOfStatus(r.kind, r.d.Status)] = true
	}
	var trips int
	if err = c.reads.DB.QueryRowContext(c.ctx, `SELECT COUNT(DISTINCT trip_conversation_id) FROM most_tracking_trip`).Scan(&trips); err != nil {
		return nil, err
	}
	if trips > 0 {
		have[TypeTrips] = true
	}
	for _, t := range TrackingTypes {
		if have[t] {
			out = append(out, t)
		}
	}
	return out, nil
}

// normCode folds a code for exact comparison: case, spaces and dashes ignored.
func normCode(s string) string {
	return strings.Map(func(r rune) rune {
		if r == ' ' || r == '-' || r == '/' {
			return -1
		}
		return r
	}, strings.ToUpper(strings.TrimSpace(s)))
}

// trackingFields are an item's codes (matched exactly) and its named fields.
func trackingFields(d *trk.Details) (codes []string, names []string, places []string) {
	for _, p := range d.Parcels {
		codes = append(codes, p.Number)
		places = append(places, p.Carrier)
	}
	codes = append(codes, d.Order, d.PNR, d.Confirmation)
	if d.Number != "" {
		codes = append(codes, d.Airline+d.Number)
	}
	names = append(names, d.Store, d.Item, d.Name, d.Company, d.AirlineName)
	places = append(places, d.Airline, d.From.Code, d.From.Name, trk.AirportCity(d.From.Code), d.To.Code, d.To.Name,
		trk.AirportCity(d.To.Code), d.Address)
	if d.Kind == trk.KindRide {
		// Rides are found by their date too: "12 Dec", "December", "Saturday".
		if t, ok := trk.LocalTime(d.Start.Local); ok {
			places = append(places, t.Format("2 Jan"), t.Format("January"), t.Format("Monday"), t.Format("2006-01-02"))
		}
	}
	return
}

// matchTracking rates a query against an item: an exact code first, then its names and places.
func matchTracking(d *trk.Details, title, fq, rawQuery string) (match, field float64, matched string) {
	codes, names, places := trackingFields(d)
	q := normCode(rawQuery)
	for _, code := range codes {
		if code != "" && len(q) >= 3 && normCode(code) == q {
			return matchExact, fieldCode, code
		}
	}
	try := func(m, f float64, what string) {
		if m*f > match*field {
			match, field, matched = m, f, what
		}
	}
	try(nameMatch(people.Fold(title), fq), fieldName, "")
	for _, n := range names {
		if n != "" {
			try(nameMatch(people.Fold(n), fq), fieldName, "")
		}
	}
	for _, p := range places {
		if p != "" {
			try(nameMatch(people.Fold(p), fq), fieldHandle, p)
		}
	}
	for _, code := range codes {
		if code != "" && len(q) >= 4 && strings.HasPrefix(normCode(code), q) {
			try(matchPrefix, fieldHandle, code)
		}
	}
	if strings.Contains(people.Fold(title), matched) {
		matched = ""
	}
	return
}

// rankedTracking scores tracking items and trips for a query (or, with none, lists the chips'
// types active first, then past, each newest or soonest first).
func (c *Core) rankedTracking(in hubSearchIn, fq string, types []string) ([]*ranked, error) {
	if fq == "" && len(types) == 0 {
		return nil, nil
	}
	want := map[string]bool{}
	for _, t := range types {
		want[t] = true
	}
	rows, err := c.trackingRows(c.ctx)
	if err != nil {
		return nil, err
	}
	now := in.now
	byConv := map[int64]*trackingRow{}
	var out []*ranked
	for _, r := range rows {
		byConv[r.conv] = r
		typ := trk.TypeOfStatus(r.kind, r.d.Status)
		if len(want) > 0 && !want[typ] || in.scoped && !in.inConvs[r.conv] {
			continue
		}
		label, tone := trk.StatusOf(&r.d)
		hit := &TrackingHit{ConversationID: r.conv, Kind: r.kind, Summary: trackingSummary(r.title, label), Status: label, Tone: tone,
			Active: r.active(now)}
		var sc float64
		if fq == "" {
			sc = browseScore(hit.Active, r.start, now)
		} else {
			m, f, matched := matchTracking(&r.d, r.title, fq, in.query)
			if m == 0 {
				continue
			}
			hit.Matched = matched
			cl := 0.0
			if hit.Active {
				cl = closeTrackingActive
			}
			sc = score("tracking", m, f, cl, 0)
		}
		out = append(out, &ranked{res: &RankedResult{Kind: "tracking", Type: typ, Score: sc, Tracking: hit}, ts: r.start, name: r.title})
	}
	if len(want) == 0 || want[TypeTrips] {
		trips, err := c.tripChats(byConv)
		if err != nil {
			return nil, err
		}
		for _, g := range trips {
			// A trip chat is its own item; in scope when it or one of its legs is.
			if in.scoped && !in.inConvs[g.conv] && !anyIn(g.legs, in.inConvs) {
				continue
			}
			hit := &TrackingHit{ConversationID: g.conv, Kind: "trip", Summary: g.title, Active: g.active}
			var sc float64
			if fq == "" {
				sc = browseScore(g.active, g.start, now)
			} else {
				m, f := nameMatch(people.Fold(g.title), fq), fieldName
				// A trip is also found by what its legs are found by.
				for _, conv := range g.legs {
					if r := byConv[conv]; r != nil {
						if lm, lf, _ := matchTracking(&r.d, r.title, fq, in.query); lm*lf*0.9 > m*f {
							m, f = lm*0.9, lf
						}
					}
				}
				if m == 0 {
					continue
				}
				cl := 0.0
				if g.active {
					cl = closeTrackingActive
				}
				sc = score("tracking", m, f, cl, 0)
			}
			out = append(out, &ranked{res: &RankedResult{Kind: "tracking", Type: TypeTrips, Score: sc, Tracking: hit}, ts: g.start, name: g.title})
		}
	}
	return out, nil
}

// tripChat is a trip's own chat (tracking.md "Trips") with its legs' chats.
type tripChat struct {
	conv, start int64
	title       string
	legs        []int64
	active      bool
}

// tripChats lists the trip chats with their legs, active while any leg is.
func (c *Core) tripChats(byConv map[int64]*trackingRow) ([]*tripChat, error) {
	rows, err := c.reads.DB.QueryContext(c.ctx, `SELECT t.trip_conversation_id, c.title, t.conversation_id FROM most_tracking_trip t
		JOIN most_conversation c ON c.id = t.trip_conversation_id ORDER BY t.trip_conversation_id, t.conversation_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	now := time.Now().UnixMilli()
	var out []*tripChat
	byTrip := map[int64]*tripChat{}
	for rows.Next() {
		var trip, leg int64
		var title string
		if err = rows.Scan(&trip, &title, &leg); err != nil {
			return nil, err
		}
		g := byTrip[trip]
		if g == nil {
			g = &tripChat{conv: trip, title: title}
			byTrip[trip] = g
			out = append(out, g)
		}
		g.legs = append(g.legs, leg)
		if r := byConv[leg]; r != nil {
			g.active = g.active || r.active(now)
			if g.start == 0 || r.start > 0 && r.start < g.start {
				g.start = r.start
			}
		}
	}
	return out, rows.Err()
}

// browseScore orders a chip's list with no query: active items first, the soonest upcoming (or
// newest) first; then past ones, newest first.
func browseScore(active bool, start, now int64) float64 {
	day := float64(24 * time.Hour / time.Millisecond)
	if active {
		return 100 + 50/(1+abs64(float64(start-now))/day)
	}
	return 50 * recency(start, now)
}

func abs64(x float64) float64 {
	if x < 0 {
		return -x
	}
	return x
}

func anyIn(ids []int64, set map[int64]bool) bool {
	for _, id := range ids {
		if set[id] {
			return true
		}
	}
	return false
}

// trackingSummary is the status card's one line: the chat's title and the status.
func trackingSummary(title, status string) string {
	if status == "" || status == "Tracking" || strings.Contains(title, status) {
		return title
	}
	return title + " · " + status
}
