package tracking

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	trk "most/core/tracking"
)

// Shopping (shopping.md): an order gathers its store's emails and lists its parcels, the
// deliveries with its order number; returns get a return-by date and an optional reminder.

// orderParcels are the deliveries an order holds: the ones sharing its order key.
func (e *Engine) orderParcels(ctx context.Context, id int64) []trk.TripLeg {
	// The same order key, or a carrier's reference that is the order number.
	rows, err := e.st().DB.QueryContext(ctx, `SELECT DISTINCT t.conversation_id, t.card FROM most_tracking_key k
		JOIN most_tracking_key d ON (k.type = 'order' AND d.type = 'order' OR k.type = 'oref' AND d.type = 'cref') AND d.value = k.value
		JOIN most_tracking t ON t.id = d.tracking_id AND t.kind = 'delivery'
		WHERE k.tracking_id = ? AND k.type IN ('order', 'oref') ORDER BY t.start_ts, t.id`, id)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []trk.TripLeg
	for rows.Next() {
		var conv int64
		var card string
		if rows.Scan(&conv, &card) != nil {
			continue
		}
		var d trk.Details
		_ = json.Unmarshal([]byte(card), &d)
		d.Kind = trk.KindDelivery
		label, tone := trk.StatusOf(&d)
		what, code := "Parcel", ""
		if len(d.Parcels) > 0 {
			code = d.Parcels[0].Number
			if c := trk.CarrierByID(d.Parcels[0].Carrier); c != nil {
				what = c.Name
			}
		}
		out = append(out, trk.TripLeg{ConversationID: conv, Kind: trk.KindDelivery, What: what, Code: code, Status: label, Tone: tone,
			When: deliveredOrExpected(&d, e.o.Loc())})
	}
	return out
}

func deliveredOrExpected(d *trk.Details, loc *time.Location) string {
	switch {
	case d.DeliveredTS > 0:
		return "Delivered " + time.UnixMilli(d.DeliveredTS).In(loc).Format("Mon 2 Jan")
	case d.ExpectedTS > 0:
		return "ETA " + time.UnixMilli(d.ExpectedTS).In(loc).Format("Mon 2 Jan")
	}
	return ""
}

// orderOfDelivery is the order chat a delivery belongs to, 0 for none.
func (e *Engine) orderOfDelivery(ctx context.Context, id int64) int64 {
	var conv int64
	_ = e.st().DB.QueryRowContext(ctx, `SELECT t.conversation_id FROM most_tracking_key k
		JOIN most_tracking_key o ON (k.type = 'order' AND o.type = 'order' OR k.type = 'cref' AND o.type = 'oref') AND o.value = k.value
		JOIN most_tracking t ON t.id = o.tracking_id AND t.kind = 'order'
		WHERE k.tracking_id = ? AND k.type IN ('order', 'cref') ORDER BY t.id LIMIT 1`, id).Scan(&conv)
	return conv
}

// orderDelivered is when an order was delivered: its own notice, or its last parcel's.
func (e *Engine) orderDelivered(ctx context.Context, id int64, d *trk.Details) int64 {
	if d.DeliveredTS > 0 {
		return d.DeliveredTS
	}
	var done sql.NullInt64
	_ = e.st().DB.QueryRowContext(ctx, `SELECT MAX(t.done_ts) FROM most_tracking_key k
		JOIN most_tracking_key d ON (k.type = 'order' AND d.type = 'order' OR k.type = 'oref' AND d.type = 'cref') AND d.value = k.value
		JOIN most_tracking t ON t.id = d.tracking_id AND t.kind = 'delivery'
		WHERE k.tracking_id = ? AND k.type IN ('order', 'oref')`, id).Scan(&done)
	return done.Int64
}

// decorateOrder adds an order's parcels and return window to its card, and a delivery's order link.
func (e *Engine) decorateOrder(ctx context.Context, id int64, r *row, c *trk.Card) {
	switch r.kind {
	case trk.KindOrder:
		c.Legs = append(c.Legs, e.orderParcels(ctx, id)...)
		if by, est := trk.ReturnWindow(&r.card, e.orderDelivered(ctx, id, &r.card)); by > 0 && r.card.Status != trk.Refunded {
			v := time.UnixMilli(by).In(e.o.Loc()).Format("Mon 2 Jan")
			if est {
				v += " (estimated: the store's usual window)"
			}
			c.Rows = append(c.Rows, trk.CardRow{Label: "Return by", Value: v})
			c.ReturnBy, c.ReturnEstimated = by, est
		}
		if len(c.Legs) == 1 {
			// One parcel: its stage on the pill's mini graph.
			if pr, _ := e.loadRow(ctx, e.RowOfConversation(ctx, c.Legs[0].ConversationID)); pr != nil {
				c.Brief.Stage = trk.StageRank(pr.card.Status)
			}
		}
	case trk.KindDelivery:
		c.OrderConversationID = e.orderOfDelivery(ctx, id)
	}
	if r.kind == trk.KindListing || r.kind == trk.KindOrder {
		c.ReplyConversationID = e.replyThread(ctx, id, r.kind)
	}
}

// replyThread is the email thread of a listing's latest message, or of an order's latest seller
// message, where Reply by email opens; 0 for none. most never answers on its own.
func (e *Engine) replyThread(ctx context.Context, id int64, kind string) int64 {
	q := `SELECT i.conversation_id FROM most_tracking_source s JOIN most_item i ON i.native_id = s.item_native_id
		WHERE s.tracking_id = ? AND i.kind = 'email'`
	if kind == trk.KindOrder {
		q += ` AND s.finding LIKE '%"line":"Seller message"%'`
	}
	var conv int64
	_ = e.st().DB.QueryRowContext(ctx, q+` ORDER BY s.ts DESC LIMIT 1`, id).Scan(&conv)
	return conv
}

// weakPaymentMatch finds the order a PayPal or Klarna receipt pays for: the merchant is the store,
// the amounts are equal, and the order was placed within three days (shopping.md "Stores").
func (e *Engine) weakPaymentMatch(ctx context.Context, ts int64, f *trk.Details) int64 {
	if f.Payment == "" || f.Total == "" {
		return 0
	}
	day := int64(24 * time.Hour / time.Millisecond)
	rows, err := e.st().DB.QueryContext(ctx, `SELECT t.id, t.card, t.created_ts,
			(SELECT MIN(s.ts) FROM most_tracking_source s WHERE s.tracking_id = t.id)
		FROM most_tracking t WHERE t.kind = 'order'`)
	if err != nil {
		return 0
	}
	defer rows.Close()
	var found int64
	n := 0
	for rows.Next() {
		var id, created int64
		var first sql.NullInt64
		var card string
		if rows.Scan(&id, &card, &created, &first) != nil {
			continue
		}
		var d trk.Details
		_ = json.Unmarshal([]byte(card), &d)
		at := first.Int64
		if d.Payment != "" || d.Total != f.Total || !trk.SameStore(f.Store, &d) || at == 0 || ts < at-3*day || ts > at+3*day {
			continue
		}
		found, n = id, n+1
	}
	if n != 1 {
		return 0
	}
	return found
}

// returnWindowReminders are the "return window closing" reminders: three days before the return-by
// date of an order not yet returned (off by default).
func (e *Engine) returnWindowReminders(ctx context.Context, now int64) []reminder {
	rows, err := e.st().DB.QueryContext(ctx, `SELECT id, conversation_id, card FROM most_tracking WHERE kind = 'order' AND archived_ts = 0`)
	if err != nil {
		return nil
	}
	type cand struct {
		id, conv int64
		d        trk.Details
	}
	var cs []cand
	for rows.Next() {
		var c cand
		var card string
		if rows.Scan(&c.id, &c.conv, &card) == nil {
			_ = json.Unmarshal([]byte(card), &c.d)
			cs = append(cs, c)
		}
	}
	rows.Close()
	var out []reminder
	day := int64(24 * time.Hour / time.Millisecond)
	for _, c := range cs {
		if trk.ReturnOpen(c.d.Status) || c.d.Status == trk.Refunded || c.d.Status == trk.StatusCancelled {
			continue
		}
		by, _ := trk.ReturnWindow(&c.d, e.orderDelivered(ctx, c.id, &c.d))
		if by > now {
			out = append(out, reminder{c.id, c.conv, "return_window", by - 3*day, by})
		}
	}
	return out
}

// orderArchiveDue is when an order, a price watch or a listing is archived (shopping.md
// "Orders"): food the day after, an order 30 days after its last update unless a return is open,
// a price watch or listing 30 days after its last message. 0 for not yet.
func orderArchiveDue(kind, status string, food bool, last, done int64) int64 {
	day := int64(24 * time.Hour / time.Millisecond)
	switch {
	case last == 0:
		return 0
	case kind == trk.KindOrder && trk.ReturnOpen(status):
		return 0
	case kind == trk.KindOrder && food:
		return max(last, done) + day
	}
	return max(last, done) + 30*day
}
