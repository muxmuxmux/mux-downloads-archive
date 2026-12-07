package api

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/event"

	"most/core/localmx"
	"most/core/people"
	"most/core/store"
)

func TestGroupPickerCopiesCurrentCanonicalMembers(t *testing.T) {
	c, _ := newBareCore(t)
	alice := broadcastPerson(t, c, "Alice Adams", "alice", false)
	bob := broadcastPerson(t, c, "Bob Bailey", "bob", false)
	charlie := broadcastPerson(t, c, "Charlie Chen", "charlie", false)
	self := broadcastPerson(t, c, "Alex Smith", "1", false)
	if _, err := c.Store.DB.ExecContext(c.ctx, `UPDATE most_person SET is_self = 1 WHERE id = ?`, self); err != nil {
		t.Fatal(err)
	}
	first, second := "!first:most.local", "!second:most.local"
	a, b := groupConversation(t, c, first, "First"), groupConversation(t, c, second, "Second")
	if _, err := c.Store.DB.ExecContext(c.ctx, `UPDATE most_conversation SET thread_group_id = ? WHERE id IN (?,?)`, a, a, b); err != nil {
		t.Fatal(err)
	}
	set := func(room, who string, membership event.Membership) {
		t.Helper()
		key := string(localmx.GhostMXID("whatsapp", networkid.UserID(who)))
		content, err := json.Marshal(event.MemberEventContent{Membership: membership})
		if err != nil {
			t.Fatal(err)
		}
		if err = c.Store.PutState(c.ctx, &store.StateEvent{RoomID: room, Type: event.StateMember.Type, StateKey: key, Content: content}); err != nil {
			t.Fatal(err)
		}
	}
	set(first, "alice", event.MembershipJoin)
	set(first, "1", event.MembershipJoin)
	set(first, "charlie", event.MembershipLeave)
	set(second, "alice", event.MembershipJoin)
	set(second, "bob", event.MembershipJoin)
	// A past sender remains in the discovery index, but may have left the group.
	if id, err := c.Store.IdentityByMXID(c.ctx, string(localmx.GhostMXID("whatsapp", "charlie"))); err != nil || id == nil {
		t.Fatalf("missing synthetic past sender: %v", err)
	} else if err = c.Store.AddConversationIdentity(c.ctx, a, id.ID); err != nil {
		t.Fatal(err)
	}
	params := map[string]any{"person_ids": []int64{bob}, "group_ids": []int64{a, b}}
	var opts groupCreationOptions
	if err := json.Unmarshal(call(t, c, "chat.group_options", params), &opts); err != nil {
		t.Fatal(err)
	}
	if opts.Reason != "" || opts.UnresolvedMembers != 0 || len(opts.Members) != 2 ||
		opts.Members[0].ID != alice || opts.Members[1].ID != bob {
		t.Fatalf("reviewed wrong membership, including departed %d or self %d: %+v", charlie, self, opts)
	}
	set(first, "pending-identity", event.MembershipJoin)
	if err := json.Unmarshal(call(t, c, "chat.group_options", params), &opts); err != nil {
		t.Fatal(err)
	}
	if opts.UnresolvedMembers != 1 || opts.Reason == "" || len(opts.Members) != 2 {
		t.Fatalf("unknown member disappeared from review: %+v", opts)
	}
	params["network"], params["account_id"], params["identity_ids"] = "whatsapp", "whatsapp:1", []int64{1, 2}
	if err := callErr(c, "chat.create_group", params); !strings.Contains(err, "cannot be identified") {
		t.Fatalf("unresolved member did not block creation: %q", err)
	}
	empty := groupConversation(t, c, "!unknown:most.local", "Unsynced")
	if err := json.Unmarshal(call(t, c, "chat.group_options", map[string]any{"group_ids": []int64{empty}}), &opts); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(opts.Reason, "no current member list") {
		t.Fatalf("missing roster did not block copy: %+v", opts)
	}
}

func TestGroupPickerAccountHasExactIdentityForEveryMember(t *testing.T) {
	const account = "whatsapp:1"
	opts := &groupCreationOptions{Members: []*people.PersonSummary{
		{Identities: []*people.IdentityInfo{
			{ID: 1, Network: "whatsapp", NativeID: "alice"},
			{ID: 2, Network: "whatsapp", NativeID: "alice-other", Sources: []*store.IdentitySource{{AccountID: account}}},
		}},
		{Identities: []*people.IdentityInfo{{ID: 3, Network: "whatsapp", NativeID: "bob"}}},
	}}
	caps := &NetworkChatCaps{Network: "whatsapp", GroupMinMembers: 2, GroupNameAllowed: true}
	all := func(*people.IdentityInfo) bool { return true }
	if got := groupCandidate(opts, caps, account, true, all); !got.Available || !slices.Equal(got.IdentityIDs, []int64{2, 3}) {
		t.Fatalf("wrong exact members on the selected account: %+v", got)
	}
	if got := groupCandidate(opts, caps, "whatsapp:2", true, all); got.Available || len(got.IdentityIDs) != 0 {
		t.Fatalf("picked an ambiguous or partial group: %+v", got)
	}
}

func TestBlastPickerExactRoutesAndPrivateExample(t *testing.T) {
	c, _ := newBareCore(t)
	alice := broadcastPerson(t, c, "Alice Adams", "alice", true)
	route := func(name, login string) string {
		return string(localmx.RoomIDFor("whatsapp", networkid.PortalKey{ID: networkid.PortalID(name), Receiver: networkid.UserLoginID(login)}))
	}
	ids, _, err := c.Store.PersonConversations(c.ctx, alice)
	if err != nil || len(ids) != 1 {
		t.Fatalf("fixture routes: %v", err)
	}
	good := ids[0].ID
	if _, err = c.Store.DB.ExecContext(c.ctx, `UPDATE most_conversation SET native_id = ? WHERE id = ?`, route("alice", "1"), good); err != nil {
		t.Fatal(err)
	}
	wrong, _, err := c.Store.EnsureConversation(c.ctx, route("wrong", "2"), "whatsapp:1", "dm")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = c.Store.DB.ExecContext(c.ctx, `UPDATE most_conversation SET thread_kind = 'person', thread_person_id = ? WHERE id = ?`, alice, wrong); err != nil {
		t.Fatal(err)
	}
	if _, err = c.Store.InsertItem(c.ctx, &store.Item{AccountID: "whatsapp:1", ConversationID: wrong,
		NativeID: "$fixture-wrong", Kind: "message", FromMe: true, TS: c.now().UnixMilli(), Summary: "Note"}, false); err != nil {
		t.Fatal(err)
	}
	group := groupConversation(t, c, route("book-club", "1"), "Book club")
	personThread, groupThread := store.PersonThreadID(alice), store.ConversationThreadID(group)
	candidates := func(preferred int64) []*broadcastPreviewRecipient {
		t.Helper()
		var reply broadcastPreview
		if err := json.Unmarshal(call(t, c, "blast.candidates", map[string]any{
			"thread_ids": []string{personThread, groupThread, groupThread},
			"channels":   map[string]int64{personThread: preferred},
		}), &reply); err != nil {
			t.Fatal(err)
		}
		return reply.Recipients
	}
	rows := candidates(0)
	if len(rows) != 2 || !rows[0].Eligible || rows[0].ConversationID != good || len(rows[0].Channels) != 1 ||
		!rows[1].Eligible || rows[1].ConversationID != group || rows[1].Kind != "group" {
		t.Fatalf("unverified or duplicate route offered: %+v", rows)
	}
	if picked := candidates(wrong)[0]; picked.Eligible || picked.ConversationID != 0 {
		t.Fatalf("invalid explicit account silently rerouted: %+v", picked)
	}
	var saved blastGroup
	if err = json.Unmarshal(call(t, c, "blast.save", map[string]any{"name": "Reading", "members": []map[string]any{
		{"thread_id": personThread, "conversation_id": good}, {"thread_id": groupThread, "conversation_id": group},
	}}), &saved); err != nil {
		t.Fatal(err)
	}
	example := func(body string) blastTemplateExample {
		t.Helper()
		var out blastTemplateExample
		raw := call(t, c, "blast.preview", map[string]any{"id": saved.ID, "example_only": true, "body": body})
		if strings.Contains(string(raw), "review_id") {
			t.Fatal("a template example created a send review")
		}
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	res := example("Hi {greeting_name} on {network_name}")
	if res.Example == nil || res.Example.Name != "Alice Adams" || res.Example.Text != "Hi Alice on WhatsApp" ||
		!slices.Equal(res.AvailableTokens, []string{"greeting_name", "network_name"}) {
		t.Fatalf("sample must use one real route but check the entire audience: %+v", res)
	}
	if res := example("Hi {recipient_name}"); res.Example != nil || res.Reason == "" {
		t.Fatalf("accepted an unresolved mixed-audience token: %+v", res)
	}
	var dispatches []store.Broadcast
	if err = json.Unmarshal(call(t, c, "broadcast.list", nil), &dispatches); err != nil || len(dispatches) != 0 {
		t.Fatalf("a dry run queued a send: %v", err)
	}
}
