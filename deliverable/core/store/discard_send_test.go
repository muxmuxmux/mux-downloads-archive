package store

import (
	"context"
	"testing"
)

func TestBlastDiscardFailedRecipientKeepsSentAndAttemptLedger(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	account := &Account{ID: "telegram:fixture", Network: "telegram", Kind: "chat"}
	if err := s.UpsertAccount(ctx, account); err != nil {
		t.Fatal(err)
	}
	const room = "!fixture:most.local"
	conv, _, err := s.EnsureConversation(ctx, room, account.ID, "group")
	if err != nil {
		t.Fatal(err)
	}
	group, err := s.SaveBlastGroup(ctx, 0, 0, "Fixture", nil)
	if err != nil {
		t.Fatal(err)
	}
	route := &BroadcastRecipient{ConversationID: conv, Network: account.Network, Text: "Fixture",
		FrozenAccountID: account.ID, FrozenConversationNativeID: room}
	dispatch, err := s.CreateSavedBlast(ctx, "Fixture", []*BroadcastRecipient{route, route}, group, 1, "review")
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.GetBroadcast(ctx, dispatch)
	if err != nil {
		t.Fatal(err)
	}
	for i, native := range []string{"$failed", "$sent"} {
		recipient := b.Recipients[i].ID
		if claimed, err := s.MarkRecipientSending(ctx, recipient); err != nil || !claimed {
			t.Fatalf("claim = %t, %v", claimed, err)
		}
		item := &Item{Kind: "message", ConversationID: conv, AccountID: account.ID, NativeID: native,
			FromMe: true, TS: now(), SendStatus: "pending"}
		if _, err := s.InsertItem(WithBlastRecipient(ctx, recipient), item, false); err != nil {
			t.Fatal(err)
		}
		if err := s.FinishSavedRecipient(ctx, recipient, nil); err != nil {
			t.Fatal(err)
		}
		status := []string{"failed", "sent"}[i]
		if _, err := s.SetItemSendStatus(ctx, native, status, ""); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.DiscardFailedReviewedRecipient(ctx, dispatch, b.Recipients[1].ID); err == nil {
		t.Fatal("discarded a sent route")
	}
	if err := s.DiscardFailedItem(ctx, conv, "$sent"); err == nil {
		t.Fatal("discarded a sent message")
	}
	removed, err := s.DiscardFailedReviewedRecipient(ctx, dispatch, b.Recipients[0].ID)
	if err != nil || len(removed) != 1 || removed[0].NativeID != "$failed" {
		t.Fatalf("discard = %+v, %v", removed, err)
	}
	if item, err := s.ItemByNativeID(ctx, "$failed"); err != nil || item != nil {
		t.Fatalf("failed item remains: %+v %v", item, err)
	}
	if item, err := s.ItemByNativeID(ctx, "$sent"); err != nil || item == nil {
		t.Fatalf("sent item lost: %+v %v", item, err)
	}
	if err := s.RetrySavedBlast(ctx, group, dispatch); err != nil {
		t.Fatal(err)
	}
	after, err := s.GetBroadcast(ctx, dispatch)
	if err != nil || after == nil || after.Total != 1 || after.Sent != 1 || after.Queued != 0 {
		t.Fatalf("discarded route still visible or retryable: %+v %v", after, err)
	}
	if count, _, err := s.BroadcastSendsSince(ctx, account.Network, 1); err != nil || count != 2 {
		t.Fatalf("attempt ledger changed: %d %v", count, err)
	}
}
