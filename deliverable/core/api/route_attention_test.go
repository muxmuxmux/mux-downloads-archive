package api

import (
	"encoding/json"
	"testing"
	"time"

	"maunium.net/go/mautrix/bridgev2/networkid"

	"most/core/localmx"
	"most/core/store"
)

// Retry and Cancel of a Blast or contact multi-send route that needs attention (outbound.md
// "Sending, status and retry"): blast.recheck_route, blast.cancel_route,
// person.multi_send_recheck and person.multi_send_cancel.

// holdRouteNetwork makes the broadcast runner wait on a network for an hour, so a re-queued route
// stays queued while the test reads it. It must run before anything on that network is queued.
func holdRouteNetwork(t *testing.T, c *Core, convID int64) {
	t.Helper()
	conv, err := c.Store.GetConversation(c.ctx, convID)
	if err != nil || conv == nil {
		t.Fatalf("hold fixture conversation: %v", err)
	}
	id, err := c.Store.CreateSavedBlast(c.ctx, "Earlier", []*store.BroadcastRecipient{{ConversationID: convID,
		Network: conv.Network, Text: "Earlier", FrozenAccountID: conv.AccountID, FrozenConversationNativeID: conv.NativeID}}, 0, 1, "hold")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = c.Store.DB.ExecContext(c.ctx, `UPDATE most_blast_recipient SET status = 'sent', sent_ts = ? WHERE blast_id = ?`,
		time.Now().Add(time.Hour).UnixMilli(), id); err != nil {
		t.Fatal(err)
	}
}

func setRouteState(t *testing.T, c *Core, recipientID int64, status, nativeID string) {
	t.Helper()
	if _, err := c.Store.DB.ExecContext(c.ctx, `UPDATE most_blast_recipient SET status = ?, item_native_id = ?, error = 'checking the route' WHERE id = ?`,
		status, nativeID, recipientID); err != nil {
		t.Fatal(err)
	}
}

func routeStatus(t *testing.T, c *Core, recipientID int64) string {
	t.Helper()
	var status string
	if err := c.Store.DB.QueryRowContext(c.ctx, `SELECT status FROM most_blast_recipient WHERE id = ?`, recipientID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	return status
}

// stalledCheck saves a readiness-check backoff, as the runner does before a route needs attention.
func stalledCheck(t *testing.T, c *Core, recipientID int64) {
	t.Helper()
	now := time.Now()
	if err := c.Store.SetBlastCheck(c.ctx, recipientID, store.BlastCheck{Failures: 6,
		FirstTS: now.Add(-time.Hour).UnixMilli(), NextTS: now.Add(time.Hour).UnixMilli()}); err != nil {
		t.Fatal(err)
	}
}

func hasCheck(t *testing.T, c *Core, recipientID int64) bool {
	t.Helper()
	checks, err := c.Store.BlastChecks(c.ctx)
	if err != nil {
		t.Fatal(err)
	}
	_, ok := checks[recipientID]
	return ok
}

func TestBlastRouteRecheckAndCancel(t *testing.T) {
	c, _ := newBareCore(t)
	convID := groupConversation(t, c, "!book-club:most.local", "Book club")
	conv, err := c.Store.GetConversation(c.ctx, convID)
	if err != nil {
		t.Fatal(err)
	}
	holdRouteNetwork(t, c, convID)
	groupID, err := c.Store.SaveBlastGroup(c.ctx, 0, 0, "Friday", nil)
	if err != nil {
		t.Fatal(err)
	}
	otherGroup, err := c.Store.SaveBlastGroup(c.ctx, 0, 0, "Saturday", nil)
	if err != nil {
		t.Fatal(err)
	}
	lane := func() *store.BroadcastRecipient {
		return &store.BroadcastRecipient{ConversationID: convID, Network: conv.Network, Text: "Hello",
			FrozenAccountID: conv.AccountID, FrozenConversationNativeID: conv.NativeID}
	}
	dispatchID, err := c.Store.CreateSavedBlast(c.ctx, "Hello", []*store.BroadcastRecipient{lane(), lane()}, groupID, 1, "review-friday")
	if err != nil {
		t.Fatal(err)
	}
	dispatch, err := c.Store.GetBroadcast(c.ctx, dispatchID)
	if err != nil {
		t.Fatal(err)
	}
	route, handed := dispatch.Recipients[0].ID, dispatch.Recipients[1].ID
	params := func(group, recipient int64) map[string]any {
		return map[string]any{"id": group, "broadcast_id": dispatchID, "recipient_id": recipient}
	}

	// A queued route does not need attention, and neither does one already handed to a provider.
	for _, method := range []string{"blast.recheck_route", "blast.cancel_route"} {
		if err := callErr(c, method, params(groupID, route)); err == "" {
			t.Fatalf("%s accepted a route that does not need attention", method)
		}
	}
	setRouteState(t, c, handed, "attention", "$handed-off")
	for _, method := range []string{"blast.recheck_route", "blast.cancel_route"} {
		if err := callErr(c, method, params(groupID, handed)); err == "" {
			t.Fatalf("%s accepted a route already handed off", method)
		}
		if s := routeStatus(t, c, handed); s != "attention" {
			t.Fatalf("%s changed a handed-off route to %s", method, s)
		}
	}

	// The route must belong to the named Blast group.
	setRouteState(t, c, route, "attention", "")
	stalledCheck(t, c, route)
	for _, method := range []string{"blast.recheck_route", "blast.cancel_route"} {
		if err := callErr(c, method, params(otherGroup, route)); err != "no such Blast send" {
			t.Fatalf("%s through another Blast group: %q", method, err)
		}
		if err := callErr(c, method, params(0, route)); err != "no such Blast send" {
			t.Fatalf("%s without a Blast group: %q", method, err)
		}
	}
	if s := routeStatus(t, c, route); s != "attention" || !hasCheck(t, c, route) {
		t.Fatalf("an out-of-scope call changed the route: %s", s)
	}

	// Retry re-queues the route with its readiness-check backoff starting over.
	var rechecked store.Broadcast
	if err := json.Unmarshal(call(t, c, "blast.recheck_route", params(groupID, route)), &rechecked); err != nil {
		t.Fatal(err)
	}
	if rechecked.ID != dispatchID || routeStatus(t, c, route) != "queued" {
		t.Fatalf("recheck did not queue the route: %+v", rechecked)
	}
	if hasCheck(t, c, route) {
		t.Fatal("recheck kept the old backoff")
	}
	if err := callErr(c, "blast.recheck_route", params(groupID, route)); err == "" {
		t.Fatal("rechecked a route that no longer needs attention")
	}

	// Cancel stops it.
	setRouteState(t, c, route, "attention", "")
	stalledCheck(t, c, route)
	var cancelled store.Broadcast
	if err := json.Unmarshal(call(t, c, "blast.cancel_route", params(groupID, route)), &cancelled); err != nil {
		t.Fatal(err)
	}
	if routeStatus(t, c, route) != "cancelled" || hasCheck(t, c, route) {
		t.Fatalf("cancel did not stop the route: %s", routeStatus(t, c, route))
	}
	for _, method := range []string{"blast.recheck_route", "blast.cancel_route"} {
		if err := callErr(c, method, params(groupID, route)); err == "" {
			t.Fatalf("%s accepted a cancelled route", method)
		}
	}
}

func TestPersonMultiSendRouteRecheckAndCancel(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := c.ctx
	person := broadcastPerson(t, c, "Alice Fixture", "alice-fixture", true)
	bob := broadcastPerson(t, c, "Bob Fixture", "bob-fixture", true)
	chats, _, err := c.Store.PersonConversations(ctx, person)
	if err != nil || len(chats) != 1 {
		t.Fatalf("fixture chats: %v, %v", chats, err)
	}
	wa := chats[0].ID
	room := localmx.RoomIDFor("whatsapp", networkid.PortalKey{ID: "alice-fixture", Receiver: "1"}).String()
	if _, err := c.Store.DB.ExecContext(ctx, `UPDATE most_conversation SET native_id = ? WHERE id = ?`, room, wa); err != nil {
		t.Fatal(err)
	}
	if err := c.Store.UpsertAccount(ctx, &store.Account{ID: "telegram:1", Kind: "chat", Network: "telegram", LoginID: "1", RemoteName: "Fixture account"}); err != nil {
		t.Fatal(err)
	}
	tg, _, err := c.Store.EnsureConversation(ctx, localmx.RoomIDFor("telegram", networkid.PortalKey{ID: "user:42", Receiver: "1"}).String(), "telegram:1", "dm")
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
	holdRouteNetwork(t, c, wa)
	holdRouteNetwork(t, c, tg)
	other, err := c.Store.CreateProfile(ctx, "Fixture profile", "", "")
	if err != nil {
		t.Fatal(err)
	}
	p := personMultiSendParams{PersonID: person, ProfileID: store.EverythingProfile, Text: "Book club", ConversationIDs: []int64{wa, tg}}
	var preview personMultiSendPreview
	if err := json.Unmarshal(call(t, c, "person.multi_send_preview", p), &preview); err != nil || preview.ReviewID == "" {
		t.Fatalf("review: %+v, %v", preview, err)
	}
	p.ReviewID = preview.ReviewID
	var sent store.PersonMultiSend
	if err := json.Unmarshal(call(t, c, "person.multi_send_confirm", p), &sent); err != nil || sent.ID == 0 || len(sent.Routes) != 2 {
		t.Fatalf("confirmation: %+v, %v", sent, err)
	}
	route := sent.Routes[0].ID
	action := personMultiSendParams{PersonID: person, ProfileID: store.EverythingProfile, ID: sent.ID, RecipientID: route}

	// A queued route does not need attention, and neither does one already handed to a provider.
	for _, method := range []string{"person.multi_send_recheck", "person.multi_send_cancel"} {
		if err := callErr(c, method, action); err == "" {
			t.Fatalf("%s accepted a route that does not need attention", method)
		}
	}
	setRouteState(t, c, route, "attention", "$handed-off")
	for _, method := range []string{"person.multi_send_recheck", "person.multi_send_cancel"} {
		if err := callErr(c, method, action); err == "" {
			t.Fatalf("%s accepted a route already handed off", method)
		}
	}

	// Only the profile and person the multi-send belongs to may act on it.
	setRouteState(t, c, route, "attention", "")
	stalledCheck(t, c, route)
	wrongProfile, wrongPerson, wrongRoute := action, action, action
	wrongProfile.ProfileID = other.ID
	wrongPerson.PersonID = bob
	wrongRoute.RecipientID = route + 1000
	for _, method := range []string{"person.multi_send_recheck", "person.multi_send_cancel"} {
		for name, a := range map[string]personMultiSendParams{"another profile": wrongProfile, "another person": wrongPerson,
			"another route": wrongRoute} {
			if err := callErr(c, method, a); err != errPersonMultiSendUnavailable.Error() {
				t.Fatalf("%s from %s: %q", method, name, err)
			}
		}
	}
	if s := routeStatus(t, c, route); s != "attention" || !hasCheck(t, c, route) {
		t.Fatalf("an out-of-scope call changed the route: %s", s)
	}

	// Retry re-queues the route with its readiness-check backoff starting over.
	var rechecked store.PersonMultiSend
	if err := json.Unmarshal(call(t, c, "person.multi_send_recheck", action), &rechecked); err != nil {
		t.Fatal(err)
	}
	if rechecked.ID != sent.ID || routeStatus(t, c, route) != "queued" || hasCheck(t, c, route) {
		t.Fatalf("recheck did not queue the route afresh: %s", routeStatus(t, c, route))
	}
	if err := callErr(c, "person.multi_send_recheck", action); err == "" {
		t.Fatal("rechecked a route that no longer needs attention")
	}

	// Cancel stops it.
	setRouteState(t, c, route, "attention", "")
	stalledCheck(t, c, route)
	call(t, c, "person.multi_send_cancel", action)
	if routeStatus(t, c, route) != "cancelled" || hasCheck(t, c, route) {
		t.Fatalf("cancel did not stop the route: %s", routeStatus(t, c, route))
	}
	for _, method := range []string{"person.multi_send_recheck", "person.multi_send_cancel"} {
		if err := callErr(c, method, action); err == "" {
			t.Fatalf("%s accepted a cancelled route", method)
		}
	}
}
