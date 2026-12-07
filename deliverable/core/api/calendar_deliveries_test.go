package api

import (
	"encoding/json"
	"testing"
	"time"

	"most/core/store"
	trk "most/core/tracking"
)

func TestCalendarDeliveryEstimatesUseCurrentScopedTrackingEvidence(t *testing.T) {
	local := func(day string) time.Time {
		t.Helper()
		d, err := time.Parse(time.DateOnly, day)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	today := local("2026-12-02")
	third := local("2026-12-03")
	fourth := local("2026-12-04")
	c, _ := newBareCoreWith(t, func() time.Time { return today }, time.UTC)
	ctx := c.ctx

	const home = "gmail:home@example.com"
	const work = "gmail:work@example.com"
	const tracking = "tracking:device"
	for _, a := range []store.Account{
		{ID: home, Network: "gmail", Kind: "email"},
		{ID: work, Network: "gmail", Kind: "email"},
		{ID: tracking, Network: "tracking", Kind: "source"},
	} {
		if err := c.Store.UpsertAccount(ctx, &a); err != nil {
			t.Fatal(err)
		}
	}
	workProfile, err := c.Store.CreateProfile(ctx, "Work", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err = c.Store.SetAccountMember(ctx, workProfile.ID, work, true); err != nil {
		t.Fatal(err)
	}

	sql := func(q string, args ...any) int64 {
		t.Helper()
		res, err := c.Store.DB.ExecContext(ctx, q, args...)
		if err != nil {
			t.Fatal(err)
		}
		id, err := res.LastInsertId()
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	makeTracking := func(native, kind string) (int64, int64) {
		t.Helper()
		convID, _, err := c.Store.EnsureConversation(ctx, native, tracking, "group")
		if err != nil {
			t.Fatal(err)
		}
		rowID := sql(`INSERT INTO most_tracking(conversation_id, kind, created_ts, updated_ts) VALUES (?, ?, ?, ?)`,
			convID, kind, today.UnixMilli(), today.UnixMilli())
		return convID, rowID
	}
	createSource := func(native string, rowID int64, kind, account, status, title string, start, end time.Time, date string, ts int64, number string, authenticated bool) int64 {
		t.Helper()
		sourceConversation, _, err := c.Store.EnsureConversation(ctx, "mail-"+native, account, "email_thread")
		if err != nil {
			t.Fatal(err)
		}
		if err := c.Store.SetConversationTitle(ctx, sourceConversation, title+" notice"); err != nil {
			t.Fatal(err)
		}
		item := &store.Item{AccountID: account, ConversationID: sourceConversation, Kind: "email", NativeID: native, TS: ts}
		if _, err := c.Store.InsertItem(ctx, item, false); err != nil {
			t.Fatal(err)
		}
		f := trk.Finding{Method: trk.MethodRules}
		f.Kind, f.Status, f.Store, f.ExpectedDate = kind, status, title, date
		if !start.IsZero() {
			f.ExpectedTS = start.UnixMilli()
		}
		if !end.IsZero() {
			f.ExpectedEnd, f.ExpectedWindow = end.UnixMilli(), true
		}
		if number != "" {
			f.Parcels = []trk.Parcel{{Carrier: "ups", Number: number}}
		}
		raw, err := json.Marshal(f)
		if err != nil {
			t.Fatal(err)
		}
		sql(`INSERT INTO most_tracking_source(tracking_id, item_native_id, ts, authenticated, method, finding)
			VALUES (?, ?, ?, ?, ?, ?)`, rowID, native, ts, authenticated, trk.MethodRules, string(raw))
		return item.ID
	}
	now := today.UnixMilli()
	foldedOrder, orderRow := makeTracking("order-source", trk.KindOrder)
	estimateSource := createSource("home-order", orderRow, trk.KindOrder, home, trk.StageOrdered, "Home order", third, time.Time{}, "2026-12-03", now, "", true)
	createSource("work-order", orderRow, trk.KindOrder, work, trk.StageOrdered, "Work order", third.Add(9*time.Hour), third.Add(20*time.Hour), "", now+1, "", true)

	missing, row := makeTracking("parcel-missing", trk.KindDelivery)
	createSource("unknown-date", row, trk.KindDelivery, home, trk.StageShipped, "No date", time.Time{}, time.Time{}, "", now, "", true)
	createSource("unverified-date", row, trk.KindDelivery, home, trk.StageShipped, "Unverified date", fourth, time.Time{}, "2026-12-04", now+1, "", false)
	updated, row := makeTracking("parcel-moved", trk.KindDelivery)
	createSource("old-date", row, trk.KindDelivery, work, trk.StageShipped, "Moved shipment", third, time.Time{}, "2026-12-03", now, "", true)
	movedSource := createSource("moved", row, trk.KindDelivery, work, trk.StageInTransit, "Moved shipment", fourth.Add(13*time.Hour), fourth.Add(15*time.Hour), "", now+1, "1ZFIXTURE111", true)

	deduped, ord := makeTracking("order-linked", trk.KindOrder)
	sql(`INSERT INTO most_tracking_key(tracking_id,type,value) VALUES (?, 'order','fixture:order')`, ord)
	createSource("linked-order", ord, trk.KindOrder, work, trk.StageOrdered, "Several parcels", third, time.Time{}, "2026-12-03", now, "", true)
	var parcels []int64
	for i, name := range []string{"first-parcel", "second-parcel"} {
		parcel, row := makeTracking(name, trk.KindDelivery)
		sql(`INSERT INTO most_tracking_key(tracking_id,type,value) VALUES (?, 'order','fixture:order')`, row)
		start := third.Add(time.Duration(i+10) * time.Hour)
		createSource("mail-"+name, row, trk.KindDelivery, work, trk.StageInTransit, "Parcel "+name, start, start.Add(time.Hour), "", now, name, true)
		parcels = append(parcels, parcel)
	}

	gone := []int64{missing, deduped}
	for _, closed := range []string{trk.StageDelivered, trk.StatusCancelled, "archived", "elapsed"} {
		conv, row := makeTracking("parcel-"+closed, trk.KindDelivery)
		status, date := trk.StageShipped, third
		switch closed {
		case "archived":
			if err := c.Store.SetConversationArchived(ctx, conv, true); err != nil {
				t.Fatal(err)
			}
		case "elapsed":
			date = today.AddDate(0, 0, -1)
		default:
			status = closed
		}
		createSource("notice-"+closed, row, trk.KindDelivery, work, status, "Closed shipment", date, time.Time{}, "", now, "", true)
		gone = append(gone, conv)
	}

	browse := func(profile string, from, until time.Time) map[int64]store.CalendarDeliveryEstimate {
		t.Helper()
		args, _ := json.Marshal(map[string]any{"profile_id": profile, "zone": "UTC", "from": from.UnixMilli(), "to": until.UnixMilli()})
		got, handled, err := c.handleCalendar("calendar.delivery_estimates", args)
		if !handled || err != nil {
			t.Fatalf("list was not handled: %v", err)
		}
		rows := map[int64]store.CalendarDeliveryEstimate{}
		for _, row := range got.([]store.CalendarDeliveryEstimate) {
			if _, duplicate := rows[row.ConversationID]; duplicate {
				t.Fatalf("duplicate estimate: %+v", row)
			}
			rows[row.ConversationID] = row
		}
		return rows
	}

	homeRows := browse(store.GlobalProfile, third, fourth)
	a := homeRows[foldedOrder]
	if len(homeRows) != 1 || !a.AllDay || a.Start != third.UnixMilli() || a.End != fourth.UnixMilli() ||
		a.Title != "Home order" || a.Source == nil || a.Source.ItemID != estimateSource {
		t.Fatalf("Global exceeded its date-only evidence: %+v", homeRows)
	}
	workRows := browse(workProfile.ID, third, fourth.AddDate(0, 0, 1))
	b := workRows[foldedOrder]
	if len(workRows) != 4 || b.AllDay || b.Start != third.Add(9*time.Hour).UnixMilli() || b.End != third.Add(20*time.Hour).UnixMilli() || b.Title != "Work order" {
		t.Fatalf("work window = %+v, rows %+v", b, workRows)
	}
	if m := workRows[updated]; m.Start != fourth.Add(13*time.Hour).UnixMilli() || m.Source == nil || m.Source.ItemID != movedSource {
		t.Fatalf("rescheduled parcel = %+v", m)
	}
	for _, parcel := range parcels {
		if p := workRows[parcel]; len(p.Parcels) != 1 || p.Parcels[0].Carrier != "UPS" {
			t.Fatalf("missing individual parcel detail: %+v", p)
		}
	}
	for _, id := range gone {
		if got, found := workRows[id]; found {
			t.Fatalf("unexpected estimate: %+v", got)
		}
	}
	if _, exists := browse(workProfile.ID, third, fourth)[updated]; exists {
		t.Fatal("previous parcel date still listed")
	}
	if historical := browse(workProfile.ID, time.Unix(-86_400, 0), time.Unix(0, 0)); len(historical) != 0 {
		t.Fatal("historical day with an epoch boundary acquired future estimates")
	}
	if err := c.Store.DeleteItemForMe(ctx, "home-order"); err != nil {
		t.Fatal(err)
	}
	if removed := browse(store.GlobalProfile, third, fourth); len(removed) != 0 {
		t.Fatal("locally removed source still contributed an estimate")
	}
	detailArgs, _ := json.Marshal(map[string]any{"profile_id": store.GlobalProfile, "zone": "UTC", "conversation_id": updated})
	if got, ok, err := c.handleCalendar("calendar.delivery_estimate", detailArgs); !ok || err != nil || got != nil {
		t.Fatalf("profile leaked a shipment through detail route: %v %v %v", got, ok, err)
	}
}
