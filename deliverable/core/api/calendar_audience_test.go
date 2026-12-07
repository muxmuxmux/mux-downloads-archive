package api

import (
	"bytes"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/event"

	"most/core/knowledge"
	"most/core/localmx"
	"most/core/sources/devicecalendar"
	"most/core/store"
)

func TestCalendarAudienceReviewAndDurableConfirmation(t *testing.T) {
	c, _ := newBareCore(t)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := c.Store.DB.ExecContext(c.ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	room := func(native string) string {
		return localmx.RoomIDFor("whatsapp", networkid.PortalKey{ID: networkid.PortalID(native), Receiver: "1"}).String()
	}
	join := func(roomID, peer, name string, membership event.Membership) {
		t.Helper()
		body, err := json.Marshal(event.MemberEventContent{Membership: membership, Displayname: name})
		if err != nil {
			t.Fatal(err)
		}
		err = c.Store.PutState(c.ctx, &store.StateEvent{RoomID: roomID, Type: event.StateMember.Type,
			StateKey: localmx.GhostMXID("whatsapp", networkid.UserID(peer)).String(), Content: body})
		if err != nil {
			t.Fatal(err)
		}
	}
	groupRoom, siblingRoom := room("book@g.us"), room("readers@g.us")
	group := groupConversation(t, c, groupRoom, "Book club")
	sibling := groupConversation(t, c, siblingRoom, "Readers")
	exec(`UPDATE most_conversation SET thread_group_id = ? WHERE id IN (?, ?)`, group, group, sibling)
	alice := broadcastPerson(t, c, "Alice", "alice-fixture", true)
	bob := broadcastPerson(t, c, "Bob", "bob-fixture", true)
	const alicePeer = "alice-fixture"
	exec(`UPDATE most_identity SET mxid = ? WHERE network = 'whatsapp' AND native_id = ?`, localmx.GhostMXID("whatsapp", alicePeer).String(), alicePeer)
	exec(`UPDATE most_identity SET mxid = ? WHERE network = 'whatsapp' AND native_id = 'bob-fixture'`, localmx.GhostMXID("whatsapp", "bob-fixture").String())
	convs, _, err := c.Store.PersonConversations(c.ctx, alice)
	if err != nil || len(convs) != 1 {
		t.Fatalf("fixture chats: %+v, %v", convs, err)
	}
	dm := convs[0].ID
	dmRoom := room("alice-fixture@s.whatsapp.net")
	exec(`UPDATE most_conversation SET native_id = ? WHERE id = ?`, dmRoom, dm)
	for _, r := range []string{groupRoom, siblingRoom, dmRoom} {
		join(r, alicePeer, "Alice", event.MembershipJoin)
	}
	join(siblingRoom, "bob-fixture", "Bob", event.MembershipJoin)
	join(siblingRoom, "private-fixture", "Private fixture", event.MembershipJoin)
	join(groupRoom, "private-fixture", "Private fixture", event.MembershipJoin)
	contact, _, err := c.Store.EnsureIdentity(c.ctx, "androidcontacts", "device/bob", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Store.AddIdentityKey(c.ctx, contact, "email", "bob@example.com"); err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO most_person_identity (person_id, identity_id, source) VALUES (?, ?, 'auto')`, bob, contact)
	cal := devicecalendar.Calendar{ID: "14", AccountName: "owner@example.com", Owner: "owner@example.com",
		AccountType: "test", Name: "Personal", Access: 700, Visible: true}
	call(t, c, "calendar.device_sync", devicecalendar.Request{Network: devicecalendar.NetworkAndroid, Calendars: []devicecalendar.Calendar{cal}})
	start := c.now().AddDate(0, 2, 0).Truncate(time.Minute)
	p := calendarAudienceParams{ProfileID: store.EverythingProfile, CalendarAccountID: devicecalendar.AccountID(
		devicecalendar.NetworkAndroid, cal.AccountType, cal.AccountName), CalendarID: cal.ID, PersonIDs: []int64{alice},
		GroupIDs: []int64{group, group}, CanInvite: true, Title: "Book club", Start: start.UnixMilli(),
		End: start.Add(time.Hour).UnixMilli(), TZ: "UTC", ManualEmails: []string{"guest@example.com", "bob@example.com"}}
	review := func(input calendarAudienceParams) calendarAudienceReview {
		t.Helper()
		raw := call(t, c, "calendar.audience_review", input)
		if bytes.Contains(raw, []byte("Private fixture")) || bytes.Contains(raw, []byte(alicePeer)) {
			t.Fatalf("review leaked a private seat or native peer: %s", raw)
		}
		var out calendarAudienceReview
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	lookup := p
	lookup.ResolveOnly = true
	lookup.Title = ""
	draft := review(lookup)
	if draft.SnapshotID != "" || draft.Text != "" || len(draft.Rows) != 2 || draft.HiddenCount != 1 || !draft.Incomplete ||
		draft.Rows[0].Route == nil || draft.Rows[0].Route.ConversationID != dm ||
		draft.Rows[1].Address != "bob@example.com" ||
		!slices.Equal(draft.AttendeeEmails, []string{"bob@example.com", "guest@example.com"}) {
		t.Fatalf("unexpected draft audience: %+v", draft)
	}
	edit := p
	edit.Edit = true
	edited := review(edit)
	if edited.Rows[0].Route != nil || edited.Rows[0].Reason == "" || edited.Rows[1].Address != "bob@example.com" {
		t.Fatalf("edit offered an unsafe fallback: %+v", edited.Rows)
	}
	excluded := lookup
	excluded.ExcludedKeys = []string{draft.Rows[0].Key}
	if out := review(excluded); len(out.Rows) != 1 || out.Rows[0].PersonID != bob {
		t.Fatalf("excluded group member still present: %+v", out.Rows)
	}
	ambiguous := "second-alice-fixture"
	mxid := localmx.GhostMXID("whatsapp", networkid.UserID(ambiguous)).String()
	identity, _, err := c.Store.EnsureIdentity(c.ctx, "whatsapp", ambiguous, mxid)
	if err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO most_person_identity (person_id, identity_id, source) VALUES (?, ?, 'auto')`, alice, identity)
	join(siblingRoom, ambiguous, "Ambiguous fixture", event.MembershipJoin)
	if out := review(lookup); len(out.Rows) != 1 || out.HiddenCount != 2 {
		t.Fatalf("ambiguous seat did not stay aggregate: %+v", out)
	}
	join(siblingRoom, ambiguous, "Ambiguous fixture", event.MembershipLeave)

	const preferredEmail = "preferred@example.com"
	const otherEmail = "other@example.com"
	aliceContact, _, err := c.Store.EnsureIdentity(c.ctx, "androidcontacts", "device/alice", "")
	if err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO most_person_identity (person_id, identity_id, source) VALUES (?, ?, 'auto')`, alice, aliceContact)
	exec(`UPDATE most_account SET remote_name = 'Fixture account' WHERE id = 'whatsapp:1'`)
	for _, address := range []string{preferredEmail, otherEmail} {
		if err := c.Store.AddIdentityKey(c.ctx, aliceContact, "email", address); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.Store.SetPersonDefaultChannel(c.ctx, alice, &store.DefaultChannel{Address: preferredEmail, AccountID: "gmail:fixture"}); err != nil {
		t.Fatal(err)
	}
	withOptions := review(lookup).Rows[0]
	if withOptions.Address != preferredEmail || withOptions.Route != nil ||
		!slices.Equal(withOptions.EmailOptions, []string{otherEmail, preferredEmail}) ||
		len(withOptions.ChatOptions) != 1 || withOptions.ChatOptions[0].ConversationID != dm ||
		withOptions.ChatOptions[0].AccountLabel != "Fixture account" {
		t.Fatalf("eligible choices or preferred attendee incorrect: %+v", withOptions)
	}
	choice := calendarAudienceChatChoice{ConversationID: dm, Network: "whatsapp", AccountID: "whatsapp:1"}
	explicitChat := p
	explicitChat.ChatOverrides = map[string]calendarAudienceChatChoice{withOptions.Key: choice}
	chat := review(explicitChat)
	if row := chat.Rows[0]; row.Address != "" || row.Route == nil || row.Route.ConversationID != dm ||
		slices.Contains(chat.AttendeeEmails, preferredEmail) || slices.Contains(chat.AttendeeEmails, otherEmail) {
		t.Fatalf("chat override also invited an email or picked the wrong route: %+v", chat)
	}
	// A change to unchosen alternatives does not invalidate the sealed chat route.
	if err := c.Store.RemoveIdentityKey(c.ctx, aliceContact, "email", otherEmail); err != nil {
		t.Fatal(err)
	}
	call(t, c, "calendar.audience_validate", calendarAudienceAction{ProfileID: p.ProfileID, SnapshotID: chat.SnapshotID})
	explicitEmail := lookup
	explicitEmail.EmailOverrides = map[string]string{withOptions.Key: preferredEmail}
	if row := review(explicitEmail).Rows[0]; row.Address != preferredEmail || row.Route != nil {
		t.Fatalf("email override incorrectly chose another route: %+v", row)
	}
	unavailable := explicitChat
	unavailable.ResolveOnly = true
	unavailable.ChatOverrides = map[string]calendarAudienceChatChoice{withOptions.Key: {dm, "whatsapp", "whatsapp:other"}}
	if row := review(unavailable).Rows[0]; !row.StaleChoice || row.Route != nil || row.Address != "" || len(row.EmailOptions) != 1 {
		t.Fatalf("stale chat silently switched to email: %+v", row)
	}
	unavailable.ResolveOnly = false
	if err := callErr(c, "calendar.audience_review", unavailable); err == "" {
		t.Fatal("sealed a stale explicit choice")
	}
	unavailable = explicitChat
	unavailable.ResolveOnly = true
	unavailable.PersonIDs, unavailable.GroupIDs = nil, nil
	if row := review(unavailable).Rows[0]; !row.StaleChoice || row.Key != withOptions.Key || row.Name != "" || row.PersonID != 0 ||
		row.Route != nil || row.Address != "" || row.ChatOptions == nil || row.EmailOptions == nil {
		t.Fatalf("disappeared guest did not stay as a generic blocker: %+v", row)
	}
	unavailable = explicitChat
	unavailable.ResolveOnly = true
	unavailable.Edit = true
	if row := review(unavailable).Rows[0]; !row.StaleChoice || row.Route != nil || len(row.ChatOptions) != 0 {
		t.Fatalf("edit retained a chat route: %+v", row)
	}
	if err := c.Store.RemoveIdentityKey(c.ctx, aliceContact, "email", preferredEmail); err != nil {
		t.Fatal(err)
	}
	if row := review(explicitEmail).Rows[0]; !row.StaleChoice || row.Route != nil || row.Address != "" {
		t.Fatalf("stale attendee silently switched to chat: %+v", row)
	}

	lookup.Title = p.Title
	inline := review(lookup)
	final := review(p)
	if inline.SnapshotID != "" || inline.Text == "" || inline.Text != final.Text {
		t.Fatalf("read-only notice preview differs from the final review: %+v, %+v", inline, final)
	}
	action := calendarAudienceAction{ProfileID: p.ProfileID, SnapshotID: final.SnapshotID}
	if final.SnapshotID == "" || final.Text == "" {
		t.Fatalf("missing frozen review: %+v", final)
	}
	if err := callErr(c, "calendar.audience_confirm", action); err == "" {
		t.Fatal("accepted confirmation without native proof")
	}
	join(dmRoom, alicePeer, "Alice", event.MembershipLeave)
	if err := callErr(c, "calendar.audience_validate", action); err == "" {
		t.Fatal("accepted a stale route")
	}
	join(dmRoom, alicePeer, "Alice", event.MembershipJoin)
	call(t, c, "calendar.audience_validate", action)
	proof := p.noticeProof()
	proof.EventID, proof.SnapshotID, proof.UID = "42", final.SnapshotID, final.SnapshotID+"@most.local"
	proof.AttendeeEmails = []string{"wrong@example.com"}
	if err := callErr(c, "calendar.direct_notice_record_save", proof); err == "" {
		t.Fatal("accepted the wrong saved attendees")
	}
	proof.AttendeeEmails = final.AttendeeEmails
	call(t, c, "calendar.direct_notice_record_save", proof)
	call(t, c, "calendar.direct_notice_record_save", proof)
	if err := callErr(c, "calendar.audience_validate", action); err == "" {
		t.Fatal("validated a second native save after positive read-back")
	}
	duplicate := proof
	duplicate.EventID = "43"
	if err := callErr(c, "calendar.direct_notice_record_save", duplicate); err == "" {
		t.Fatal("matched one review to two provider events")
	}
	c.calendarAudienceReviews.Lock()
	c.calendarAudienceReviews.snapshots = nil // The durable proof can resume after a restart.
	c.calendarAudienceReviews.Unlock()
	join(dmRoom, alicePeer, "Alice", event.MembershipLeave)
	if err := callErr(c, "calendar.audience_confirm", action); err == "" {
		t.Fatal("queued a destination that changed after native save")
	}
	join(dmRoom, alicePeer, "Alice", event.MembershipJoin)
	// The native read-back froze this person as a chat recipient. A new saved
	// email must never replace that route between positive proof and delivery.
	if err := c.Store.AddIdentityKey(c.ctx, aliceContact, "email", preferredEmail); err != nil {
		t.Fatal(err)
	}

	var first, replay store.Broadcast
	if err := json.Unmarshal(call(t, c, "calendar.audience_confirm", action), &first); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(call(t, c, "calendar.audience_confirm", action), &replay); err != nil {
		t.Fatal(err)
	}
	if first.ID == 0 || first.ID != replay.ID || first.Sent != 0 || len(first.Recipients) != 1 ||
		first.Recipients[0].ConversationID != dm {
		t.Fatalf("unexpected durable dispatch: %+v, %+v", first, replay)
	}
	wrongProfile := action
	wrongProfile.ProfileID = store.GlobalProfile
	if err := callErr(c, "calendar.audience_confirm", wrongProfile); err == "" {
		t.Fatal("exposed dispatch to another profile")
	}
}

func TestCalendarAudienceProviderEmailsNeedExactScopedEvidence(t *testing.T) {
	c, _ := newBareCore(t)
	person, _ := netPerson(t, c, "telegram", "Alice", "alice-mail-fixture", "Fixture")
	const inScope, outOfScope = "telegram:1", "telegram:private-fixture"
	if err := c.Store.UpsertAccount(c.ctx, &store.Account{ID: outOfScope, Kind: "chat", Network: "telegram"}); err != nil {
		t.Fatal(err)
	}
	for account, email := range map[string]string{inScope: "alice@work.example", outOfScope: "alice@home.example"} {
		_, err := c.Store.RecordProviderProfile(c.ctx, account, "telegram", "alice-mail-fixture",
			[]knowledge.Fact{{Predicate: "contact.email", ValueType: "email", Value: email}})
		if err != nil {
			t.Fatal(err)
		}
	}
	scope := newChatScope{accounts: map[string]bool{inScope: true}}
	emails, err := c.calendarAudienceEmails(person, scope)
	if err != nil || !slices.Equal(emails, []string{"alice@work.example"}) {
		t.Fatalf("unscoped provider email, got %v, %v", emails, err)
	}
	other, _ := netPerson(t, c, "telegram", "Bob", "bob-mail-fixture", "Fixture")
	if _, err := c.Store.DB.ExecContext(c.ctx, `INSERT INTO most_person_identity (person_id, identity_id, source)
		SELECT ?, id, 'auto' FROM most_identity WHERE network = 'telegram' AND native_id = 'alice-mail-fixture'`, other); err != nil {
		t.Fatal(err)
	}
	emails, err = c.calendarAudienceEmails(person, scope)
	if err != nil || len(emails) != 0 {
		t.Fatalf("ambiguously linked provider email, got %v, %v", emails, err)
	}
}
