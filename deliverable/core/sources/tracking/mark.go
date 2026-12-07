package tracking

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"most/core/store"
	trk "most/core/tracking"
)

// Mark delivered (tracking.md "Delivery"): when no message says a parcel arrived, the user can.
// The mark is stored as the chat's own source, so folding, the backfill and re-reading keep it, and
// a real status that arrives later replaces it (trk.Fold).

// ErrCannotMarkDelivered is a chat that is not an active delivery, or one already delivered or
// cancelled.
var ErrCannotMarkDelivered = errors.New("only an active delivery not yet delivered can be marked delivered")

// canMarkDelivered reports whether a stored delivery offers Mark delivered.
func (e *Engine) canMarkDelivered(ctx context.Context, r *row) bool {
	if r == nil || r.kind != trk.KindDelivery {
		return false
	}
	if r.card.Status == trk.StageDelivered || r.card.Status == trk.StatusCancelled {
		return false
	}
	var archived bool
	_ = e.st().DB.QueryRowContext(ctx, `SELECT archived_ts > 0 FROM most_tracking WHERE id = ?`, r.id).Scan(&archived)
	return !archived
}

// MarkDelivered marks a delivery chat Delivered now, as the user's own statement, and adds a
// "Marked delivered" item to it. It never notifies.
func (e *Engine) MarkDelivered(ctx context.Context, convID int64) error {
	id := e.RowOfConversation(ctx, convID)
	if id == 0 {
		return ErrCannotMarkDelivered
	}
	r, err := e.loadRow(ctx, id)
	if err != nil {
		return err
	}
	if !e.canMarkDelivered(ctx, r) {
		return ErrCannotMarkDelivered
	}
	now := e.o.Now().UnixMilli()
	f := trk.MarkedDelivered(now)
	fj, _ := json.Marshal(f)
	st := e.st()
	if _, err = st.DB.ExecContext(ctx, `INSERT OR REPLACE INTO most_tracking_source (tracking_id, item_native_id, ts, authenticated, method, finding)
		VALUES (?, ?, ?, 1, ?, ?)`, id, trk.MarkedDeliveredSource, now, trk.MethodUser, string(fj)); err != nil {
		return err
	}
	if _, _, err = e.recompute(ctx, id); err != nil {
		return err
	}
	payload, _ := json.Marshal(map[string]any{
		"source": "user", "authenticated": true, "method": trk.MethodUser,
		"status": trk.StageDelivered, "status_label": trk.StatusLabel(trk.KindDelivery, trk.StageDelivered),
	})
	it := &store.Item{AccountID: AccountID, ConversationID: r.convID, Kind: "tracking",
		NativeID: fmt.Sprintf("trk/%d/%s/%d", id, trk.MarkedDeliveredSource, now), EventType: "most.tracking", TS: now,
		Summary: f.Line, Payload: payload}
	inserted, err := st.InsertItem(ctx, it, false)
	if err != nil {
		return err
	}
	if e.o.Sink != nil {
		if inserted {
			e.o.Sink.ItemAdded(ctx, it, false)
		}
		e.o.Sink.ConversationChanged(ctx, r.convID)
	}
	return nil
}
