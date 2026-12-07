package api

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"maunium.net/go/mautrix/bridgev2/networkid"

	"most/core/localmx"
	"most/core/store"
)

// All activity, its networks and the shared groups follow the active profile (views.md "Profiles"):
// a group on an account outside the profile never shows there, and shows in a profile that holds it.
func TestPersonActivityAndGroupsFollowProfile(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := c.ctx
	alice := broadcastPerson(t, c, "Alice Fixture", "alice-fixture", true) // 1:1 on whatsapp:1
	if err := c.Store.UpsertAccount(ctx, &store.Account{ID: "telegram:work", Kind: "chat", Network: "telegram"}); err != nil {
		t.Fatal(err)
	}
	ident, _, err := c.Store.EnsureIdentity(ctx, "telegram", "42", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Store.DB.ExecContext(ctx, `INSERT INTO most_person_identity (person_id, identity_id, source) VALUES (?, ?, 'auto')`, alice, ident); err != nil {
		t.Fatal(err)
	}
	group, _, err := c.Store.EnsureConversation(ctx, "!work-group:most.local", "telegram:work", "group")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Store.DB.ExecContext(ctx, `UPDATE most_conversation SET thread_kind = 'group', last_activity_ts = 1 WHERE id = ?`, group); err != nil {
		t.Fatal(err)
	}
	if err := c.Store.AddConversationIdentity(ctx, group, ident); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Store.InsertItem(ctx, &store.Item{AccountID: "telegram:work", ConversationID: group, Kind: "message",
		NativeID: "$work-group-1", TS: time.Now().Add(-time.Minute).UnixMilli(), Summary: "Standup notes", SenderIdentityID: &ident}, true); err != nil {
		t.Fatal(err)
	}
	personal, err := c.Store.CreateProfile(ctx, "Personal fixture", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Store.SetAccountMember(ctx, personal.ID, "whatsapp:1", true); err != nil {
		t.Fatal(err)
	}
	work, err := c.Store.CreateProfile(ctx, "Work fixture", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Store.SetAccountMember(ctx, work.ID, "telegram:work", true); err != nil {
		t.Fatal(err)
	}

	natives := func(profile string) string {
		var entries []*store.TimelineEntry
		if err := json.Unmarshal(call(t, c, "person.activity", map[string]any{"person_id": alice, "profile_id": profile, "limit": 50}), &entries); err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, e := range entries {
			out = append(out, e.Item.NativeID)
		}
		return strings.Join(out, ",")
	}
	networks := func(profile string) string {
		var out []string
		if err := json.Unmarshal(call(t, c, "person.activity_networks", map[string]any{"person_id": alice, "profile_id": profile}), &out); err != nil {
			t.Fatal(err)
		}
		return strings.Join(out, ",")
	}
	groups := func(profile string) int {
		var out []*store.Conversation
		if err := json.Unmarshal(call(t, c, "person.groups", map[string]any{"person_id": alice, "profile_id": profile}), &out); err != nil {
			t.Fatal(err)
		}
		return len(out)
	}

	if got := natives(personal.ID); got != "$alice-fixture" {
		t.Errorf("Personal activity = %q, want only the 1:1", got)
	}
	if got := natives(work.ID); got != "$work-group-1" {
		t.Errorf("Work activity = %q, want only the work group", got)
	}
	if got := natives(store.EverythingProfile); got != "$alice-fixture,$work-group-1" {
		t.Errorf("All activity = %q", got)
	}
	if got := networks(personal.ID); got != "whatsapp" {
		t.Errorf("Personal activity networks = %q", got)
	}
	if got := networks(work.ID); got != "telegram" {
		t.Errorf("Work activity networks = %q", got)
	}
	if got := networks(""); got != "telegram,whatsapp" {
		t.Errorf("unscoped activity networks = %q", got)
	}
	if n := groups(personal.ID); n != 0 {
		t.Errorf("Personal shows %d groups from the work account", n)
	}
	if n := groups(work.ID); n != 1 {
		t.Errorf("Work shows %d groups, want 1", n)
	}
	if n := groups(""); n != 1 {
		t.Errorf("unscoped groups = %d, want 1", n)
	}
}

// Forwarding into a chat outside the active profile is refused before anything is sent; a chat in
// the profile passes the check and goes on to its network.
func TestForwardRefusesChatOutsideProfile(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := c.ctx
	room := func(peer string) string {
		return localmx.RoomIDFor("telegram", networkid.PortalKey{ID: networkid.PortalID(peer), Receiver: "1"}).String()
	}
	for _, account := range []string{"telegram:work", "telegram:home"} {
		if err := c.Store.UpsertAccount(ctx, &store.Account{ID: account, Kind: "chat", Network: "telegram"}); err != nil {
			t.Fatal(err)
		}
	}
	source, _, err := c.Store.EnsureConversation(ctx, room("user:41"), "telegram:work", "dm")
	if err != nil {
		t.Fatal(err)
	}
	inside, _, err := c.Store.EnsureConversation(ctx, room("user:42"), "telegram:work", "dm")
	if err != nil {
		t.Fatal(err)
	}
	outside, _, err := c.Store.EnsureConversation(ctx, room("user:43"), "telegram:home", "dm")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Store.InsertItem(ctx, &store.Item{AccountID: "telegram:work", ConversationID: source, Kind: "message",
		NativeID: "$forward-me", TS: time.Now().UnixMilli(), Summary: "Agenda", EventType: "m.room.message",
		Payload: []byte(`{"msgtype":"m.text","body":"Agenda"}`)}, true); err != nil {
		t.Fatal(err)
	}
	work, err := c.Store.CreateProfile(ctx, "Work fixture", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Store.SetAccountMember(ctx, work.ID, "telegram:work", true); err != nil {
		t.Fatal(err)
	}

	msg := callErr(c, "channel.forward", map[string]any{"native_id": "$forward-me", "to_conversation_id": outside, "profile_id": work.ID})
	if !strings.Contains(msg, "outside the active profile") {
		t.Fatalf("forward outside the profile: %q", msg)
	}
	// In the profile the check passes; the bare core has no running network, so the send itself
	// stops there.
	msg = callErr(c, "channel.forward", map[string]any{"native_id": "$forward-me", "to_conversation_id": inside, "profile_id": work.ID})
	if strings.Contains(msg, "outside the active profile") || !strings.Contains(msg, "not enabled") {
		t.Fatalf("forward in the profile: %q", msg)
	}
	msg = callErr(c, "channel.forward", map[string]any{"native_id": "$forward-me", "to_conversation_id": outside})
	if strings.Contains(msg, "outside the active profile") || !strings.Contains(msg, "not enabled") {
		t.Fatalf("forward without a profile (All): %q", msg)
	}
}

// Send receipts now acts only on a chat in the active profile (views.md "Profiles").
func TestSendReceiptRefusesChatOutsideProfile(t *testing.T) {
	c, _ := newBareCore(t)
	const work, home = "telegram:work", "telegram:home"
	inside := incognitoFixture(t, c, work, "!inside:most.local")
	outside := incognitoFixture(t, c, home, "!outside:most.local")
	if err := c.setIncognito(true); err != nil {
		t.Fatal(err)
	}
	var sent []string
	c.explicitReceipt = func(cv *store.Conversation, event string) error {
		sent = append(sent, event)
		return nil
	}
	receiptFixtureItem(t, c, inside, work, "inside-1", 10, "")
	receiptFixtureItem(t, c, outside, home, "outside-1", 11, "")
	for _, conv := range []int64{inside, outside} {
		if err := c.setChatIncognito(conv, "", true); err != nil {
			t.Fatal(err)
		}
		if err := c.markRead(conv, true); err != nil {
			t.Fatal(err)
		}
	}
	profile, err := c.Store.CreateProfile(c.ctx, "Work fixture", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Store.SetAccountMember(c.ctx, profile.ID, work, true); err != nil {
		t.Fatal(err)
	}
	if msg := callErr(c, "channel.send_receipt", map[string]any{"conversation_id": outside, "profile_id": profile.ID}); msg == "" || len(sent) != 0 {
		t.Fatalf("receipt outside the profile: %q, sent %v", msg, sent)
	}
	if msg := callErr(c, "channel.send_receipt", map[string]any{"conversation_id": inside, "profile_id": profile.ID}); msg != "" || strings.Join(sent, ",") != "inside-1" {
		t.Fatalf("receipt in the profile: %q, sent %v", msg, sent)
	}
	// The refused chat still has its receipt for a profile that holds it.
	if msg := callErr(c, "channel.send_receipt", map[string]any{"conversation_id": outside, "profile_id": store.EverythingProfile}); msg != "" || strings.Join(sent, ",") != "inside-1,outside-1" {
		t.Fatalf("receipt under All: %q, sent %v", msg, sent)
	}
}
