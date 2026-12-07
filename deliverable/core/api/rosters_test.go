package api

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"go.mau.fi/mautrix-meta/pkg/messagix/table"
	"go.mau.fi/whatsmeow/types"
	"maunium.net/go/mautrix/bridgev2/networkid"
)

// WhatsApp's group list becomes a complete roster read: members by phone number when WhatsApp gives
// it, by privacy ID otherwise, the user left out, and a group's chat linked.
func TestWhatsAppRosterRead(t *testing.T) {
	pn := func(u string) types.JID { return types.NewJID(u, types.DefaultUserServer) }
	lid := func(u string) types.JID { return types.NewJID(u, types.HiddenUserServer) }
	groups := []*types.GroupInfo{{
		JID:       types.NewJID("120363000000000001", types.GroupServer),
		GroupName: types.GroupName{Name: "Climbing"},
		Participants: []types.GroupParticipant{
			{JID: pn("421905000100")}, // the user
			{JID: lid("111"), LID: lid("111"), PhoneNumber: pn("421905000101")}, // a privacy ID with its number
			{JID: lid("222"), LID: lid("222")},                                  // a privacy ID alone
		},
	}}
	ids := map[networkid.UserID]int64{}
	read, err := whatsappRosterRead("whatsapp:1", 5, groups, []string{"421905000100", "999"},
		func(types.JID) int64 { return 7 },
		func(u networkid.UserID, _ types.GroupParticipant) (int64, error) {
			ids[u] = int64(len(ids) + 1)
			return ids[u], nil
		})
	if err != nil {
		t.Fatal(err)
	}
	if len(read.Groups) != 1 || !read.Full || read.Now != 5 {
		t.Fatalf("read %+v", read)
	}
	g := read.Groups[0]
	if g.Title != "Climbing" || g.Size != 3 || !g.Complete || g.ConversationID != 7 || len(g.Members) != 2 {
		t.Fatalf("group %+v", g)
	}
	if _, ok := ids["421905000101"]; !ok {
		t.Fatalf("member not by phone number: %v", ids)
	}
	if _, ok := ids["lid-222"]; !ok {
		t.Fatalf("privacy-ID member missing: %v", ids)
	}
}

// Numbers are asked in batches of 20, never the user's own, and not again within 30 days.
func TestNumbersToAsk(t *testing.T) {
	now := time.Now()
	var phones []string
	for i := 0; i < 45; i++ {
		phones = append(phones, fmt.Sprintf("+1613555%04d", i))
	}
	phones = append(phones, "0905 000 000")
	asked := map[string]int64{"+16135550000": now.Add(-24 * time.Hour).UnixMilli(), "+16135550001": now.Add(-31 * 24 * time.Hour).UnixMilli()}
	batch, more := numbersToAsk(phones, asked, "+16135550002", now)
	if len(batch) != 20 || !more || batch[0] != "+16135550001" || slices.Contains(batch, "+16135550002") {
		t.Fatalf("batch %v more %v", batch, more)
	}
	batch, more = numbersToAsk(phones[40:], asked, "", now)
	if len(batch) != 5 || more {
		t.Fatalf("last batch %v more %v", batch, more)
	}
}

// Only rows Messenger marks as Facebook friends become friends, once each.
func TestMessengerFriends(t *testing.T) {
	got := messengerFriends(&table.LSTable{
		LSDeleteThenInsertContact: []*table.LSDeleteThenInsertContact{
			{Id: 1001, Name: "Alice Example", ContactViewerRelationship: table.FACEBOOK_FRIEND},
			{Id: 1002, Name: "Bob Example", ContactViewerRelationship: table.CONTACT_OF_VIEWER},
		},
		LSVerifyContactRowExists: []*table.LSVerifyContactRowExists{
			{ContactId: 1001, Name: "Alice Example", ContactViewerRelationship: table.FACEBOOK_FRIEND},
			{ContactId: 1003, Name: "Carol Example", ContactViewerRelationship: table.FACEBOOK_FRIEND},
		},
	})
	if len(got) != 2 || got[0].id != 1001 || got[0].name != "Alice Example" || got[1].id != 1003 {
		t.Fatalf("%+v", got)
	}
	if messengerFriends(nil) != nil {
		t.Fatal("nil table")
	}
}

// History counts become roster activity per group, in milliseconds, without the user, direct chats
// or broadcast senders.
func TestWhatsAppHistoryActivity(t *testing.T) {
	senders := []historySender{
		{chat: "120363000000000001@g.us", sender: "421905000101@s.whatsapp.net", count: 4, first: 10, last: 20},
		{chat: "120363000000000001@g.us", sender: "421905000100@s.whatsapp.net", count: 9, first: 5, last: 30},
		{chat: "120363000000000001@g.us", sender: "987654321@lid", count: 1, first: 15, last: 15},
		{chat: "120363000000000002@g.us", sender: "421905000102@s.whatsapp.net", count: 2, first: 40, last: 50},
		{chat: "120363000000000002@g.us", sender: "status@broadcast", count: 2, first: 40, last: 50},
		{chat: "421905000103@s.whatsapp.net", sender: "421905000103@s.whatsapp.net", count: 2, first: 40, last: 50},
	}
	ids := map[networkid.UserID]int64{}
	got, err := whatsappHistoryActivity(senders, []string{"421905000100"},
		func(types.JID) int64 { return 0 },
		func(u networkid.UserID, _ types.JID) (int64, error) {
			if ids[u] == 0 {
				ids[u] = int64(len(ids) + 1)
			}
			return ids[u], nil
		})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || len(got[0].Members) != 2 || len(got[1].Members) != 1 {
		t.Fatalf("activity %+v", got)
	}
	if m := got[0].Members[0]; m.Messages != 4 || m.FirstTS != 10000 || m.LastTS != 20000 {
		t.Fatalf("member %+v", m)
	}
}

// One page of Messenger threads keeps inbox one-to-one and group threads with their members and
// names, leaves out the user, Marketplace, requests and bots, and points at the oldest thread.
func TestMessengerThreadPage(t *testing.T) {
	const self = 100
	tbl := &table.LSTable{
		LSDeleteThenInsertThread: []*table.LSDeleteThenInsertThread{
			{ThreadKey: 201, ThreadType: table.ONE_TO_ONE, LastActivityTimestampMs: 5000, FolderName: "inbox", ParentThreadKey: -1},
			{ThreadKey: 900, ThreadType: table.GROUP_THREAD, ThreadName: "Climbing", LastActivityTimestampMs: 4000, FolderName: "inbox", ParentThreadKey: -1},
			{ThreadKey: 202, ThreadType: table.ONE_TO_ONE, LastActivityTimestampMs: 3500, FolderName: "pending", ParentThreadKey: -1},
			{ThreadKey: 901, ThreadType: table.MARKETPLACE, LastActivityTimestampMs: 3000, FolderName: "inbox", ParentThreadKey: -1},
			{ThreadKey: 203, ThreadType: table.AI_BOT, LastActivityTimestampMs: 2000, FolderName: "inbox", ParentThreadKey: -1},
		},
		LSAddParticipantIdToGroupThread: []*table.LSAddParticipantIdToGroupThread{
			{ThreadKey: 900, ContactId: self}, {ThreadKey: 900, ContactId: 301}, {ThreadKey: 900, ContactId: 302}, {ThreadKey: 900, ContactId: 301},
		},
		LSVerifyContactRowExists:      []*table.LSVerifyContactRowExists{{ContactId: 201, Name: "Alice Example"}, {ContactId: 301, Name: "Bob Example"}},
		LSUpsertSyncGroupThreadsRange: []*table.LSUpsertSyncGroupThreadsRange{{ParentThreadKey: -1, HasMoreBefore: true, MinThreadKey: 203, MinLastActivityTimestampMS: 2000}},
	}
	threads, next, more := messengerThreadPage(tbl, self)
	if !more || next.key != 203 || next.ts != 2000 {
		t.Fatalf("next %+v more %v", next, more)
	}
	if len(threads) != 2 {
		t.Fatalf("threads %+v", threads)
	}
	if dm := threads[0]; dm.group || len(dm.members) != 1 || dm.members[0].id != 201 || dm.members[0].name != "Alice Example" {
		t.Fatalf("dm %+v", dm)
	}
	if g := threads[1]; !g.group || g.name != "Climbing" || len(g.members) != 2 || g.activity != 4000 {
		t.Fatalf("group %+v", g)
	}
	if c := parseThreadsCursor(threadsCursor{key: 203, ts: 2000, read: 7}.String()); c.key != 203 || c.ts != 2000 || c.read != 7 {
		t.Fatalf("cursor %+v", c)
	}
	if c := parseThreadsCursor(""); c.ts != threadsStart {
		t.Fatalf("start %+v", c)
	}
}
