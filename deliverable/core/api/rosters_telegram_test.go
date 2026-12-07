//go:build !no_telegram

package api

import (
	"testing"

	"go.mau.fi/mautrix-telegram/pkg/gotd/tg"
	"maunium.net/go/mautrix/bridgev2/networkid"
)

// A dialog page queues small basic groups and supergroups for a member read, records larger ones
// with their count, skips channels, left and migrated groups, and gives the next page's offset.
func TestTelegramDialogGroups(t *testing.T) {
	small := &tg.Channel{ID: 20, Title: "Climbing", Megagroup: true}
	small.SetParticipantsCount(12)
	small.SetAccessHash(777)
	big := &tg.Channel{ID: 21, Title: "Town", Megagroup: true}
	big.SetParticipantsCount(400)
	news := &tg.Channel{ID: 22, Title: "News", Broadcast: true}
	news.SetParticipantsCount(5)
	bob := &tg.User{ID: 5}
	bob.SetAccessHash(55)
	dialogs := []tg.DialogClass{
		&tg.Dialog{Peer: &tg.PeerChat{ChatID: 10}, TopMessage: 1},
		&tg.Dialog{Peer: &tg.PeerChat{ChatID: 11}, TopMessage: 2},
		&tg.Dialog{Peer: &tg.PeerChat{ChatID: 12}, TopMessage: 3},
		&tg.Dialog{Peer: &tg.PeerChannel{ChannelID: 20}, TopMessage: 4},
		&tg.Dialog{Peer: &tg.PeerChannel{ChannelID: 21}, TopMessage: 5},
		&tg.Dialog{Peer: &tg.PeerChannel{ChannelID: 22}, TopMessage: 6},
		&tg.Dialog{Peer: &tg.PeerUser{UserID: 5}, TopMessage: 9},
	}
	chats := []tg.ChatClass{
		&tg.Chat{ID: 10, Title: "Choir", ParticipantsCount: 6},
		&tg.Chat{ID: 11, Title: "Old", ParticipantsCount: 3, Left: true},
		&tg.Chat{ID: 12, Title: "Moved", ParticipantsCount: 3, MigratedTo: &tg.InputChannel{ChannelID: 20}},
		small, big, news,
	}
	messages := []tg.MessageClass{&tg.Message{ID: 9, PeerID: &tg.PeerUser{UserID: 5}, Date: 1700000000}}
	page, next := telegramDialogGroups(dialogs, chats, messages, []tg.UserClass{bob})
	if len(page.Read) != 2 || page.Read[0].ID != "chat:10" || page.Read[0].Size != 6 ||
		page.Read[1].ID != "channel:20" || page.Read[1].Hash != 777 {
		t.Fatalf("read %+v", page.Read)
	}
	if len(page.Groups) != 1 || page.Groups[0].NativeID != "channel:21" || page.Groups[0].Size != 400 || page.Groups[0].Complete {
		t.Fatalf("recorded %+v", page.Groups)
	}
	if next == nil || next.Type != "user" || next.Peer != 5 || next.Hash != 55 || next.ID != 9 || next.Date != 1700000000 {
		t.Fatalf("next %+v", next)
	}
}

// A member read names members from the response, leaves out the user, bots and deleted accounts,
// and keeps only the count of a group whose answer hides members or is too large.
func TestTelegramRosterGroup(t *testing.T) {
	users := []tg.UserClass{
		&tg.User{ID: 1, FirstName: "Me"},
		&tg.User{ID: 2, FirstName: "Alice", LastName: "Example"},
		&tg.User{ID: 3, FirstName: "Helper", Bot: true},
		&tg.User{ID: 4, Deleted: true},
		&tg.User{ID: 5, FirstName: "Bob"},
	}
	names := map[networkid.UserID]string{}
	ensure := func(u networkid.UserID, name string) (int64, error) {
		names[u] = name
		return int64(len(names)), nil
	}
	p := rosterPending{ID: "chat:10", Title: "Choir", Size: 5}
	g, err := telegramRosterGroup(p, []int64{1, 2, 3, 4, 5, 2}, users, 5, true, 1, ensure)
	if err != nil {
		t.Fatal(err)
	}
	if !g.Complete || len(g.Members) != 2 || names["2"] != "Alice Example" || names["5"] != "Bob" || g.Size != 5 {
		t.Fatalf("group %+v names %v", g, names)
	}
	hidden, _ := telegramRosterGroup(rosterPending{ID: "channel:20"}, []int64{2}, users, 30, true, 1, ensure)
	if hidden.Complete || len(hidden.Members) != 0 || hidden.Size != 30 {
		t.Fatalf("hidden %+v", hidden)
	}
	large, _ := telegramRosterGroup(rosterPending{ID: "channel:21"}, []int64{2, 5}, users, 51, true, 1, ensure)
	if large.Complete || len(large.Members) != 0 {
		t.Fatalf("large %+v", large)
	}
	members := telegramChannelMembers([]tg.ChannelParticipantClass{
		&tg.ChannelParticipant{UserID: 2}, &tg.ChannelParticipantSelf{UserID: 1},
		&tg.ChannelParticipantLeft{Peer: &tg.PeerUser{UserID: 9}},
	})
	if len(members) != 2 {
		t.Fatalf("channel members %v", members)
	}
}
