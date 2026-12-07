package api

import (
	"encoding/json"
	"slices"
	"testing"

	"most/core/store"
)

func TestGroupAndBlastMemberAvatars(t *testing.T) {
	c, _ := newBareCore(t)
	alice := broadcastPerson(t, c, "Alice", "alice-fixture", false)
	bob := broadcastPerson(t, c, "Bob", "bob-fixture", false)
	charlie := broadcastPerson(t, c, "Charlie", "charlie-fixture", false)
	self := broadcastPerson(t, c, "Me", "self-fixture", false)
	mainGroup := groupConversation(t, c, "!book:most.local", "Book club")
	secondGroup := groupConversation(t, c, "!reading:most.local", "Reading club")
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := c.Store.DB.Exec(sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`UPDATE most_person SET is_self = 1 WHERE id = ?`, self)
	exec(`UPDATE most_person SET avatar = 'mxc://most.local/alice' WHERE id = ?`, alice)
	exec(`UPDATE most_conversation SET thread_kind = 'group', thread_group_id = ? WHERE id IN (?, ?)`, mainGroup, mainGroup, secondGroup)
	exec(`UPDATE most_conversation SET avatar = 'mxc://most.local/book' WHERE id = ?`, secondGroup)
	join := func(conv, person int64) {
		t.Helper()
		exec(`INSERT INTO most_conversation_identity (conversation_id, identity_id)
			SELECT ?, identity_id FROM most_person_identity WHERE person_id = ?`, conv, person)
	}
	join(mainGroup, alice)
	join(mainGroup, bob)
	join(mainGroup, self)
	join(secondGroup, alice)
	join(secondGroup, charlie)
	hub := func() *store.Thread {
		t.Helper()
		thread, err := c.Store.GetThread(c.ctx, store.ConversationThreadID(mainGroup))
		if err != nil || thread == nil {
			t.Fatalf("group thread missing: %v", err)
		}
		return thread
	}
	group := func() GroupDetail {
		t.Helper()
		var detail GroupDetail
		if err := json.Unmarshal(call(t, c, "group.get", map[string]any{"conversation_id": mainGroup}), &detail); err != nil {
			t.Fatal(err)
		}
		return detail
	}
	ids := func(members []store.AvatarMember) []int64 {
		out := make([]int64, 0, len(members))
		for _, m := range members {
			out = append(out, m.PersonID)
		}
		return out
	}
	const photo = "mxc://most.local/book"
	if row, detail := hub(), group(); row.Avatar != photo || detail.Avatar != photo || len(row.AvatarMembers) > 0 {
		t.Fatalf("Automatic must use the source photo: %+v %+v", row, detail)
	}
	call(t, c, "group.set_photo", map[string]any{"conversation_id": mainGroup, "members": true})
	if row := hub(); row.Avatar != "" || !slices.Equal(ids(row.AvatarMembers), []int64{alice, bob, charlie}) ||
		row.AvatarMembers[0].Avatar != "mxc://most.local/alice" {
		t.Fatalf("Members must resolve canonical participants across chats: %+v", row)
	}
	if detail := group(); detail.Avatar != "" || detail.Photo == nil || !detail.Photo.Members || len(detail.Members) != 3 {
		t.Fatalf("Members must be the saved group choice: %+v", detail)
	}
	call(t, c, "group.set_photo", map[string]any{"conversation_id": mainGroup})
	if detail := group(); detail.Avatar != photo || detail.Photo != nil {
		t.Fatalf("Automatic must restore the source photo: %+v", detail)
	}
	exec(`UPDATE most_conversation SET avatar = '' WHERE id = ?`, secondGroup)
	if row := hub(); row.Avatar != "" || !slices.Equal(ids(row.AvatarMembers), []int64{alice, bob, charlie}) {
		t.Fatalf("Automatic must fall back to Members with no photo: %+v", row)
	}

	blastID, err := c.Store.SaveBlastGroup(c.ctx, 0, 0, "Book update", []store.BlastMember{
		{ThreadKey: "person:whatsapp/alice-fixture"},
		{ThreadKey: "conv:!book:most.local", ConversationKey: "conv:!book:most.local"},
		{ThreadKey: "person:whatsapp/missing-fixture"},
	})
	if err != nil {
		t.Fatal(err)
	}
	var list []blastGroup
	if err = json.Unmarshal(call(t, c, "blast.list", nil), &list); err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || !slices.Equal(ids(list[0].AvatarMembers), []int64{alice, bob}) {
		t.Fatalf("Blast list must use the chosen group channel and deduplicate people: %+v", list)
	}
	var detail blastGroup
	if err = json.Unmarshal(call(t, c, "blast.get", map[string]any{"id": blastID}), &detail); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(ids(detail.AvatarMembers), []int64{alice, bob}) {
		t.Fatalf("Blast header audience: %+v", detail.AvatarMembers)
	}
	exec(`DELETE FROM most_conversation_identity WHERE conversation_id = ? AND identity_id IN
		(SELECT identity_id FROM most_person_identity WHERE person_id = ?)`, mainGroup, bob)
	audiences, err := c.Store.BlastAvatarMembers(c.ctx, blastID)
	if err != nil || !slices.Equal(ids(audiences[blastID]), []int64{alice}) {
		t.Fatalf("Blast must reflect current known membership: %v, %v", audiences, err)
	}
}
