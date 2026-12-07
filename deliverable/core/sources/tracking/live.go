package tracking

import (
	"context"
	"encoding/json"

	trk "most/core/tracking"
)

// Android Live Updates (tracking.md "Android Live Updates"): the candidates the app decides on.

// LiveSettings are the Live Update switches (tracking.md "Core API").
type LiveSettings struct {
	LiveUpdates    bool `json:"live_updates"`
	LiveDeliveries bool `json:"live_deliveries"`
	LiveFlights    bool `json:"live_flights"`
	LiveRides      bool `json:"live_rides"`
}

// liveKindOn reports whether a kind's switch is on.
func (s LiveSettings) liveKindOn(kind string) bool {
	switch kind {
	case trk.KindDelivery:
		return s.LiveDeliveries
	case trk.KindFlight:
		return s.LiveFlights
	case trk.KindRide:
		return s.LiveRides
	}
	return false
}

// LiveCandidates lists the active deliveries, flights and rides in or near their Live Update window
// whose switch is on; none while Tracking or Live Updates are off.
func (e *Engine) LiveCandidates(ctx context.Context) ([]trk.LiveEntry, error) {
	set := e.Settings(ctx)
	out := []trk.LiveEntry{}
	if !set.Enabled || !set.LiveUpdates {
		return out, nil
	}
	rows, err := e.st().DB.QueryContext(ctx, `SELECT t.id, t.conversation_id, t.kind, t.card, t.updated_ts FROM most_tracking t
		JOIN most_conversation c ON c.id = t.conversation_id
		WHERE t.kind IN ('delivery', 'flight', 'ride', 'order') AND t.archived_ts = 0 AND c.archived = 0`)
	if err != nil {
		return nil, err
	}
	type cand struct {
		id, conv, updated int64
		d                 trk.Details
	}
	var cands, orders []cand
	now, loc := e.o.Now(), e.o.Loc()
	for rows.Next() {
		var c cand
		var kind, card string
		if rows.Scan(&c.id, &c.conv, &kind, &card, &c.updated) != nil {
			continue
		}
		_ = json.Unmarshal([]byte(card), &c.d)
		if c.d.Kind == "" {
			c.d.Kind = kind
		}
		if c.d.Kind == trk.KindOrder {
			// An order stands in for its parcel until one of its own is tracked (tracking.md "What gets
			// one"): a shop's "out for delivery" email often names no tracking number.
			c.d.Kind = trk.KindDelivery
			if c.d.ParcelStage != "" {
				c.d.Status, c.d.StatusTS = c.d.ParcelStage, c.d.ParcelStageTS
			}
			orders = append(orders, c)
			continue
		}
		if !set.liveKindOn(c.d.Kind) || !trk.LiveCandidate(&c.d, now, loc, c.updated) {
			continue
		}
		cands = append(cands, c)
	}
	rows.Close()
	for _, c := range orders {
		if !set.liveKindOn(c.d.Kind) || !trk.LiveCandidate(&c.d, now, loc, c.updated) {
			continue
		}
		if len(e.orderParcels(ctx, c.id)) > 0 {
			continue
		}
		cands = append(cands, c)
	}
	for _, c := range cands {
		card := trk.BuildCard(c.conv, &c.d, loc)
		entry := trk.LiveEntryOf(card, &c.d, loc, c.updated)
		entry.Line = e.latestLine(ctx, c.id)
		if conv, err := e.st().GetConversation(ctx, c.conv); err == nil && conv != nil {
			entry.Avatar = e.st().ChatPicture(ctx, conv)
		}
		out = append(out, entry)
	}
	return out, nil
}

// latestLine is the newest source's one-line change ("Delivery attempt failed"), "" for none.
func (e *Engine) latestLine(ctx context.Context, id int64) string {
	var raw string
	if e.st().DB.QueryRowContext(ctx, `SELECT finding FROM most_tracking_source WHERE tracking_id = ? ORDER BY ts DESC LIMIT 1`, id).
		Scan(&raw) != nil {
		return ""
	}
	var f trk.Finding
	if json.Unmarshal([]byte(raw), &f) != nil {
		return ""
	}
	return f.Line
}
