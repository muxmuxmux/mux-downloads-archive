package api

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"most/core/store"
)

func TestNotificationGroupAvatarUsesExactRoom(t *testing.T) {
	c, events := newBareCore(t)
	ctx := c.ctx
	room := groupConversation(t, c, "!notified:example.com", "Reading group")
	other := groupConversation(t, c, "!separate:example.com", "Other reading group")
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := c.Store.DB.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	const account, otherAccount = "whatsapp:1", "whatsapp:other"
	if err := c.Store.UpsertAccount(ctx, &store.Account{ID: otherAccount, Kind: "chat", Network: "whatsapp"}); err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE most_conversation SET account_id = ? WHERE id = ?`, otherAccount, other)
	exec(`UPDATE most_conversation SET thread_group_id = ? WHERE id IN (?, ?)`, room, room, other)
	if err := c.Store.SetConversationAvatar(ctx, other, "mxc://most.local/other-room-picture"); err != nil {
		t.Fatal(err)
	}
	profile, err := c.Store.CreateProfile(ctx, "Work", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Store.SetAccountMember(ctx, profile.ID, account, true); err != nil {
		t.Fatal(err)
	}
	join := func(conv int64, id string) int64 {
		t.Helper()
		person := broadcastPerson(t, c, id, id, false)
		exec(`INSERT INTO most_conversation_identity (conversation_id, identity_id)
			SELECT ?, identity_id FROM most_person_identity WHERE person_id = ?`, conv, person)
		exec(`UPDATE most_identity SET display_name = ? WHERE id IN
			(SELECT identity_id FROM most_person_identity WHERE person_id = ?)`, id, person)
		return person
	}
	join(other, "Separate")
	self := join(room, "Owner")
	alice := join(room, "Alice")
	bob := join(room, "Bob")
	for _, name := range []string{"Cara", "Dean", "Eli"} {
		join(room, name)
	}
	exec(`UPDATE most_person SET is_self = 1 WHERE id = ?`, self)
	exec(`UPDATE most_person SET avatar = 'mxc://most.local/canonical-picture' WHERE id = ?`, alice)
	exec(`UPDATE most_identity SET avatar = 'mxc://most.local/visible-picture' WHERE id IN
		(SELECT identity_id FROM most_person_identity WHERE person_id = ?)`, alice)
	aliceID, err := c.Store.IdentityByMXID(ctx, "@whatsapp_Alice:most.local")
	if err != nil || aliceID == nil {
		t.Fatalf("sender fixture: %v", err)
	}
	item := &store.Item{Kind: "message", AccountID: account, ConversationID: room, TS: time.Now().UnixMilli(),
		SenderIdentityID: &aliceID.ID}
	emit := func() (map[string]any, []map[string]any) {
		t.Helper()
		(*sink)(c).ItemAdded(ctx, item, true)
		evt := lastEvent(events(), "item.added")
		conv := evt["conversation"].(map[string]any)
		var members []map[string]any
		if raw, ok := conv["avatar_members"].([]any); ok {
			for _, member := range raw {
				members = append(members, member.(map[string]any))
			}
		}
		return evt, members
	}
	evt, members := emit()
	if evt["notify"] != true || evt["profile_id"] != profile.ID || evt["sender_avatar"] != "mxc://most.local/canonical-picture" ||
		len(members) != 4 || members[0]["person_id"] != float64(alice) || members[1]["person_id"] != float64(bob) ||
		members[0]["avatar"] != "mxc://most.local/visible-picture" {
		t.Fatalf("owner-scoped group collage or separate sender avatar is wrong: %v, %v", evt["profile_id"], members)
	}
	for _, m := range members {
		if m["name"] == "Separate" || m["name"] == "Owner" {
			t.Fatal("another room or the signed-in user entered the collage")
		}
	}
	direct := dmOf(t, c, "Alice")
	exec(`INSERT INTO most_conversation_identity (conversation_id, identity_id)
		SELECT ?, identity_id FROM most_person_identity WHERE person_id = ?`, direct, bob)
	item.ConversationID = direct
	if evt, members := emit(); evt["notify"] != true || len(members) != 0 {
		t.Fatal("a direct conversation acquired a participant collage")
	}
	item.ConversationID = room
	const nativePhoto = "mxc://most.local/native-picture"
	if err := c.Store.SetConversationAvatar(ctx, room, nativePhoto); err != nil {
		t.Fatal(err)
	}
	if evt, members := emit(); evt["conversation"].(map[string]any)["avatar"] != nativePhoto || len(members) != 0 {
		t.Fatal("the native photo should replace the member projection")
	}
	const photo = "mxc://most.local/group-choice"
	if err := c.Store.SetGroupPhoto(ctx, []string{"!notified:example.com"}, &store.PhotoChoice{Blob: photo}); err != nil {
		t.Fatal(err)
	}
	if evt, members := emit(); evt["conversation"].(map[string]any)["avatar"] != photo || len(members) != 0 {
		t.Fatal("the chosen conversation photo should replace the member projection")
	}
	if err := c.Store.SetGroupPhoto(ctx, []string{"!notified:example.com"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := c.Store.SetConversationAvatar(ctx, room, ""); err != nil {
		t.Fatal(err)
	}
	if err := c.Store.SetConversationMuted(ctx, room, true); err != nil {
		t.Fatal(err)
	}
	if evt, members := emit(); evt["notify"] != false || len(members) != 0 {
		t.Fatal("muted notifications acquired a member projection")
	}
	if err := c.Store.SetConversationMuted(ctx, room, false); err != nil {
		t.Fatal(err)
	}
	setNoticeCategory(t, c, noticeChat, false)
	if evt, members := emit(); evt["notify"] != false || len(members) != 0 {
		t.Fatal("denied notifications acquired a member projection")
	}
}

func TestNotificationEmailAvatarUsesVisibleRecipients(t *testing.T) {
	c, events := newBareCore(t)
	ctx := c.ctx
	const account, otherAccount = "gmail:test", "gmail:other"
	for _, id := range []string{account, otherAccount} {
		if err := c.Store.UpsertAccount(ctx, &store.Account{ID: id, Kind: "email", Network: "gmail", RemoteName: "owner@example.com"}); err != nil {
			t.Fatal(err)
		}
	}
	conv, _, err := c.Store.EnsureConversation(ctx, "mail-thread@example.com", account, "email_thread")
	if err != nil {
		t.Fatal(err)
	}
	identity := func(name string) int64 {
		t.Helper()
		id, _, err := c.Store.EnsureIdentity(ctx, "gmail", fmt.Sprintf("%s@example.com", name), "")
		if err != nil {
			t.Fatal(err)
		}
		if err := c.Store.SetIdentityName(ctx, id, name); err != nil {
			t.Fatal(err)
		}
		return id
	}
	alice := identity("Alice")
	item := &store.Item{Kind: "email", AccountID: account, ConversationID: conv, TS: time.Now().UnixMilli(),
		NativeID: "fixture-mail", SenderIdentityID: &alice}
	if _, err = c.Store.InsertItem(ctx, item, true); err != nil {
		t.Fatal(err)
	}
	if err = c.Store.AddItemIdentity(ctx, item.ID, alice, "from"); err != nil {
		t.Fatal(err)
	}
	const cached = "mxc://most.local/unscoped-cache"
	if err = c.Store.SetConversationAvatar(ctx, conv, cached); err != nil {
		t.Fatal(err)
	}
	if err = c.Store.SetSourceStateJSON(ctx, mosaicAccount, emailMosaicKey(conv), mosaicState{Avatar: cached}); err != nil {
		t.Fatal(err)
	}
	read := func() map[string]any {
		t.Helper()
		(*sink)(c).ItemAdded(ctx, item, true)
		return lastEvent(events(), "item.added")["conversation"].(map[string]any)
	}
	if cv := read(); cv["avatar_members"] != nil || cv["avatar"] == cached {
		t.Fatal("a direct email carried an unscoped cache or a one-person collage")
	}
	for _, member := range []struct{ name, role string }{{"Bob", "to"}, {"Cara", "cc"}, {"Blind", "bcc"}, {"owner", "to"}} {
		if err = c.Store.AddItemIdentity(ctx, item.ID, identity(member.name), member.role); err != nil {
			t.Fatal(err)
		}
	}
	wrong := &store.Item{Kind: "email", AccountID: otherAccount, ConversationID: conv, TS: item.TS + 1,
		NativeID: "other-account-mail"}
	if _, err = c.Store.InsertItem(ctx, wrong, true); err != nil {
		t.Fatal(err)
	}
	if err = c.Store.AddItemIdentity(ctx, wrong.ID, identity("Separate"), "from"); err != nil {
		t.Fatal(err)
	}
	cv := read()
	var names []string
	for _, member := range cv["avatar_members"].([]any) {
		names = append(names, member.(map[string]any)["name"].(string))
	}
	slices.Sort(names)
	if cv["avatar"] == cached || !slices.Equal(names, []string{"Alice", "Bob", "Cara"}) {
		t.Fatalf("visible participants of the exact mail thread: %v", names)
	}
}
