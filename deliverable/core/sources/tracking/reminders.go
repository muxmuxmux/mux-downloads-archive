package tracking

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"most/core/store"
	trk "most/core/tracking"
)

// Reminders (tracking.md "Reminders and notifications"): check-in opens and, optionally, leave for
// the airport. They are exact schedules; each fires once, while the flight has not departed.

type reminder struct {
	id     int64
	convID int64
	kind   string // checkin or leave
	due    int64
	dep    int64
}

func (e *Engine) reminders(ctx context.Context) []reminder {
	set := e.Settings(ctx)
	if !set.Enabled || !set.CheckinReminder && !set.LeaveReminder && !set.PickupReminder && !set.ReturnReminder && !set.RideReminder &&
		!set.ReturnWindowReminder {
		return nil
	}
	now := e.o.Now().UnixMilli()
	rows, err := e.st().DB.QueryContext(ctx, `SELECT id, conversation_id, card, start_ts FROM most_tracking
		WHERE kind IN ('flight', 'car', 'ride') AND archived_ts = 0 AND status <> 'cancelled' AND (start_ts > ? OR end_ts > ?)`, now, now)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []reminder
	for rows.Next() {
		var id, conv, start int64
		var card string
		if rows.Scan(&id, &conv, &card, &start) != nil {
			continue
		}
		var d trk.Details
		_ = json.Unmarshal([]byte(card), &d)
		if d.Kind == trk.KindRide {
			// A scheduled ride: 15 minutes before its pick-up, while still ahead.
			if set.RideReminder && d.Status == trk.RideScheduled && d.Start.TS > now && len(d.Start.Local) > 10 {
				out = append(out, reminder{id, conv, "ride", d.Start.TS - int64(15*time.Minute/time.Millisecond), d.Start.TS})
			}
			continue
		}
		if d.Kind == trk.KindCar {
			// A rental: two hours before pick-up and before return, each while still ahead.
			lead := int64(2 * time.Hour / time.Millisecond)
			if set.PickupReminder && d.Start.TS > now && len(d.Start.Local) > 10 {
				out = append(out, reminder{id, conv, "pickup", d.Start.TS - lead, d.Start.TS})
			}
			if set.ReturnReminder && d.End.TS > now && len(d.End.Local) > 10 {
				out = append(out, reminder{id, conv, "return", d.End.TS - lead, d.End.TS})
			}
			continue
		}
		if start <= now {
			continue
		}
		dep := d.Depart.TS
		if dep == 0 || len(d.Depart.Local) <= 10 {
			continue
		}
		if set.CheckinReminder {
			out = append(out, reminder{id, conv, "checkin", dep - trk.CheckinWindow(d.Airline).Milliseconds(), dep})
		}
		if set.LeaveReminder {
			out = append(out, reminder{id, conv, "leave", dep - int64(set.LeaveMinutes)*60000, dep})
		}
	}
	rows.Close()
	if set.ReturnWindowReminder {
		out = append(out, e.returnWindowReminders(ctx, now)...)
	}
	kept := out[:0]
	for _, r := range out {
		if v, _ := e.st().SourceState(ctx, AccountID, fmt.Sprintf("reminded/%d/%s", r.id, r.kind)); v == "" {
			kept = append(kept, r)
		}
	}
	return kept
}

// NextReminderDue is the next reminder's time, 0 for none.
func (e *Engine) NextReminderDue(ctx context.Context) int64 {
	var next int64
	for _, r := range e.reminders(ctx) {
		if next == 0 || r.due < next {
			next = r.due
		}
	}
	return next
}

// FireReminders adds and notifies the reminders that are due; it reports how many fired.
func (e *Engine) FireReminders(ctx context.Context) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	now := e.o.Now().UnixMilli()
	n := 0
	for _, r := range e.reminders(ctx) {
		if r.due > now || r.dep <= now {
			continue
		}
		mark := fmt.Sprintf("reminded/%d/%s", r.id, r.kind)
		text := "Check-in is open"
		switch r.kind {
		case "leave":
			text = "Time to leave for the airport"
		case "pickup":
			text = "Car pick-up in 2 hours"
		case "return":
			text = "Car return in 2 hours"
		case "ride":
			text = "Ride in 15 minutes"
		case "return_window":
			text = "Return window closing in 3 days"
		}
		row, _ := e.loadRow(ctx, r.id)
		if row != nil {
			if r.kind == "checkin" && row.card.CheckinURL != "" {
				text += " · Check in from the card"
			}
			if r.kind == "pickup" || r.kind == "return" || r.kind == "ride" {
				p := row.card.From
				if r.kind == "return" {
					p = row.card.To
				}
				if place := firstNonEmpty(p.Name, p.Code); place != "" {
					text += " · " + place
				}
			}
			if r.kind == "leave" {
				text += " · departs " + time.UnixMilli(r.dep).In(zoneOr(trk.AirportZone(row.card.From.Code), e.o.Loc())).Format("15:04")
			}
		}
		payload, _ := json.Marshal(map[string]any{"source": "reminder", "status": r.kind, "status_label": text, "authenticated": true,
			"notice_due_ts": r.due})
		it := &store.Item{AccountID: AccountID, ConversationID: r.convID, Kind: "tracking", NativeID: fmt.Sprintf("trk/%d/reminder/%s", r.id, r.kind),
			EventType: "most.tracking", TS: now, Summary: text, Payload: payload}
		// The item, then its notification, then the mark: a stop before the mark finds the item
		// stored and notifies it again at the next pass (the same item, so the same notification),
		// rather than losing it.
		inserted, err := e.st().InsertItem(ctx, it, true)
		if err != nil {
			continue // not marked: tried again at the next pass
		}
		if !inserted {
			stored, err := e.st().ItemByNativeID(ctx, it.NativeID)
			if err != nil {
				continue
			}
			if stored == nil {
				_ = e.st().SetSourceState(ctx, AccountID, mark, "1")
				continue
			}
			it = stored
		}
		n++
		if e.o.Sink != nil {
			if full, err := e.st().GetItem(ctx, it.ID); err == nil && full != nil {
				it = full
			}
			e.o.Sink.ItemAdded(ctx, it, true)
			e.o.Sink.ConversationChanged(ctx, r.convID)
		}
		_ = e.st().SetSourceState(ctx, AccountID, mark, "1")
	}
	return n
}

func zoneOr(z, fallback *time.Location) *time.Location {
	if z != nil {
		return z
	}
	return fallback
}
