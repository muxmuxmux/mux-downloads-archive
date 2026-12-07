package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"sort"
	"strings"
	"time"

	trk "most/core/tracking"
)

// CalendarDeliveryEstimate is a read-only projection of a current Tracking delivery or order.
type CalendarDeliveryEstimate struct {
	ConversationID int64                    `json:"conversation_id"`
	Title          string                   `json:"title"`
	Start          int64                    `json:"start"`
	End            int64                    `json:"end"`
	AllDay         bool                     `json:"all_day"`
	Status         string                   `json:"status"`
	Order          string                   `json:"order,omitempty"`
	Parcels        []CalendarDeliveryParcel `json:"parcels,omitempty"`
	Source         *CalendarDeliverySource  `json:"source,omitempty"`
	Evidence       string                   `json:"evidence"`
}

type CalendarDeliveryParcel struct {
	Carrier string `json:"carrier,omitempty"`
	Number  string `json:"number"`
}

type CalendarDeliverySource struct {
	ItemID         int64  `json:"item_id"`
	ConversationID int64  `json:"conversation_id"`
	Title          string `json:"title"`
	Network        string `json:"network"`
}

type calendarDeliveryFinding struct {
	value  trk.Evidence
	source *CalendarDeliverySource
}

type calendarDeliveryRow struct {
	id            int64
	conversation  int64
	kind          string
	archived      bool
	visibleSource bool
	mixedSources  bool
	findings      []calendarDeliveryFinding
}

// CalendarDeliveryEstimates reads orders and parcels from a single local snapshot. Tracking
// combines sources across accounts, so the stored global card cannot be used in a scoped view.
func (s *Store) CalendarDeliveryEstimates(ctx context.Context, profileID string, from, to int64,
	now time.Time, recordedZone, displayZone *time.Location) ([]CalendarDeliveryEstimate, error) {
	snapshot, done, err := s.readSnapshot(ctx)
	if err != nil {
		return nil, err
	}
	defer done()

	estimates := []CalendarDeliveryEstimate{}
	var enabled string
	err = snapshot.queryer().QueryRowContext(ctx, `SELECT value FROM most_pref WHERE scope = 'tracking' AND key = 'enabled'`).Scan(&enabled)
	if err != nil && err != sql.ErrNoRows {
		return nil, err
	}
	if enabled == "0" {
		return estimates, nil
	}

	accounts, all, err := snapshot.ProfileAccounts(ctx, profileID)
	if err != nil {
		return nil, err
	}
	if !all && len(accounts) == 0 {
		return estimates, nil
	}
	var membership *Membership
	if !all {
		membership, err = snapshot.LoadMembership(ctx)
		if err != nil {
			return nil, err
		}
	}

	deliveries, err := snapshot.calendarDeliveryRows(ctx, accounts, all, membership, profileID)
	if err != nil {
		return nil, err
	}
	hasParcel, err := snapshot.calendarOrdersWithParcels(ctx, deliveries)
	if err != nil {
		return nil, err
	}
	for _, row := range deliveries {
		if !row.visibleSource || row.archived || hasParcel[row.id] {
			continue
		}
		evidence := make([]trk.Evidence, 0, len(row.findings))
		var eta calendarDeliveryFinding
		for _, finding := range row.findings {
			// A tracking service or manual update belongs to the tracked record as a whole.
			// Apply it in a profile only when all source messages for that record are visible.
			if finding.source == nil && row.mixedSources {
				continue
			}
			evidence = append(evidence, finding.value)
			if finding.value.Finding.ExpectedTS > 0 {
				eta = finding
			}
		}
		details := trk.Fold(evidence)
		if details.Food || trk.ReturnOpen(details.Status) || details.Status == trk.Refunded ||
			details.Status == trk.StageDelivered || details.Status == trk.StatusCancelled ||
			details.Status == trk.StagePickup || details.Status == trk.StageException {
			continue
		}
		start, end, allDay := trk.DeliveryEstimate(details, recordedZone, displayZone)
		if start <= 0 || end <= now.UnixMilli() || from != to && (start >= to || end <= from) {
			continue
		}
		label, _ := trk.StatusOf(&details)
		title := strings.TrimPrefix(strings.TrimPrefix(trk.Title(&details), "📦 "), "🛍️ ")
		estimate := CalendarDeliveryEstimate{ConversationID: row.conversation, Title: title,
			Start: start, End: end, AllDay: allDay, Status: label, Order: details.Order, Source: eta.source,
			Evidence: "Tracking service"}
		if eta.source != nil {
			estimate.Evidence = "Source email"
			if eta.source.Network == "gmessages" {
				estimate.Evidence = "Source text"
			}
		}
		for _, parcel := range details.Parcels {
			p := CalendarDeliveryParcel{Carrier: parcel.Carrier, Number: parcel.Number}
			if c := trk.CarrierByID(parcel.Carrier); c != nil {
				p.Carrier = c.Name
			}
			estimate.Parcels = append(estimate.Parcels, p)
		}
		estimates = append(estimates, estimate)
	}
	sort.Slice(estimates, func(i, j int) bool {
		a, b := estimates[i], estimates[j]
		if a.Start == b.Start {
			return a.ConversationID < b.ConversationID
		}
		return a.Start < b.Start
	})
	return estimates, nil
}

func (s *Store) calendarDeliveryRows(ctx context.Context, accounts map[string]bool, all bool,
	membership *Membership, profileID string) (map[int64]*calendarDeliveryRow, error) {
	rows, err := s.queryer().QueryContext(ctx, `
		SELECT t.id, t.conversation_id, t.kind, c.archived, f.ts, f.finding, f.method, f.item_native_id,
			COALESCE(i.id, 0), COALESCE(ic.id, 0), COALESCE(ic.title, ''), COALESCE(a.network, ''),
			COALESCE(a.id, ''), COALESCE(ic.kind, ''), COALESCE(ic.thread_kind, ''),
			ic.thread_person_id, ic.thread_group_id
		FROM most_tracking t
		JOIN most_conversation c ON c.id = t.conversation_id
		JOIN most_tracking_source f ON f.tracking_id = t.id AND f.authenticated = 1
		LEFT JOIN most_item i ON i.native_id = f.item_native_id AND i.kind IN ('email', 'message')
			AND i.relation_type = ''
			AND NOT EXISTS (SELECT 1 FROM most_item r WHERE r.relates_to = i.native_id
				AND r.conversation_id = i.conversation_id AND r.relation_type = 'redaction'
				AND r.send_status IN ('', 'sent', 'delivered', 'read'))
		LEFT JOIN most_conversation ic ON ic.id = i.conversation_id AND ic.account_id = i.account_id
		LEFT JOIN most_account a ON a.id = ic.account_id
		WHERE t.kind IN ('delivery', 'order')
		ORDER BY t.id, f.ts, f.item_native_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := map[int64]*calendarDeliveryRow{}
	for rows.Next() {
		var r calendarDeliveryRow
		var ts int64
		var payload, method, nativeID string
		var itemID int64
		var thread Conversation
		var person, group sql.NullInt64
		if err := rows.Scan(&r.id, &r.conversation, &r.kind, &r.archived, &ts, &payload, &method, &nativeID,
			&itemID, &thread.ID, &thread.Title, &thread.Network, &thread.AccountID,
			&thread.Kind, &thread.ThreadKind, &person, &group); err != nil {
			return nil, err
		}
		row := out[r.id]
		if row == nil {
			row = &r
			out[r.id] = row
		}
		var source *CalendarDeliverySource
		if itemID > 0 {
			if person.Valid {
				thread.ThreadPersonID = &person.Int64
			}
			if group.Valid {
				thread.ThreadGroupID = &group.Int64
			}
			if thread.AccountID == "" || !all && (!accounts[thread.AccountID] || !membership.In(&thread, profileID)) {
				row.mixedSources = true
				continue
			}
			source = &CalendarDeliverySource{ItemID: itemID, ConversationID: thread.ID, Title: thread.Title, Network: thread.Network}
		} else if !(method == "service" || method == trk.MethodUser && nativeID == trk.MarkedDeliveredSource) {
			row.mixedSources = true
			continue
		}
		var finding trk.Finding
		if json.Unmarshal([]byte(payload), &finding) == nil && finding.Kind == row.kind {
			row.visibleSource = row.visibleSource || source != nil
			row.findings = append(row.findings, calendarDeliveryFinding{value: trk.Evidence{TS: ts, Finding: finding},
				source: source})
		}
	}
	return out, rows.Err()
}

func (s *Store) calendarOrdersWithParcels(ctx context.Context, deliveries map[int64]*calendarDeliveryRow) (map[int64]bool, error) {
	// The exact key relations used by Tracking's order card.
	rows, err := s.queryer().QueryContext(ctx, `
		SELECT DISTINCT t.id, parcel.id FROM most_tracking t
		JOIN most_tracking_key k ON k.tracking_id = t.id
		JOIN most_tracking_key d ON (k.type = 'order' AND d.type = 'order' OR k.type = 'oref' AND d.type = 'cref') AND d.value = k.value
		JOIN most_tracking parcel ON parcel.id = d.tracking_id AND parcel.kind = 'delivery'
		WHERE t.kind = 'order' AND k.type IN ('order', 'oref')`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	linked := map[int64]bool{}
	for rows.Next() {
		var order, parcel int64
		if err := rows.Scan(&order, &parcel); err != nil {
			return nil, err
		}
		if row := deliveries[parcel]; row != nil && row.visibleSource {
			linked[order] = true
		}
	}
	return linked, rows.Err()
}
