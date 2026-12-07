package store

import (
	"context"
	"testing"
	"time"
)

// TestMessageRequestsStayOutOfTheHub checks requests.md "In the hub and the rail": a pending
// message request is listed in Requests only, and comes into the hub once it is no longer one.
func TestMessageRequestsStayOutOfTheHub(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	_ = s.UpsertAccount(ctx, &Account{ID: "signal:1", Kind: "chat", Network: "signal"})
	req, _, _ := s.EnsureConversation(ctx, "!req:most.local", "signal:1", "dm")
	known, _, _ := s.EnsureConversation(ctx, "!known:most.local", "signal:1", "dm")
	for i, conv := range []int64{req, known} {
		if _, err := s.InsertItem(ctx, &Item{AccountID: "signal:1", ConversationID: conv, Kind: "message",
			NativeID: "$m" + string(rune('a'+i)), TS: int64(1000 + i), Summary: "first words"}, true); err != nil {
			t.Fatal(err)
		}
	}
	_, _ = s.InsertItem(ctx, &Item{AccountID: "signal:1", ConversationID: req, Kind: "message", NativeID: "$later", TS: 3000, Summary: "second"}, true)
	changed, err := s.SetConversationRequest(ctx, req, true)
	if err != nil || !changed {
		t.Fatalf("SetConversationRequest = %v, %v", changed, err)
	}
	if again, _ := s.SetConversationRequest(ctx, req, true); again {
		t.Fatal("setting the same flag twice reported a change")
	}
	threads, err := s.ListThreads(ctx, HubFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(threads) != 1 || threads[0].ConversationID != known {
		t.Fatalf("hub = %+v, want only the known chat", threads)
	}
	if hub, _ := s.ListHub(ctx, 10, false); len(hub) != 1 {
		t.Fatalf("ListHub = %d rows, want 1", len(hub))
	}
	reqs, err := s.RequestConversations(ctx)
	if err != nil || len(reqs) != 1 || reqs[0].ID != req || !reqs[0].Request {
		t.Fatalf("RequestConversations = %+v, %v", reqs, err)
	}
	if first, _ := s.FirstIncomingSummary(ctx, req); first != "first words" {
		t.Fatalf("first message = %q", first)
	}
	if changed, _ = s.SetConversationRequest(ctx, req, false); !changed {
		t.Fatal("clearing the flag reported no change")
	}
	if threads, _ = s.ListThreads(ctx, HubFilter{}); len(threads) != 2 {
		t.Fatalf("after accepting, hub = %d rows, want 2", len(threads))
	}
}

// TestUpgradeFillsMessageRequests checks the v11 upgrade: chats whose stored m.bridge state says
// message request become requests.
func TestUpgradeFillsMessageRequests(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	_ = s.UpsertAccount(ctx, &Account{ID: "x:1", Kind: "chat", Network: "x"})
	req, _, _ := s.EnsureConversation(ctx, "!req:most.local", "x:1", "dm")
	other, _, _ := s.EnsureConversation(ctx, "!other:most.local", "x:1", "dm")
	for _, q := range []string{
		`INSERT INTO most_mx_state (room_id, type, state_key, content, ts) VALUES ('!req:most.local', 'm.bridge', '', '{"channel":{"id":"1","com.beeper.message_request":true}}', 1)`,
		`INSERT INTO most_mx_state (room_id, type, state_key, content, ts) VALUES ('!other:most.local', 'm.bridge', '', '{"channel":{"id":"2"}}', 1)`,
		`DELETE FROM most_request_chat`,
		`UPDATE most_version SET version = 10`,
	} {
		if _, err := s.DB.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if err := s.Upgrade(ctx); err != nil {
		t.Fatal(err)
	}
	a, _ := s.GetConversation(ctx, req)
	b, _ := s.GetConversation(ctx, other)
	if !a.Request || b.Request {
		t.Fatalf("request flags = %v, %v; want true, false", a.Request, b.Request)
	}
}

func TestReplaceRequestsSeedsAnnouncesAndDrops(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	_ = s.UpsertAccount(ctx, &Account{ID: "discord:1", Kind: "chat", Network: "discord"})
	kinds := []string{RequestFriend}
	// The first read seeds: nothing is announced.
	fresh, changed, err := s.ReplaceRequests(ctx, "discord:1", kinds, []*StoredRequest{{Kind: RequestFriend, NativeID: "u1", Name: "Ada"}}, true)
	if err != nil || len(fresh) != 0 || !changed {
		t.Fatalf("seed = %v, %v, %v", fresh, changed, err)
	}
	// A later read announces only the new one, keeps the first, and updates its name.
	fresh, changed, err = s.ReplaceRequests(ctx, "discord:1", kinds, []*StoredRequest{
		{Kind: RequestFriend, NativeID: "u1", Name: "Ada L."}, {Kind: RequestFriend, NativeID: "u2", Name: "Grace"}}, false)
	if err != nil || len(fresh) != 1 || fresh[0].NativeID != "u2" || !changed {
		t.Fatalf("second read = %+v, %v, %v", fresh, changed, err)
	}
	all, _ := s.ListRequests(ctx)
	if len(all) != 2 || all[0].Network != "discord" {
		t.Fatalf("stored = %+v", all)
	}
	byNative := map[string]*StoredRequest{}
	for _, r := range all {
		byNative[r.NativeID] = r
	}
	if byNative["u1"].Name != "Ada L." || !byNative["u1"].Notified || byNative["u2"].Notified {
		t.Fatalf("rows = %+v %+v", byNative["u1"], byNative["u2"])
	}
	// The same answer again changes nothing.
	if fresh, changed, _ = s.ReplaceRequests(ctx, "discord:1", kinds, []*StoredRequest{
		{Kind: RequestFriend, NativeID: "u1", Name: "Ada L."}, {Kind: RequestFriend, NativeID: "u2", Name: "Grace"}}, false); changed || len(fresh) != 0 {
		t.Fatalf("unchanged read = %v, %v", fresh, changed)
	}
	// A request answered elsewhere leaves.
	if _, changed, _ = s.ReplaceRequests(ctx, "discord:1", kinds, []*StoredRequest{{Kind: RequestFriend, NativeID: "u2", Name: "Grace"}}, false); !changed {
		t.Fatal("dropping a request reported no change")
	}
	if all, _ = s.ListRequests(ctx); len(all) != 1 || all[0].NativeID != "u2" {
		t.Fatalf("after drop = %+v", all)
	}
	// Removing the account removes its requests.
	if err = s.DeleteAccountData(ctx, "discord:1"); err != nil {
		t.Fatal(err)
	}
	if all, _ = s.ListRequests(ctx); len(all) != 0 {
		t.Fatalf("after account removal = %+v", all)
	}
}

func TestNotInContacts(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	_ = s.UpsertAccount(ctx, &Account{ID: "whatsapp:1", Kind: "chat", Network: "whatsapp"})
	now := time.Now().UnixMilli()
	mk := func(native, ident string, fromMe bool) int64 {
		t.Helper()
		conv, _, _ := s.EnsureConversation(ctx, native, "whatsapp:1", "dm")
		idn, _, _ := s.EnsureIdentity(ctx, "whatsapp", ident, "@whatsapp_"+ident+":most.local")
		_ = s.AddConversationIdentity(ctx, conv, idn)
		res, err := s.DB.Exec(`INSERT INTO most_person (display_name) VALUES (?)`, ident)
		if err != nil {
			t.Fatal(err)
		}
		pid, _ := res.LastInsertId()
		if _, err = s.DB.Exec(`INSERT INTO most_person_identity (person_id, identity_id, source) VALUES (?, ?, 'auto')`, pid, idn); err != nil {
			t.Fatal(err)
		}
		if _, err = s.DB.Exec(`UPDATE most_conversation SET thread_person_id = ? WHERE id = ?`, pid, conv); err != nil {
			t.Fatal(err)
		}
		_, _ = s.InsertItem(ctx, &Item{AccountID: "whatsapp:1", ConversationID: conv, Kind: "message", NativeID: "$in" + ident, TS: now, Summary: "hello", SenderIdentityID: &idn}, true)
		if fromMe {
			_, _ = s.InsertItem(ctx, &Item{AccountID: "whatsapp:1", ConversationID: conv, Kind: "message", NativeID: "$out" + ident, TS: now + 1, Summary: "hi", FromMe: true}, true)
		}
		return idn
	}
	mk("!stranger:most.local", "100", false)
	contact := mk("!contact:most.local", "200", false)
	mk("!replied:most.local", "300", true)
	nets := []string{"whatsapp"}
	since := now - int64(time.Hour/time.Millisecond)
	// Before the directory ever synced, nothing is pointed out.
	if got, _ := s.NotInContacts(ctx, nets, since); len(got) != 0 {
		t.Fatalf("before a directory sync = %d chats", len(got))
	}
	if err := s.AddIdentitySource(ctx, contact, "whatsapp:1", OriginDirectory, "address_book", 1); err != nil {
		t.Fatal(err)
	}
	got, err := s.NotInContacts(ctx, nets, since)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].NativeID != "!stranger:most.local" {
		t.Fatalf("not in contacts = %+v", got)
	}
	if got, _ = s.NotInContacts(ctx, nets, now+10); len(got) != 0 {
		t.Fatal("a chat older than the window was listed")
	}
}

// TestRequestPictureIsKept checks that a request's downloaded picture is kept with it, and a later
// read with the same picture leaves the row alone; FirstIncomingSender names the first sender.
func TestRequestPictureIsKept(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	_ = s.UpsertAccount(ctx, &Account{ID: "discord:1", Kind: "chat", Network: "discord"})
	const picture = "mxc://most.local/eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"
	fresh, _, err := s.ReplaceRequests(ctx, "discord:1", []string{RequestFriend},
		[]*StoredRequest{{Kind: RequestFriend, NativeID: "1001", Name: "Alice"}}, false)
	if err != nil || len(fresh) != 1 {
		t.Fatalf("fresh = %v, %v", fresh, err)
	}
	if err = s.SetRequestAvatar(ctx, fresh[0].ID, picture); err != nil {
		t.Fatal(err)
	}
	_, changed, err := s.ReplaceRequests(ctx, "discord:1", []string{RequestFriend},
		[]*StoredRequest{{Kind: RequestFriend, NativeID: "1001", Name: "Alice", Avatar: picture}}, false)
	if err != nil || changed {
		t.Fatalf("second read changed = %v, %v", changed, err)
	}
	got, err := s.GetRequest(ctx, fresh[0].ID)
	if err != nil || got == nil || got.Avatar != picture {
		t.Fatalf("stored = %+v, %v", got, err)
	}

	conv, _, _ := s.EnsureConversation(ctx, "!req:most.local", "discord:1", "dm")
	if sender, err := s.FirstIncomingSender(ctx, conv); err != nil || sender != 0 {
		t.Fatalf("empty chat sender = %d, %v", sender, err)
	}
	alice, _, _ := s.EnsureIdentity(ctx, "discord", "1001", "")
	bob, _, _ := s.EnsureIdentity(ctx, "discord", "1002", "")
	for i, sender := range []int64{bob, alice} {
		_, _ = s.InsertItem(ctx, &Item{AccountID: "discord:1", ConversationID: conv, Kind: "message",
			NativeID: "$" + string(rune('a'+i)), TS: int64(1000 - i*10), Summary: "hi", SenderIdentityID: &sender}, true)
	}
	if sender, err := s.FirstIncomingSender(ctx, conv); err != nil || sender != alice {
		t.Fatalf("first sender = %d, %v, want Alice %d", sender, err, alice)
	}
}
