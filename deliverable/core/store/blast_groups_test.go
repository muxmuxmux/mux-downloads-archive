package store

import (
	"context"
	"testing"
)

func TestBlastDeferredAddressBindsOnlyExactAccountAndFollowsMailboxThread(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	for _, account := range []string{"gmail:sender", "gmail:other"} {
		if err := s.UpsertAccount(ctx, &Account{ID: account, Network: "gmail", Kind: "email"}); err != nil {
			t.Fatal(err)
		}
	}
	groupID, err := s.SaveBlastGroupInProfile(ctx, 0, 0, "Address fixture", "profile:work", nil)
	if err != nil {
		t.Fatal(err)
	}
	dispatch, err := s.CreateSavedBlast(ctx, "Hello", []*BroadcastRecipient{{
		Network: "gmail", Text: "Hello", FrozenAccountID: "gmail:sender",
		AddressRoute: "fixture-address", ProfileID: "profile:work",
	}}, groupID, 1, "fixture-address-review")
	if err != nil {
		t.Fatal(err)
	}
	load := func() *BroadcastRecipient {
		t.Helper()
		b, err := s.GetBroadcast(ctx, dispatch)
		if err != nil || b == nil || len(b.Recipients) != 1 {
			t.Fatalf("queued deferred route: %+v, %v", b, err)
		}
		return b.Recipients[0]
	}
	r := load()
	if r.ConversationID != 0 || r.AddressRoute != "fixture-address" || r.ProfileID != "profile:work" {
		t.Fatalf("queued route has a premature conversation or lost its scope: %+v", r)
	}
	if marked, err := s.MarkRecipientSending(ctx, r.ID); err != nil || !marked {
		t.Fatalf("starting attempt: %v, %v", marked, err)
	}
	var wrong, provisional, synced int64
	for _, fixture := range []struct {
		name, account string
		id            *int64
	}{
		{"wrong", "gmail:other", &wrong}, {"outgoing", "gmail:sender", &provisional}, {"thread", "gmail:sender", &synced},
	} {
		*fixture.id, _, err = s.EnsureConversation(ctx, fixture.name, fixture.account, "email_thread")
		if err != nil {
			t.Fatal(err)
		}
	}
	send := WithBlastRecipient(ctx, r.ID)
	outgoing := &Item{NativeID: "fixture-send", Kind: "email", FromMe: true, TS: 1, SendStatus: "pending",
		AccountID: "gmail:other", ConversationID: wrong}
	if _, err := s.InsertItem(send, outgoing, false); err == nil {
		t.Fatal("wrong-account item escaped the transaction")
	}
	outgoing.AccountID, outgoing.ConversationID = "gmail:sender", provisional
	if ok, err := s.InsertItem(send, outgoing, false); err != nil || !ok {
		t.Fatalf("pending exact-address item was not bound: %v, %v", ok, err)
	}
	if got := load(); got.ConversationID != provisional || got.ItemNativeID != outgoing.NativeID {
		t.Fatalf("provisional source was not retained: %+v", got)
	}
	if err := s.MoveItem(ctx, outgoing.ID, synced); err != nil {
		t.Fatal(err)
	}
	if got := load(); got.ConversationID != synced || got.AddressRoute != "fixture-address" {
		t.Fatalf("mailbox reconciliation lost the frozen source: %+v", got)
	}
}

func TestBlastReviewMigrationAndAttempts(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	legacyID, err := s.CreateBroadcast(ctx, "Legacy", []*BroadcastRecipient{{ConversationID: 99, Network: "telegram", Text: "Legacy"}})
	if err != nil {
		t.Fatal(err)
	}
	// The version marker can lag behind a completed upgrade. Replaying v34 must preserve data.
	if _, err := s.DB.Exec(`UPDATE most_version SET version = 33`); err != nil {
		t.Fatal(err)
	}
	if err = s.Upgrade(ctx); err != nil {
		t.Fatal(err)
	}
	if old, err := s.GetBroadcast(ctx, legacyID); err != nil || old.BlastGroupID != 0 || old.Queued != 1 {
		t.Fatalf("legacy history: %+v, %v", old, err)
	}
	if err = s.UpsertAccount(ctx, &Account{ID: "telegram:fixture", Network: "telegram", Kind: "chat"}); err != nil {
		t.Fatal(err)
	}
	conv, _, err := s.EnsureConversation(ctx, "!group:most.local", "telegram:fixture", "group")
	if err != nil {
		t.Fatal(err)
	}
	groupID, err := s.SaveBlastGroup(ctx, 0, 0, "Friday", nil)
	if err != nil {
		t.Fatal(err)
	}
	otherID, err := s.SaveBlastGroup(ctx, 0, 0, "Saturday", nil)
	if err != nil {
		t.Fatal(err)
	}
	create := func(g int64, token string) (int64, int64) {
		t.Helper()
		bid, err := s.CreateSavedBlast(ctx, "Hi", []*BroadcastRecipient{{ConversationID: conv, Network: "telegram", Text: "Hi",
			FrozenAccountID: "telegram:fixture", FrozenConversationNativeID: "!group:most.local"}}, g, 1, token)
		if err != nil {
			t.Fatal(err)
		}
		b, err := s.GetBroadcast(ctx, bid)
		if err != nil || b == nil || len(b.Recipients) != 1 {
			t.Fatalf("dispatch: %+v, %v", b, err)
		}
		return bid, b.Recipients[0].ID
	}
	first, firstRecipient := create(groupID, "review1")
	second, secondRecipient := create(otherID, "review2")

	insert := func(name string, ts int64, fromMe bool, status string, payload string, rc int64) int64 {
		t.Helper()
		it := &Item{AccountID: "telegram:fixture", ConversationID: conv, Kind: "message", NativeID: name,
			TS: ts, FromMe: fromMe, SendStatus: status, Payload: []byte(payload)}
		if ok, err := s.InsertItem(WithBlastRecipient(ctx, rc), it, false); err != nil || !ok {
			t.Fatalf("insert %s: %v, %v", name, ok, err)
		}
		return it.ID
	}
	markSending := func(id int64) {
		t.Helper()
		if ok, err := s.MarkRecipientSending(ctx, id); err != nil || !ok {
			t.Fatalf("mark sending: %v, %v", ok, err)
		}
	}
	markSending(firstRecipient)
	insert("$first", 1000, true, "pending", "", firstRecipient)
	if _, err = s.RecoverInterruptedSends(ctx); err != nil {
		t.Fatal(err)
	}
	b, err := s.GetBroadcast(ctx, first)
	if err != nil || b.Sent != 0 || b.Recipients[0].Status != "accepted" {
		t.Fatalf("a bound but unacknowledged attempt after restart: %+v, %v", b, err)
	}
	if err = s.RetrySavedBlast(ctx, groupID, first); err != nil {
		t.Fatal(err)
	}
	b, _ = s.GetBroadcast(ctx, first)
	if b.Recipients[0].Status != "accepted" {
		t.Fatal("retry requeued an unacknowledged attempt")
	}
	beforeAck := insert("$early", 1005, false, "", "", 0)
	if matches, err := s.BlastIncomingItems(ctx, 0, beforeAck); err != nil || len(matches) != 0 {
		t.Fatalf("matched to an unacknowledged send: %+v, %v", matches, err)
	}
	if _, err = s.SetItemSendStatus(ctx, "$first", "sent", ""); err != nil {
		t.Fatal(err)
	}
	b, _ = s.GetBroadcast(ctx, first)
	if b.Sent != 1 || b.Recipients[0].ItemStatus != "sent" {
		t.Fatalf("acknowledgement progress: %+v", b)
	}
	inferred := insert("$a", 1010, false, "", "", 0)
	ordinaryWhileOpen := insert("$a-reply", 1015, false, "", `{"m.relates_to":{"m.in_reply_to":{"event_id":"$a"}}}`, 0)
	unknownQuote := insert("$unknown-reply", 1018, false, "", `{"m.relates_to":{"m.in_reply_to":{"event_id":"$missing"}}}`, 0)
	insert("$direct", 1020, true, "", "", 0)
	afterDirect := insert("$b", 1030, false, "", "", 0)
	quote := insert("$c", 1040, false, "", `{"m.relates_to":{"m.in_reply_to":{"event_id":"$first"}}}`, 0)
	ordinaryQuote := insert("$d", 1050, false, "", `{"m.relates_to":{"m.in_reply_to":{"event_id":"$direct"}}}`, 0)
	markSending(secondRecipient)
	insert("$second", 1060, true, "pending", "", secondRecipient)
	if _, err = s.SetItemSendStatus(ctx, "$second", "read", ""); err != nil {
		t.Fatal(err)
	}
	if err = s.FinishSavedRecipient(ctx, secondRecipient, nil); err != nil {
		t.Fatal(err)
	}
	later := insert("$e", 1070, false, "", `{"m.relates_to":{"is_falling_back":true,"m.in_reply_to":{"event_id":"$first"}}}`, 0)
	beforeLateSync := insert("$f", 1080, false, "", "", 0)
	insert("$late-device-send", 1075, true, "", "", 0)
	tie := insert("$g", 1075, false, "", "", 0)
	want := map[int64]struct {
		broadcast int64
		how       string
	}{
		beforeAck: {first, "inferred"}, inferred: {first, "inferred"}, ordinaryWhileOpen: {first, "inferred"},
		unknownQuote: {0, ""}, afterDirect: {0, ""},
		quote: {first, "quote"}, ordinaryQuote: {0, ""}, later: {second, "inferred"},
		beforeLateSync: {0, ""}, tie: {0, ""},
	}
	for item, expected := range want {
		matches, err := s.BlastIncomingItems(ctx, 0, item)
		if err != nil {
			t.Fatal(err)
		}
		if expected.broadcast == 0 && len(matches) != 0 || expected.broadcast != 0 &&
			(len(matches) != 1 || matches[0].BroadcastID != expected.broadcast || matches[0].Association != expected.how) {
			t.Errorf("item %d: %+v, want %+v", item, matches, expected)
		}
	}
	if matches, err := s.BlastIncomingItems(ctx, groupID, 0); err != nil || len(matches) != 4 {
		t.Fatalf("first group timeline: %+v, %v", matches, err)
	}
	history, err := s.ListBroadcasts(ctx)
	if err != nil || len(history) != 1 || history[0].ID != legacyID {
		t.Fatalf("one-off history: %+v, %v", history, err)
	}
}

func TestBlastOnlyConclusiveFailuresRetry(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	if err := s.UpsertAccount(ctx, &Account{ID: "telegram:fixture", Network: "telegram", Kind: "chat"}); err != nil {
		t.Fatal(err)
	}
	conv, _, err := s.EnsureConversation(ctx, "!group:most.local", "telegram:fixture", "group")
	if err != nil {
		t.Fatal(err)
	}
	group, err := s.SaveBlastGroup(ctx, 0, 0, "Friday", nil)
	if err != nil {
		t.Fatal(err)
	}
	route := &BroadcastRecipient{ConversationID: conv, Network: "telegram", Text: "Hello",
		FrozenAccountID: "telegram:fixture", FrozenConversationNativeID: "!group:most.local"}
	id, err := s.CreateSavedBlast(ctx, "Hello", []*BroadcastRecipient{route, route, route}, group, 1, "review")
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.GetBroadcast(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	for i, r := range b.Recipients {
		if sending, err := s.MarkRecipientSending(ctx, r.ID); err != nil || !sending {
			t.Fatalf("mark sending: %v %v", sending, err)
		}
		if i == 2 {
			continue // Interrupted before the attempt could bind a source item.
		}
		native, status := "$reject", "failed"
		if i == 1 {
			native, status = "$network-timeout", "uncertain"
		}
		it := &Item{NativeID: native, AccountID: route.FrozenAccountID, ConversationID: conv, Kind: "message", FromMe: true, SendStatus: "pending"}
		if _, err := s.InsertItem(WithBlastRecipient(ctx, r.ID), it, false); err != nil {
			t.Fatal(err)
		}
		if _, err = s.SetItemSendStatus(ctx, native, status, "provider result"); err != nil {
			t.Fatal(err)
		}
		if err := s.FinishSavedRecipient(ctx, r.ID, nil); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = s.RecoverInterruptedSends(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.RetrySavedBlast(ctx, group, id); err != nil {
		t.Fatal(err)
	}
	b, err = s.GetBroadcast(ctx, id)
	if err != nil || b.Queued != 1 || b.Uncertain != 2 || b.Recipients[0].Status != "queued" {
		t.Fatalf("retry statuses: %+v, %v", b, err)
	}
}
