package api

import (
	"encoding/json"
	"testing"
	"time"

	"maunium.net/go/mautrix/bridgev2/networkid"

	"most/core/localmx"
	"most/core/store"
)

func TestMessengerGroupTitlesUseJoinedMembersWithoutReplacingSavedNames(t *testing.T) {
	c, _ := newBareCore(t)
	ctx := c.ctx
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	makeRoom := func(login, room, title string, earlier time.Duration) *store.Conversation {
		t.Helper()
		account := localmx.AccountID("messenger", networkid.UserLoginID(login))
		check(c.Store.UpsertAccount(ctx, &store.Account{ID: account, Kind: "chat", Network: "messenger"}))
		native := string(localmx.RoomIDFor("messenger", networkid.PortalKey{ID: networkid.PortalID(room), Receiver: networkid.UserLoginID(login)}))
		id, _, err := c.Store.EnsureConversation(ctx, native, account, "group")
		check(err)
		check(c.Store.SetConversationTitle(ctx, id, title))
		_, err = c.Store.InsertItem(ctx, &store.Item{AccountID: account, ConversationID: id, Kind: "message",
			NativeID: native + "/1", TS: c.now().Add(-earlier).UnixMilli(), Summary: "Hello"}, true)
		check(err)
		conv, err := c.Store.GetConversation(ctx, id)
		check(err)
		return conv
	}
	member := func(conv *store.Conversation, native, identityName, roomName, membership string) {
		t.Helper()
		mxid := localmx.GhostMXID("messenger", networkid.UserID(native)).String()
		id, _, err := c.Store.EnsureIdentity(ctx, "messenger", native, mxid)
		check(err)
		check(c.Store.SetIdentityName(ctx, id, identityName))
		// Even a historical sender still in the identity list must be omitted after leaving.
		check(c.Store.AddConversationIdentity(ctx, conv.ID, id))
		payload, err := json.Marshal(map[string]string{"membership": membership, "displayname": roomName})
		check(err)
		check(c.Store.PutState(ctx, &store.StateEvent{RoomID: conv.NativeID, Type: "m.room.member", StateKey: mxid, Content: payload}))
	}
	first := makeRoom("owner", "book-friends", "", 0)
	second := makeRoom("other-owner", "film-friends", "", time.Hour)
	named := makeRoom("owner", "host-chosen", "Unnamed group", 2*time.Hour)
	empty := makeRoom("owner", "no-members", "", 3*time.Hour)
	member(first, "owner", "Owner", "Owner", "join")
	member(first, "alpha", "Alice Fictional", "Old name", "join")
	member(first, "beta", "", "Bob Fictional", "join")
	member(first, "gamma", "Charlie", "", "join")
	member(first, "delta", "Dana", "", "join")
	member(first, "departed", "Expired", "", "leave")
	member(first, "invited", "Invited", "", "invite")
	member(second, "film-member", "Florence", "", "join")
	member(named, "named-member", "Named", "", "join")

	conversationTitle := func(id int64, profile string) string {
		t.Helper()
		var result store.Conversation
		check(json.Unmarshal(call(t, c, "conversation.get", map[string]any{"conversation_id": id, "profile_id": profile}), &result))
		return result.Title
	}
	group := func(id int64, profile string) GroupDetail {
		t.Helper()
		var result GroupDetail
		check(json.Unmarshal(call(t, c, "group.get", map[string]any{"conversation_id": id, "profile_id": profile}), &result))
		return result
	}
	hubTitle := func(id int64, filter store.HubFilter) string {
		t.Helper()
		rows, err := c.Store.ListThreads(ctx, filter)
		check(err)
		for _, row := range rows {
			if row.ID == store.ConversationThreadID(id) {
				return row.Title
			}
		}
		t.Fatalf("group %d missing from hub", id)
		return ""
	}
	const want = "Alice, Bob, Charlie +1"
	if title := conversationTitle(first.ID, ""); title != want {
		t.Fatalf("exact channel title = %q, want %q", title, want)
	}
	if detail := group(first.ID, ""); detail.Title != want || detail.Conversations[0].Title != want {
		t.Fatalf("group detail title disagrees: %+v", detail)
	}
	if title := hubTitle(first.ID, store.HubFilter{}); title != want {
		t.Fatalf("hub title = %q, want %q", title, want)
	}
	if title := conversationTitle(named.ID, ""); title != "Unnamed group" {
		t.Fatalf("provider chose its title, got %q", title)
	}
	if title := conversationTitle(empty.ID, ""); title != "Messenger group" {
		t.Fatalf("empty group title = %q", title)
	}
	var saved string
	check(c.Store.DB.QueryRowContext(ctx, `SELECT title FROM most_conversation WHERE id = ?`, first.ID).Scan(&saved))
	if saved != "" {
		t.Fatalf("display writes modified saved provider title: %q", saved)
	}

	member(first, "beta", "", "Bob", "leave")
	if title := hubTitle(first.ID, store.HubFilter{}); title != "Alice, Charlie, Dana" {
		t.Fatalf("title after leaving = %q", title)
	}
	results := hubSearch(t, c, map[string]any{"query": "Charlie"})
	found := false
	for _, row := range results {
		found = found || row.Chat != nil && row.Chat.ConversationID == first.ID
	}
	if !found {
		t.Fatalf("member-derived group title is missing from search")
	}

	_, err := c.Store.DB.ExecContext(ctx, `UPDATE most_conversation SET thread_kind = 'group', thread_group_id = ? WHERE id IN (?, ?)`, first.ID, first.ID, second.ID)
	check(err)
	profile, err := c.Store.CreateProfile(ctx, "Scoped profile", "", "")
	check(err)
	check(c.Store.SetAccountMember(ctx, profile.ID, second.AccountID, true))
	if title := hubTitle(first.ID, store.HubFilter{ProfileID: profile.ID}); title != "Florence" {
		t.Fatalf("scoped hub used a hidden roster: %q", title)
	}
	if detail := group(first.ID, profile.ID); detail.Title != "Florence" || detail.Conversations[0].Title != "" {
		t.Fatalf("scoped group detail used a hidden roster: %+v", detail)
	}
	if title := conversationTitle(first.ID, profile.ID); title != "" {
		t.Fatalf("hidden exact channel unexpectedly derived title: %q", title)
	}
	call(t, c, "group.set_name", map[string]any{"conversation_id": first.ID, "name": "Local title"})
	if title := hubTitle(first.ID, store.HubFilter{ProfileID: profile.ID}); title != "Local title" {
		t.Fatalf("hub did not preserve chosen title: %q", title)
	}
	if detail := group(first.ID, profile.ID); detail.Title != "Local title" || detail.CustomName != "Local title" {
		t.Fatalf("group detail did not preserve chosen title: %+v", detail)
	}
	check(c.Store.SetGroupName(ctx, first.ID, ""))
	if detail := group(first.ID, profile.ID); detail.Title != "Florence" {
		t.Fatalf("automatic title not restored: %+v", detail)
	}
}
