package api

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/event"

	"most/core/localmx"
	"most/core/sources/devicecalendar"
	"most/core/store"
)

func TestCalendarDirectNoticeRequiresSavedEventAndReplaysConfirmation(t *testing.T) {
	c, _ := newBareCore(t)
	room := func(native string) string {
		return localmx.RoomIDFor("whatsapp", networkid.PortalKey{ID: networkid.PortalID(native), Receiver: "1"}).String()
	}
	groupRoom, dmRoom := room("fixture@g.us"), room("alice-fixture@s.whatsapp.net")
	group := groupConversation(t, c, groupRoom, "Readers")
	person := broadcastPerson(t, c, "Alice", "alice-fixture", true)
	convs, _, err := c.Store.PersonConversations(c.ctx, person)
	if err != nil || len(convs) != 1 {
		t.Fatalf("person chats: %v, %v", convs, err)
	}
	dm := convs[0].ID
	if _, err := c.Store.DB.ExecContext(c.ctx, `UPDATE most_conversation SET native_id = ? WHERE id = ?`, dmRoom, dm); err != nil {
		t.Fatal(err)
	}
	mxid := localmx.GhostMXID("whatsapp", "alice-fixture").String()
	if _, err := c.Store.DB.ExecContext(c.ctx, `UPDATE most_identity SET mxid = ? WHERE network = 'whatsapp' AND native_id = 'alice-fixture'`, mxid); err != nil {
		t.Fatal(err)
	}
	state, _ := json.Marshal(event.MemberEventContent{Membership: event.MembershipJoin, Displayname: "Alice"})
	for _, native := range []string{dmRoom, groupRoom} {
		if err := c.Store.PutState(c.ctx, &store.StateEvent{RoomID: native, Type: event.StateMember.Type, StateKey: mxid, Content: state}); err != nil {
			t.Fatal(err)
		}
	}
	calendar := devicecalendar.Calendar{ID: "14", AccountName: "alice@example.com", AccountType: "test", Name: "Personal", Access: 700, Visible: true}
	call(t, c, "calendar.device_sync", devicecalendar.Request{Network: devicecalendar.NetworkAndroid, Calendars: []devicecalendar.Calendar{calendar}})
	start := time.Now().AddDate(0, 2, 0).Truncate(time.Minute)
	e := calendarNoticeEvent{
		ProfileID: store.EverythingProfile, CalendarAccountID: devicecalendar.AccountID(devicecalendar.NetworkAndroid, calendar.AccountType, calendar.AccountName),
		CalendarID: calendar.ID, EventID: "42", UID: "fictional-event@example.com", OccurrenceStart: start.UnixMilli(),
	}
	proof := calendarNoticeProof{calendarNoticeEvent: e, Title: "Book club", Start: start.UnixMilli(), End: start.Add(time.Hour).UnixMilli(), TZ: "UTC"}
	roster, err := c.calendarGroupInviteCandidates(calendarGroupInviteParams{GroupID: group, ProfileID: e.ProfileID})
	if err != nil || len(roster.Members) != 1 || len(roster.Members[0].Routes) != 1 {
		t.Fatalf("fixture roster: %+v, %v", roster, err)
	}
	p := calendarNoticePreviewParams{calendarNoticeEvent: e, GroupID: group, ConversationID: group,
		Recipients: []calendarNoticeSelection{{roster.Members[0].Key, dm}}}
	if err := callErr(c, "calendar.direct_notice_preview", p); err == "" {
		t.Fatal("accepted a preview without a verified save")
	}
	call(t, c, "calendar.direct_notice_record_save", proof)
	call(t, c, "calendar.direct_notice_record_save", proof)
	changed := proof
	changed.Title = "A different event"
	if err := callErr(c, "calendar.direct_notice_record_save", changed); err == "" {
		t.Fatal("replaced the original proof")
	}
	p.UID = "wrong@example.com"
	if err := callErr(c, "calendar.direct_notice_preview", p); err == "" {
		t.Fatal("accepted a mismatched UID")
	}
	p.UID = e.UID
	var preview calendarNoticePreview
	if err := json.Unmarshal(call(t, c, "calendar.direct_notice_preview", p), &preview); err != nil {
		t.Fatal(err)
	}
	if preview.ReviewID == "" || !strings.Contains(preview.Text, "Book club") || len(preview.Recipients) != 1 ||
		preview.Recipients[0].ConversationID != dm {
		t.Fatalf("unexpected preview: %+v", preview)
	}
	var count int
	if err := c.Store.DB.QueryRowContext(c.ctx, `SELECT count(*) FROM most_blast_recipient`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("save or review enqueued notices: count=%d, err=%v", count, err)
	}

	hide := map[string]any{"profile_id": e.ProfileID, "id": calendar.ID, "on": false}
	call(t, c, "calendar.workspace_visibility", hide)
	action := calendarNoticeAction{ReviewID: preview.ReviewID, ProfileID: e.ProfileID}
	assertDenied := func(wantRows int) {
		t.Helper()
		for _, profile := range []string{"", store.GlobalProfile} {
			raw, err := json.Marshal(map[string]any{"method": "calendar.direct_notice_confirm", "params": calendarNoticeAction{
				ReviewID: preview.ReviewID, ProfileID: profile,
			}})
			if err != nil {
				t.Fatal(err)
			}
			var denied Response
			if err := json.Unmarshal(c.Call(raw), &denied); err != nil {
				t.Fatal(err)
			}
			if denied.OK || denied.Error != errCalendarNoticeUnavailable.Error() ||
				denied.Result != nil {
				t.Fatalf("confirmation exposed a result to another profile: %+v", denied)
			}
		}
		if err := c.Store.DB.QueryRowContext(c.ctx, `SELECT count(*) FROM most_blast_recipient`).Scan(&count); err != nil || count != wantRows {
			t.Fatalf("denied confirmation changed the queue: count=%d, err=%v", count, err)
		}
	}
	assertDenied(0)
	if err := callErr(c, "calendar.direct_notice_confirm", action); err == "" {
		t.Fatal("confirmed a notice after the calendar was hidden")
	}
	hide["on"] = true
	call(t, c, "calendar.workspace_visibility", hide)
	if err := c.Store.SetSourceStateJSON(c.ctx, devicecalendar.NetworkAndroid, "notice_sync_window", calendarNoticeSyncWindow{
		Start: e.OccurrenceStart - 1, End: e.OccurrenceStart + 1, Observed: c.now().Add(time.Second).UnixMilli(),
	}); err != nil {
		t.Fatal(err)
	}
	if err := callErr(c, "calendar.direct_notice_confirm", action); !strings.Contains(err, "no longer available") {
		t.Fatalf("confirmed an event missing from a newer covering sync: %q", err)
	}
	if err := c.Store.SetSourceStateJSON(c.ctx, devicecalendar.NetworkAndroid, "notice_sync_window", calendarNoticeSyncWindow{}); err != nil {
		t.Fatal(err)
	}
	var first, replay store.Broadcast
	if err := json.Unmarshal(call(t, c, "calendar.direct_notice_confirm", action), &first); err != nil {
		t.Fatal(err)
	}
	c.calendarNoticeReviews.Lock()
	c.calendarNoticeReviews.reviews = nil // Simulate loss of the process-local review cache.
	c.calendarNoticeReviews.Unlock()
	assertDenied(1)
	if err := json.Unmarshal(call(t, c, "calendar.direct_notice_confirm", action), &replay); err != nil {
		t.Fatal(err)
	}
	if first.ID == 0 || first.ID != replay.ID || first.Sent != 0 || len(first.Recipients) != 1 ||
		first.Recipients[0].ConversationID != dm {
		t.Fatalf("wrong durable confirmation: %+v, %+v", first, replay)
	}
	a := calendarNoticeAction{DispatchID: first.ID, ProfileID: e.ProfileID, RecipientIDs: []int64{first.Recipients[0].ID}}
	if err := callErr(c, "calendar.direct_notice_retry", a); err == "" {
		t.Fatal("queued an already waiting notice again")
	}
	if err := callErr(c, "broadcast.get", map[string]any{"broadcast_id": first.ID}); err == "" {
		t.Fatal("ordinary broadcasts exposed a Calendar notice")
	}

	// A notice whose pre-send check stalled offers Retry and Cancel, scoped like Retry.
	laneID := first.Recipients[0].ID
	if err := callErr(c, "calendar.direct_notice_recheck", a); err == "" {
		t.Fatal("rechecked a notice that does not need attention")
	}
	if err := c.Store.MarkRecipientNeedsAttention(c.ctx, laneID, "checking the route"); err != nil {
		t.Fatal(err)
	}
	other := a
	other.ProfileID = store.GlobalProfile
	if err := callErr(c, "calendar.direct_notice_recheck", other); err != errCalendarNoticeUnavailable.Error() {
		t.Fatalf("another profile rechecked the notice: %q", err)
	}
	var rechecked store.Broadcast
	if err := json.Unmarshal(call(t, c, "calendar.direct_notice_recheck", a), &rechecked); err != nil {
		t.Fatal(err)
	}
	if s := rechecked.Recipients[0].Status; s != "queued" && s != "waiting" {
		t.Fatalf("recheck did not queue the notice: %s", s)
	}
	if err := c.Store.MarkRecipientNeedsAttention(c.ctx, laneID, "checking the route"); err != nil {
		t.Fatal(err)
	}
	var cancelled store.Broadcast
	if err := json.Unmarshal(call(t, c, "calendar.direct_notice_cancel", a), &cancelled); err != nil {
		t.Fatal(err)
	}
	if cancelled.Recipients[0].Status != "cancelled" {
		t.Fatalf("cancel did not stop the notice: %+v", cancelled.Recipients[0])
	}
	if err := callErr(c, "calendar.direct_notice_recheck", a); err == "" {
		t.Fatal("rechecked a cancelled notice")
	}
}
