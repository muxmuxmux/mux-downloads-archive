package api

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"maunium.net/go/mautrix/bridgev2/networkid"

	"most/core/localmx"
	"most/core/store"
)

func TestPersonMultiSendScopedReviewAndTimeline(t *testing.T) {
	c, events := newBareCore(t)
	ctx := c.ctx
	person := broadcastPerson(t, c, "Alice Fixture", "alice-fixture", true)
	chats, _, err := c.Store.PersonConversations(ctx, person)
	if err != nil || len(chats) != 1 {
		t.Fatalf("fixture chats: %v, %v", chats, err)
	}
	wa := chats[0].ID
	room := func(network, peer string) string {
		return localmx.RoomIDFor(network, networkid.PortalKey{ID: networkid.PortalID(peer), Receiver: "1"}).String()
	}
	if _, err := c.Store.DB.ExecContext(ctx, `UPDATE most_conversation SET native_id = ? WHERE id = ?`, room("whatsapp", "alice-fixture"), wa); err != nil {
		t.Fatal(err)
	}
	if err := c.Store.UpsertAccount(ctx, &store.Account{ID: "telegram:1", Kind: "chat", Network: "telegram", LoginID: "1", RemoteName: "Fixture account"}); err != nil {
		t.Fatal(err)
	}
	tg, _, err := c.Store.EnsureConversation(ctx, room("telegram", "user:42"), "telegram:1", "dm")
	if err != nil {
		t.Fatal(err)
	}
	identity, _, err := c.Store.EnsureIdentity(ctx, "telegram", "42", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Store.DB.ExecContext(ctx, `INSERT INTO most_person_identity (person_id, identity_id, source) VALUES (?, ?, 'auto')`, person, identity); err != nil {
		t.Fatal(err)
	}
	if err := c.Store.AddConversationIdentity(ctx, tg, identity); err != nil {
		t.Fatal(err)
	}
	if err := c.Store.SetConversationThreadPerson(ctx, tg, person); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Store.InsertItem(ctx, &store.Item{AccountID: "telegram:1", ConversationID: tg, Kind: "message",
		NativeID: "$earlier-telegram", TS: time.Now().Add(-time.Hour).UnixMilli(), Summary: "Earlier hello"}, false); err != nil {
		t.Fatal(err)
	}
	profile, err := c.Store.CreateProfile(ctx, "Fixture profile", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Store.SetAccountMember(ctx, profile.ID, "whatsapp:1", true); err != nil {
		t.Fatal(err)
	}
	p := personMultiSendParams{PersonID: person, ProfileID: store.EverythingProfile, Text: "Book club", ConversationIDs: []int64{wa, tg}}
	var routed personMultiSendPreview
	if err := json.Unmarshal(call(t, c, "person.multi_send_routes", p), &routed); err != nil || len(routed.Routes) != 2 {
		t.Fatalf("exact routes: %+v, %v", routed, err)
	}
	wrong := p
	wrong.ProfileID = profile.ID
	if err := callErr(c, "person.multi_send_preview", wrong); err == "" {
		t.Fatal("accepted a route outside the active profile")
	}
	wrong = p
	wrong.ConversationIDs = []int64{wa, wa}
	if err := callErr(c, "person.multi_send_preview", wrong); err == "" {
		t.Fatal("accepted two copies on one network")
	}
	var preview personMultiSendPreview
	if err := json.Unmarshal(call(t, c, "person.multi_send_preview", p), &preview); err != nil || preview.ReviewID == "" ||
		preview.Text != p.Text || len(preview.Routes) != 2 {
		t.Fatalf("review: %+v, %v", preview, err)
	}
	p.ReviewID = preview.ReviewID
	wrong = p
	wrong.ProfileID = profile.ID
	if err := callErr(c, "person.multi_send_confirm", wrong); err != errPersonMultiSendUnavailable.Error() {
		t.Fatalf("cross-profile confirmation: %q", err)
	}
	var count int
	if err := c.Store.DB.QueryRowContext(ctx, `SELECT count(*) FROM most_person_multi_send`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("review or denied confirmation queued a dispatch: %d, %v", count, err)
	}
	if err := c.Store.RemoveConversationIdentity(ctx, tg, identity); err != nil {
		t.Fatal(err)
	}
	if err := callErr(c, "person.multi_send_confirm", p); err != errPersonMultiSendUnavailable.Error() {
		t.Fatalf("confirmed a stale reviewed peer: %q", err)
	}
	if err := c.Store.AddConversationIdentity(ctx, tg, identity); err != nil {
		t.Fatal(err)
	}
	var first, replay store.PersonMultiSend
	if err := json.Unmarshal(call(t, c, "person.multi_send_confirm", p), &first); err != nil || first.ID == 0 || len(first.Routes) != 2 {
		t.Fatalf("confirmation: %+v, %v", first, err)
	}
	c.personMultiSendReviews.Lock()
	c.personMultiSendReviews.reviews = nil
	c.personMultiSendReviews.Unlock()
	if err := json.Unmarshal(call(t, c, "person.multi_send_confirm", p), &replay); err != nil || replay.ID != first.ID {
		t.Fatalf("durable replay: %+v, %v", replay, err)
	}
	if err := callErr(c, "person.multi_send_confirm", wrong); err != errPersonMultiSendUnavailable.Error() {
		t.Fatalf("cross-profile replay: %q", err)
	}
	if err := callErr(c, "broadcast.get", map[string]any{"broadcast_id": first.ID}); err == "" {
		t.Fatal("ordinary broadcast exposed a person dispatch")
	}

	var sourceIDs []int64
	for _, route := range first.Routes {
		ok, err := c.Store.MarkRecipientSending(ctx, route.ID)
		if err != nil || !ok {
			t.Fatalf("claim fixture send: %t, %v", ok, err)
		}
		item := &store.Item{Kind: "message", FromMe: true, NativeID: "$multi-" + route.Network, ConversationID: route.ConversationID,
			AccountID: route.AccountID, SendStatus: "pending", Summary: p.Text, TS: first.TS + 10}
		if _, err := c.Store.InsertItem(store.WithBlastRecipient(ctx, route.ID), item, false); err != nil {
			t.Fatal(err)
		}
		if err := c.Store.FinishSavedRecipient(ctx, route.ID, nil); err != nil {
			t.Fatal(err)
		}
		sourceIDs = append(sourceIDs, item.ID)
	}
	if _, err := c.Store.SetItemSendStatus(ctx, "$multi-whatsapp", "sent", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Store.SetItemSendStatus(ctx, "$multi-telegram", "uncertain", "No acknowledgement"); err != nil {
		t.Fatal(err)
	}
	p.ID, p.RecipientID = first.ID, first.Routes[1].ID
	if err := callErr(c, "person.multi_send_retry", p); err == "" {
		t.Fatal("retried an uncertain route")
	}
	if failures := sendFailureFixtures(t, c); len(failures) != 0 {
		t.Fatalf("an uncertain or acknowledged route generated a failure notification: %v", failures)
	}
	timeline := func(personID int64, profileID string, q store.TimelineQuery) []*store.TimelineEntry {
		t.Helper()
		var got []*store.TimelineEntry
		params := struct {
			PersonID  int64  `json:"person_id"`
			ProfileID string `json:"profile_id"`
			store.TimelineQuery
		}{personID, profileID, q}
		if err := json.Unmarshal(call(t, c, "person.timeline", params), &got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	got := timeline(person, p.ProfileID, store.TimelineQuery{Limit: 1})
	if len(got) != 1 || got[0].MultiSend == nil || got[0].MultiSend.ID != first.ID ||
		got[0].MultiSend.Routes[0].Status != "sent" || got[0].MultiSend.Routes[0].ItemStatus != "sent" ||
		got[0].MultiSend.Routes[1].Status != "uncertain" ||
		len(got[0].MultiSend.Routes[0].SourceItemIDs) != 1 || got[0].MultiSend.Routes[0].SourceItemIDs[0] != sourceIDs[0] {
		t.Fatalf("incorrect combined bubble: %+v", got)
	}
	more := timeline(person, p.ProfileID, store.TimelineQuery{BeforeTS: got[0].TS, BeforeID: got[0].CursorID})
	if len(more) != 2 || more[0].Item == nil || more[1].Item == nil {
		t.Fatalf("exact source attempts duplicated into history: %+v", more)
	}
	filtered := timeline(person, p.ProfileID, store.TimelineQuery{Networks: []string{"whatsapp"}, Limit: 1})
	if len(filtered) != 1 || filtered[0].MultiSend == nil || len(filtered[0].MultiSend.Routes) != 1 || filtered[0].MultiSend.Routes[0].Network != "whatsapp" {
		t.Fatalf("network filter exposed other routes: %+v", filtered)
	}
	hidden := timeline(person, profile.ID, store.TimelineQuery{Limit: 1})
	if len(hidden) != 1 || hidden[0].MultiSend != nil || hidden[0].Item == nil || hidden[0].Item.ConversationID != wa {
		t.Fatalf("another profile saw a hidden aggregate: %+v", hidden)
	}
	items, err := c.Store.ChannelTimeline(ctx, wa, store.TimelineQuery{Limit: 1})
	if err != nil || len(items) != 1 || items[0].ID != sourceIDs[0] {
		t.Fatalf("source chat did not retain its copy: %+v, %v", items, err)
	}
	tied := &store.Item{Kind: "message", NativeID: "$same-timestamp", ConversationID: wa,
		AccountID: "whatsapp:1", Summary: "Same time", TS: first.TS}
	if _, err := c.Store.InsertItem(ctx, tied, false); err != nil {
		t.Fatal(err)
	}
	newest := timeline(person, p.ProfileID, store.TimelineQuery{Limit: 1})
	if len(newest) != 1 || newest[0].CursorID != tied.ID {
		t.Fatalf("wrong newest equal-timestamp row: %+v", newest)
	}
	sameTime := timeline(person, p.ProfileID, store.TimelineQuery{BeforeTS: newest[0].TS, BeforeID: newest[0].CursorID, Limit: 1})
	if len(sameTime) != 1 || sameTime[0].MultiSend == nil || sameTime[0].MultiSend.ID != first.ID {
		t.Fatalf("paging dropped an equal-timestamp aggregate: %+v", sameTime)
	}
	if first.ID != 1 {
		t.Fatalf("fixture needs the negative-one cursor, got %d", -first.ID)
	}
	var crossed []*store.TimelineEntry
	if err := json.Unmarshal(call(t, c, "person.timeline", map[string]any{
		"person_id": person, "profile_id": p.ProfileID, "after_ts": first.TS, "after_id": 0, "limit": 2,
	}), &crossed); err != nil || len(crossed) != 1 || crossed[0].CursorID != tied.ID {
		t.Fatalf("explicit zero repeated the negative cursor: %+v, %v", crossed, err)
	}
	inclusive := timeline(person, p.ProfileID, store.TimelineQuery{AfterTS: first.TS, AfterID: -first.ID, Limit: 2})
	if len(inclusive) != 2 || inclusive[0].MultiSend == nil || inclusive[1].CursorID != tied.ID {
		t.Fatalf("signed inclusive paging skipped or duplicated a tied row: %+v", inclusive)
	}
	timestampOnly := timeline(person, p.ProfileID, store.TimelineQuery{AfterTS: first.TS, Limit: 2})
	if len(timestampOnly) != 2 || timestampOnly[0].MultiSend == nil || timestampOnly[1].CursorID != tied.ID {
		t.Fatalf("timestamp-only paging skipped a tied row: %+v", timestampOnly)
	}

	old := time.Now().Add(-48 * time.Hour).UnixMilli()
	if _, err := c.Store.DB.ExecContext(ctx, "UPDATE most_blast_recipient SET updated_ts = ? WHERE id = ?", old, p.RecipientID); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Store.SetItemSendStatus(ctx, "$multi-telegram", "failed", "Provider rejected it"); err != nil {
		t.Fatal(err)
	}
	(*sink)(c).ItemChanged(ctx, tg, "$multi-telegram")
	if !slices.ContainsFunc(events(), func(event map[string]any) bool {
		return event["type"] == "person.multi_send_failures.changed"
	}) {
		t.Fatal("late definitive connector failure did not invalidate the notification snapshot")
	}
	failures := sendFailureFixtures(t, c)
	if len(failures) != 1 || failures[0].ID != first.ID || failures[0].RecipientID != p.RecipientID ||
		failures[0].PersonID != p.PersonID || failures[0].ProfileID != p.ProfileID ||
		failures[0].Network != "telegram" || failures[0].Attempt <= 0 {
		t.Fatalf("exact retryable failure is missing: %v", failures)
	}
	p.Attempt = failures[0].Attempt
	if _, err := c.Store.SetItemSendStatus(ctx, "$multi-telegram", "failed", "Repeated connector callback"); err != nil {
		t.Fatal(err)
	}
	if same := sendFailureFixtures(t, c); len(same) != 1 || same[0].Attempt != p.Attempt {
		t.Fatalf("duplicate failure invalidated the current revision: %v", same)
	}
	call(t, c, "person.multi_send_retry", p)
	if failures = sendFailureFixtures(t, c); len(failures) != 0 {
		t.Fatalf("queued retry still appeared as a failure: %v", failures)
	}
	p.Attempt = 0
	ok, err := c.Store.MarkRecipientSending(ctx, p.RecipientID)
	if err != nil || !ok {
		t.Fatalf("claim delayed retry: %t, %v", ok, err)
	}
	late := &store.Item{Kind: "message", NativeID: "$late-retry", ConversationID: tg, AccountID: "telegram:1",
		Summary: p.Text, FromMe: true, SendStatus: "pending", TS: first.TS + (48 * time.Hour).Milliseconds()}
	if _, err := c.Store.InsertItem(store.WithBlastRecipient(ctx, p.RecipientID), late, false); err != nil {
		t.Fatal(err)
	}
	if err := c.Store.FinishSavedRecipient(ctx, p.RecipientID, nil); err != nil {
		t.Fatal(err)
	}
	locate := func(profileID string, id int64, networks, accounts []string) *store.PersonMultiSendLocation {
		t.Helper()
		var loc *store.PersonMultiSendLocation
		if err := json.Unmarshal(call(t, c, "person.multi_send_locate", personMultiSendParams{
			PersonID: person, ProfileID: profileID, SourceItemID: id, Networks: networks, AccountIDs: accounts,
		}), &loc); err != nil {
			t.Fatal(err)
		}
		return loc
	}
	if loc := locate(p.ProfileID, late.ID, []string{"telegram"}, []string{"telegram:1"}); loc == nil ||
		loc.ID != first.ID || loc.TS != first.TS || loc.CursorID != -first.ID {
		t.Fatalf("late retry did not locate the original parent: %+v", loc)
	}
	if locate(profile.ID, late.ID, nil, nil) != nil || locate(p.ProfileID, late.ID, []string{"whatsapp"}, nil) != nil ||
		locate(p.ProfileID, late.ID, nil, []string{"whatsapp:1"}) != nil {
		t.Fatal("locate exposed a hidden or filtered source")
	}
	redact := func(conv int64, account, target string, ts int64) {
		t.Helper()
		redaction := &store.Item{Kind: "message", NativeID: "$redact-" + target, ConversationID: conv, AccountID: account,
			EventType: "m.room.redaction", RelationType: "redaction", RelatesTo: target, TS: ts}
		if _, err := c.Store.InsertItem(ctx, redaction, false); err != nil {
			t.Fatal(err)
		}
	}
	redact(tg, "telegram:1", late.NativeID, late.TS+1)
	if locate(p.ProfileID, late.ID, nil, nil) != nil {
		t.Fatal("locate returned a redacted source")
	}
	other := broadcastPerson(t, c, "Other Fixture", "fixture-other", false)
	if err := c.Store.SetConversationThreadPerson(ctx, tg, other); err != nil {
		t.Fatal(err)
	}
	if locate(p.ProfileID, sourceIDs[0], nil, nil) != nil {
		t.Fatal("locate returned a parent after the routes split")
	}
	for personID, itemID := range map[int64]int64{person: sourceIDs[0], other: late.ID} {
		rows := timeline(personID, p.ProfileID, store.TimelineQuery{Limit: 1})
		if len(rows) != 1 || rows[0].MultiSend != nil || rows[0].Item == nil || rows[0].Item.ID != itemID {
			t.Fatalf("split did not restore the source route: %+v", rows)
		}
	}
	if err := c.Store.SetConversationThreadPerson(ctx, tg, person); err != nil {
		t.Fatal(err)
	}
	redact(tg, "telegram:1", "$multi-telegram", late.TS+2)
	replayRoute := func(params personMultiSendParams) store.PersonMultiSend {
		t.Helper()
		var current store.PersonMultiSend
		if err := json.Unmarshal(call(t, c, "person.multi_send_confirm", params), &current); err != nil {
			t.Fatal(err)
		}
		return current
	}
	mixed := replayRoute(p)
	if len(mixed.Routes) != 1 || mixed.Routes[0].ConversationID != wa ||
		len(mixed.Routes[0].SourceItemIDs) != 1 || mixed.Text != p.Text {
		t.Fatalf("replay retained a redacted route or lost the live route: %+v", mixed)
	}
	assertNoBody := func(q store.TimelineQuery) {
		t.Helper()
		rows := timeline(person, p.ProfileID, q)
		seenTombstone := false
		for _, row := range rows {
			if row.MultiSend != nil || (row.Item != nil && strings.Contains(row.Item.Summary, p.Text)) {
				t.Fatalf("timeline retained the body of a deleted message: %+v", row)
			}
			seenTombstone = seenTombstone || (row.Item != nil && row.Item.Redacted)
		}
		if !seenTombstone {
			t.Fatal("timeline dropped the native deletion marker")
		}
	}
	assertNoBody(store.TimelineQuery{Networks: []string{"telegram"}})
	if err := callErr(c, "person.multi_send_retry", p); err != errPersonMultiSendUnavailable.Error() {
		t.Fatalf("redacted route remained actionable: %q", err)
	}
	redact(wa, "whatsapp:1", "$multi-whatsapp", late.TS+3)
	assertNoBody(store.TimelineQuery{})
	if err := callErr(c, "person.multi_send_confirm", p); err != errPersonMultiSendUnavailable.Error() {
		t.Fatalf("stale confirmation retained deleted text: %q", err)
	}

	// Deleting an already submitted route must not hide the genuinely queued other route.
	next := p
	next.Text = "Message for a fresh dispatch"
	var nextPreview personMultiSendPreview
	if err := json.Unmarshal(call(t, c, "person.multi_send_preview", next), &nextPreview); err != nil {
		t.Fatal(err)
	}
	next.ReviewID = nextPreview.ReviewID
	nextDispatch := replayRoute(next)
	ok, err = c.Store.MarkRecipientSending(ctx, nextDispatch.Routes[0].ID)
	if err != nil || !ok {
		t.Fatalf("claim new fixture route: %t, %v", ok, err)
	}
	nextItem := &store.Item{Kind: "message", NativeID: "$next-fixture", ConversationID: wa, AccountID: "whatsapp:1",
		Summary: next.Text, FromMe: true, SendStatus: "pending", TS: nextDispatch.TS + 10}
	if _, err := c.Store.InsertItem(store.WithBlastRecipient(ctx, nextDispatch.Routes[0].ID), nextItem, false); err != nil {
		t.Fatal(err)
	}
	if err := c.Store.FinishSavedRecipient(ctx, nextDispatch.Routes[0].ID, nil); err != nil {
		t.Fatal(err)
	}
	redact(wa, "whatsapp:1", nextItem.NativeID, nextItem.TS+1)
	pending := replayRoute(next)
	if len(pending.Routes) != 1 || pending.Routes[0].ConversationID != tg || len(pending.Routes[0].SourceItemIDs) != 0 ||
		(pending.Routes[0].Status != "queued" && pending.Routes[0].Status != "waiting") || pending.Text != next.Text {
		t.Fatalf("genuinely unsubmitted route was lost: %+v", pending)
	}

	// The ordinary Send request now freezes the exact visible transport IDs without a review.
	var choices personMultiSendPreview
	if err := json.Unmarshal(call(t, c, "person.multi_send_routes", p), &choices); err != nil {
		t.Fatal(err)
	}
	request := personMultiSendParams{PersonID: person, ProfileID: p.ProfileID, Text: "Shared body", RequestID: uuid.NewString()}
	for _, r := range choices.Routes {
		if r.ConversationID == wa || r.ConversationID == tg {
			request.RouteIDs = append(request.RouteIDs, r.RouteID)
		}
	}
	var queued, repeated store.PersonMultiSend
	if err := json.Unmarshal(call(t, c, "person.multi_send_send", request), &queued); err != nil || queued.ID == 0 || queued.Text != request.Text {
		t.Fatalf("ordinary Send: %+v, %v", queued, err)
	}
	if err := json.Unmarshal(call(t, c, "person.multi_send_send", request), &repeated); err != nil || repeated.ID != queued.ID {
		t.Fatalf("durable replay: %+v, %v", repeated, err)
	}
	changed := request
	changed.Text = "Changed body"
	if err := callErr(c, "person.multi_send_send", changed); err == "" {
		t.Fatal("replayed a changed request")
	}
	stale := request
	stale.RequestID = uuid.NewString()
	if _, err := c.Store.DB.ExecContext(ctx, `UPDATE most_conversation SET native_id = ? WHERE id = ?`, room("whatsapp", "changed-fixture"), wa); err != nil {
		t.Fatal(err)
	}
	if err := callErr(c, "person.multi_send_send", stale); err == "" {
		t.Fatal("reused a stale destination token")
	}

}

func TestPersonMultiSendKeepsUnaffectedLaneWhenAnotherRouteChanges(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := c.ctx
	person := broadcastPerson(t, c, "Alice Fixture", "alice-fixture", true)
	convs, _, err := c.Store.PersonConversations(ctx, person)
	if err != nil || len(convs) != 1 {
		t.Fatalf("fixture chats: %v", err)
	}
	room := func(network, peer string) string {
		return localmx.RoomIDFor(network, networkid.PortalKey{ID: networkid.PortalID(peer), Receiver: "1"}).String()
	}
	if _, err := c.Store.DB.ExecContext(ctx, "UPDATE most_conversation SET native_id = ? WHERE id = ?",
		room("whatsapp", "alice-fixture"), convs[0].ID); err != nil {
		t.Fatal(err)
	}
	if err := c.Store.UpsertAccount(ctx, &store.Account{ID: "telegram:1", Kind: "chat", Network: "telegram", LoginID: "1"}); err != nil {
		t.Fatal(err)
	}
	otherID, _, err := c.Store.EnsureConversation(ctx, room("telegram", "user:42"), "telegram:1", "dm")
	if err != nil {
		t.Fatal(err)
	}
	peer, _, err := c.Store.EnsureIdentity(ctx, "telegram", "42", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Store.DB.ExecContext(ctx, "INSERT INTO most_person_identity (person_id, identity_id, source) VALUES (?, ?, 'auto')", person, peer); err != nil {
		t.Fatal(err)
	}
	if err := c.Store.AddConversationIdentity(ctx, otherID, peer); err != nil {
		t.Fatal(err)
	}
	if err := c.Store.SetConversationThreadPerson(ctx, otherID, person); err != nil {
		t.Fatal(err)
	}
	owner := store.PersonMultiSendOwner{PersonID: person, ProfileID: store.EverythingProfile}
	var lanes []*store.BroadcastRecipient
	for _, id := range []int64{convs[0].ID, otherID} {
		conv, err := c.Store.GetConversation(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		lane, _, err := c.personMultiSendLane(ctx, person, conv)
		if err != nil || lane == nil {
			t.Fatalf("source lane missing: %v", err)
		}
		lane.Text = "Fixture message"
		lanes = append(lanes, lane)
	}
	owner.ID, err = c.Store.CreatePersonMultiSend(ctx, owner, "fixture-lane-isolation", lanes[0].Text, lanes)
	if err != nil {
		t.Fatal(err)
	}
	dispatch, err := c.Store.GetBroadcast(ctx, owner.ID)
	if err != nil || len(dispatch.Recipients) != 2 {
		t.Fatalf("dispatch missing: %v", err)
	}
	if err := c.Store.RemoveConversationIdentity(ctx, otherID, peer); err != nil {
		t.Fatal(err)
	}
	if intact, err := c.Store.PersonMultiSendIntact(ctx, owner.ID); err != nil || intact {
		t.Fatalf("aggregate privacy check should still exclude changed lanes: %t, %v", intact, err)
	}
	if err := c.validateQueuedPersonMultiSend(ctx, dispatch.Recipients[0]); err != nil {
		t.Fatalf("unchanged exact route was rejected because another route changed: %v", err)
	}
	if err := c.validateQueuedPersonMultiSend(ctx, dispatch.Recipients[1]); err != errPersonMultiSendUnavailable {
		t.Fatalf("changed exact route was still eligible: %v", err)
	}
	if err := c.Store.AddConversationIdentity(ctx, otherID, peer); err != nil {
		t.Fatal(err)
	}
	if err := c.validateQueuedPersonMultiSend(ctx, dispatch.Recipients[1]); err != nil {
		t.Fatalf("the original exact route did not recover with its original peer: %v", err)
	}
	lane := dispatch.Recipients[0]
	if err := c.Store.FailRecipient(ctx, lane.ID, "Initial fixture failure"); err != nil {
		t.Fatal(err)
	}
	first := sendFailureFixtures(t, c)
	if len(first) != 1 || first[0].RecipientID != lane.ID || first[0].Attempt <= 0 {
		t.Fatalf("pre-submission failure is missing: %v", first)
	}
	if err := c.Store.RetryPersonMultiSendRecipient(ctx, dispatch.ID, lane.ID, first[0].Attempt); err != nil {
		t.Fatal(err)
	}
	if err := c.Store.FailRecipient(ctx, lane.ID, "Repeated fixture failure"); err != nil {
		t.Fatal(err)
	}
	second := sendFailureFixtures(t, c)
	if len(second) != 1 || second[0].RecipientID != lane.ID || second[0].Attempt <= first[0].Attempt {
		t.Fatalf("repeated failure did not get a new durable revision: %v", second)
	}
	params := personMultiSendParams{PersonID: person, ProfileID: owner.ProfileID, ID: dispatch.ID,
		RecipientID: lane.ID, Attempt: first[0].Attempt}
	if err := callErr(c, "person.multi_send_retry", params); err != "this send failure is no longer current" {
		t.Fatalf("stale failure action was accepted: %q", err)
	}
	if got := sendFailureFixtures(t, c); len(got) != 1 || got[0] != second[0] {
		t.Fatalf("stale retry modified the current failure: %v", got)
	}
	if _, err := c.Store.DB.ExecContext(ctx, "UPDATE most_blast_recipient SET updated_ts = ? WHERE id = ?",
		time.Now().Add(-48*time.Hour).UnixMilli(), lane.ID); err != nil {
		t.Fatal(err)
	}
	if got := sendFailureFixtures(t, c); len(got) != 0 {
		t.Fatalf("old failure was replayed as a notification: %v", got)
	}
}

func sendFailureFixtures(t *testing.T, c *Core) []store.PersonMultiSendFailure {
	t.Helper()
	var out []store.PersonMultiSendFailure
	if err := json.Unmarshal(call(t, c, "person.multi_send_failures", nil), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestPersonMultiSendRejectsReassignedBoundAddressRoom(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := c.ctx
	person := broadcastPerson(t, c, "Alice Fixture", "alice-address", true)
	card, _, err := c.Store.EnsureIdentity(ctx, "androidcontacts", "alice-address-card", "Alice Fixture")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Store.DB.ExecContext(ctx, "INSERT INTO most_person_identity (person_id, identity_id, source) VALUES (?, ?, 'auto')",
		person, card); err != nil {
		t.Fatal(err)
	}
	const address = "alice@example.com"
	if err := c.Store.AddIdentityKey(ctx, card, "email", address); err != nil {
		t.Fatal(err)
	}
	account := &store.Account{ID: "googlechat:1", Network: "googlechat", Kind: "chat", LoginID: "1"}
	if err := c.Store.UpsertAccount(ctx, account); err != nil {
		t.Fatal(err)
	}
	recipient := DirectAddressRoute{Network: account.Network, AccountID: account.ID, Address: address, Kind: directEmail}
	owner := store.PersonMultiSendOwner{PersonID: person, ProfileID: store.EverythingProfile}
	lane := &store.BroadcastRecipient{PersonID: &person, ProfileID: owner.ProfileID, Network: account.Network,
		FrozenAccountID: account.ID, AddressRoute: blastAddressID(recipient)}
	if err := c.validatePersonMultiSendLane(ctx, &owner, lane); err != nil {
		t.Fatalf("unbound exact address failed verification: %v", err)
	}
	lane.ConversationID, _, err = c.Store.EnsureConversation(ctx, "!fixture-address", account.ID, "dm")
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Store.SetConversationThreadPerson(ctx, lane.ConversationID, person); err != nil {
		t.Fatal(err)
	}
	if err := c.validatePersonMultiSendLane(ctx, &owner, lane); err != nil {
		t.Fatalf("correct bound conversation failed verification: %v", err)
	}
	original, err := c.Store.CreateProfile(ctx, "Original profile fixture", "", "")
	if err != nil {
		t.Fatal(err)
	}
	moved, err := c.Store.CreateProfile(ctx, "Other profile fixture", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Store.SetAccountMember(ctx, original.ID, account.ID, true); err != nil {
		t.Fatal(err)
	}
	owner.ProfileID, lane.ProfileID = original.ID, original.ID
	if err := c.validatePersonMultiSendLane(ctx, &owner, lane); err != nil {
		t.Fatalf("bound conversation within original profile was rejected: %v", err)
	}
	if err := c.Store.AssignThread(ctx, store.PersonThreadID(person), moved.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := c.validateExactBlastAddress(ctx, lane, store.PersonThreadID(person), recipient, true); err != nil {
		t.Fatalf("fixture lost its allowed account or locally saved address: %v", err)
	}
	if err := c.validatePersonMultiSendLane(ctx, &owner, lane); err != errPersonMultiSendUnavailable {
		t.Fatalf("bound room moved to another profile remained eligible: %v", err)
	}
	owner.ProfileID, lane.ProfileID = store.EverythingProfile, store.EverythingProfile
	other := broadcastPerson(t, c, "Bob Fixture", "bob-address", true)
	if err := c.Store.SetConversationThreadPerson(ctx, lane.ConversationID, other); err != nil {
		t.Fatal(err)
	}
	if err := c.validatePersonMultiSendLane(ctx, &owner, lane); err != errPersonMultiSendUnavailable {
		t.Fatalf("address retried into a reassigned room: %v", err)
	}
}
