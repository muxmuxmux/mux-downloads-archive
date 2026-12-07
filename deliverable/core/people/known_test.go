package people

import (
	"fmt"
	"testing"

	"most/core/store"
)

// conv creates a conversation of the account with the given members.
func (f *fixture) groupConv(native, account, kind, title string, members ...int64) int64 {
	f.t.Helper()
	id, _, err := f.s.EnsureConversation(f.ctx, native, account, kind)
	if err != nil {
		f.t.Fatal(err)
	}
	_ = f.s.SetConversationTitle(f.ctx, id, title)
	for _, m := range members {
		if err = f.s.AddConversationIdentity(f.ctx, id, m); err != nil {
			f.t.Fatal(err)
		}
	}
	return id
}

func (f *fixture) inAnyCluster(identity int64) bool {
	return clusterOf(f.e.Clusters(), f.personOf(identity)) != nil
}

// TestSearchResultsNeverSuggested: a person known only from a live search, even one the user
// tapped (a lookup), never appears in a suggestion or a cluster (people.md "Suggestions").
func TestSearchResultsNeverSuggested(t *testing.T) {
	f := newFixture(t)
	wa := f.chatIdent("whatsapp:1", "whatsapp", "16135550101", "Alice", "phone:+16135550101")
	tg := f.chatIdent("telegram:1", "telegram", "200", "Alice Stone")
	searched := f.dirIdent("messenger:me", store.OriginSearch, "", "messenger", "91", "Alice Stone")
	tapped := f.dirIdent("instagram:me", store.OriginSearch, "", "instagram", "92", "Alice Stone")
	if err := f.s.UseIdentity(f.ctx, tapped, "instagram:me"); err != nil {
		t.Fatal(err)
	}
	// A search result that says it is a friend is still only a search result.
	friendly := f.dirIdent("linkedin:me", store.OriginSearch, "friend", "linkedin", "93", "Alice Stone")
	f.recompute()
	if !f.suggested(wa, tg) {
		t.Fatal("two chats not suggested")
	}
	for _, id := range []int64{searched, tapped, friendly} {
		if f.inAnyCluster(id) {
			t.Errorf("search result %d pulled into a cluster: %+v", id, f.e.Clusters())
		}
		for _, other := range []int64{wa, tg} {
			if f.suggested(id, other) {
				t.Errorf("search result %d suggested", id)
			}
		}
	}
}

// TestStrangerAndFriendNotSuggested: a person the user has no relationship with (a workspace
// member, someone seen only in a big group) is not suggested against a friend.
func TestStrangerAndFriendNotSuggested(t *testing.T) {
	f := newFixture(t)
	friend := f.chatIdent("whatsapp:1", "whatsapp", "16135550101", "Bob Lane", "phone:+16135550101")
	member := f.dirIdent("slack:me", store.OriginDirectory, "member", "slack", "T1-U9", "Bob Lane")
	// Someone seen only in a big Telegram group.
	big := []int64{f.ident("telegram", "300", "Bob")}
	for i := 0; i < smallGroupMembers; i++ {
		big = append(big, f.ident("telegram", fmt.Sprint(400+i), fmt.Sprint("Member ", i)))
	}
	f.groupConv("!tg-big", "telegram:1", "group", "Big group", big...)
	f.recompute()
	if f.suggested(friend, member) || f.inAnyCluster(member) {
		t.Error("workspace member suggested")
	}
	if f.suggested(friend, big[0]) || f.inAnyCluster(big[0]) {
		t.Error("big-group stranger suggested")
	}
	if f.inAnyCluster(friend) {
		t.Errorf("a friend with only strangers alike has a card: %+v", f.e.Clusters())
	}
}

// TestTwoFriendsSuggested: people the user knows give a suggestion, whether known by chat, a
// small group, a contact card or a directory connection.
func TestTwoFriendsSuggested(t *testing.T) {
	f := newFixture(t)
	chat := f.chatIdent("whatsapp:1", "whatsapp", "16135550101", "Carol", "phone:+16135550101")
	conn := f.dirIdent("linkedin:me", store.OriginDirectory, "connection", "linkedin", "ACoAA9", "Carol Hart")
	// Someone the user shares a small group with.
	small := f.ident("telegram", "500", "Dan Moss")
	other := f.ident("telegram", "501", "Eve")
	f.groupConv("!tg-small", "telegram:1", "group", "Book club", small, other)
	card := f.ident("androidcontacts", "device/7", "Dan")
	f.recompute()
	if !f.suggested(chat, conn) {
		t.Error("chat and LinkedIn connection not suggested")
	}
	if !f.suggested(small, card) {
		t.Error("small-group member and contact card not suggested")
	}
}

// TestIncompleteGroupNotSuggested: a group whose network does not hand over full member lists
// (Telegram) is never suggested, even with the same known members; two complete lists are.
func TestIncompleteGroupNotSuggested(t *testing.T) {
	f := newFixture(t)
	for _, a := range []*store.Account{
		{ID: "whatsapp:1", Kind: "chat", Network: "whatsapp", BridgeID: "whatsapp", LoginID: "16135550000"},
		{ID: "messenger:9", Kind: "chat", Network: "messenger", BridgeID: "messenger", LoginID: "9"},
		{ID: "telegram:5", Kind: "chat", Network: "telegram", BridgeID: "telegram", LoginID: "5"},
	} {
		if err := f.s.UpsertAccount(f.ctx, a); err != nil {
			t.Fatal(err)
		}
	}
	names := []string{"Ann", "Ben", "Cid"}
	var wa, fb, tg []int64
	for i, n := range names {
		wa = append(wa, f.ident("whatsapp", fmt.Sprint("1613555020", i), n, fmt.Sprint("phone:+1613555020", i)))
		fb = append(fb, f.ident("messenger", fmt.Sprint(700+i), n))
		tg = append(tg, f.ident("telegram", fmt.Sprint(800+i), n))
	}
	waG := f.groupConv("!wa-trip", "whatsapp:1", "group", "Trip", wa...)
	fbG := f.groupConv("!fb-trip", "messenger:9", "group", "Trip", fb...)
	tgG := f.groupConv("!tg-trip", "telegram:5", "group", "Trip", tg...)
	f.recompute()
	for i := range names {
		if _, _, err := f.e.Merge(f.ctx, nil, []int64{wa[i], fb[i], tg[i]}); err != nil {
			t.Fatal(err)
		}
	}
	var waFB bool
	for _, s := range f.e.GroupSuggestions() {
		ids := map[int64]bool{s.ConversationIDs[0]: true, s.ConversationIDs[1]: true}
		if ids[tgG] {
			t.Errorf("Telegram group with an unverifiable member list suggested: %+v", s)
		}
		if ids[waG] && ids[fbG] {
			waFB = true
		}
	}
	if !waFB {
		t.Errorf("two complete groups with the same members not suggested: %+v", f.e.GroupSuggestions())
	}
}
