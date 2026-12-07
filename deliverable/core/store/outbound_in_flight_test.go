package store

import (
	"context"
	"testing"
)

func TestOutboundInFlightCountsOnlyUnsettledSends(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	account := &Account{ID: "slack:fixture", Network: "slack", Kind: "chat"}
	if err := s.UpsertAccount(ctx, account); err != nil {
		t.Fatal(err)
	}
	conv, _, err := s.EnsureConversation(ctx, "fixture", account.ID, "dm")
	if err != nil {
		t.Fatal(err)
	}
	count := func() int {
		t.Helper()
		n, err := s.OutboundInFlight(ctx, 250)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := count(); n != 0 {
		t.Fatalf("empty store: %d in flight", n)
	}
	// Settled outcomes, including an uncertain one awaiting the user's check, never hold an update.
	for i, status := range []string{"sent", "delivered", "failed", "uncertain", ""} {
		it := &Item{AccountID: account.ID, ConversationID: conv, Kind: "message", NativeID: "$settled" + string(rune('a'+i)),
			FromMe: true, TS: int64(100 + i), Summary: "Hello Bob", SendStatus: status}
		if _, err = s.InsertItem(ctx, it, false); err != nil {
			t.Fatal(err)
		}
	}
	theirs := &Item{AccountID: account.ID, ConversationID: conv, Kind: "message", NativeID: "$theirs",
		TS: 200, Summary: "Hi Alice", SendStatus: "pending"}
	if _, err = s.InsertItem(ctx, theirs, false); err != nil {
		t.Fatal(err)
	}
	if n := count(); n != 0 {
		t.Fatalf("settled sends counted: %d", n)
	}
	for i, status := range []string{"pending", "retrying"} {
		it := &Item{AccountID: account.ID, ConversationID: conv, Kind: "message", NativeID: "$live" + string(rune('a'+i)),
			FromMe: true, TS: int64(300 + i), Summary: "On my way", SendStatus: status}
		if _, err = s.InsertItem(ctx, it, false); err != nil {
			t.Fatal(err)
		}
	}
	// A pending item from before this process started is an orphan a restart cannot interrupt.
	orphan := &Item{AccountID: account.ID, ConversationID: conv, Kind: "message", NativeID: "$orphan",
		FromMe: true, TS: 50, Summary: "Earlier", SendStatus: "pending"}
	if _, err = s.InsertItem(ctx, orphan, false); err != nil {
		t.Fatal(err)
	}
	if n := count(); n != 2 {
		t.Fatalf("pending and retrying: %d in flight, want 2", n)
	}
	// An older message retried by this process is in flight again.
	if _, err = s.DB.ExecContext(ctx, `INSERT INTO most_chat_send (item_id, profile_id, route_native, target_key, network, attempt_ts)
		VALUES (?, 'everything', 'fixture', 'fixture', 'slack', 260)`, orphan.ID); err != nil {
		t.Fatal(err)
	}
	if n := count(); n != 3 {
		t.Fatalf("retried orphan: %d in flight, want 3", n)
	}
	if _, err = s.DB.ExecContext(ctx, `UPDATE most_item SET send_status = 'sent' WHERE send_status IN ('pending', 'retrying')`); err != nil {
		t.Fatal(err)
	}
	if _, err = s.DB.ExecContext(ctx, `INSERT INTO most_blast (id, body_template, created_ts, confirmed_ts, status) VALUES (1, 'Hi', 1, 1, 'sending')`); err != nil {
		t.Fatal(err)
	}
	for i, status := range []string{"queued", "waiting", "sent", "failed", "sending"} {
		if _, err = s.DB.ExecContext(ctx, `INSERT INTO most_blast_recipient (blast_id, position, conversation_id, text, status, updated_ts)
			VALUES (1, ?, ?, 'Hi', ?, 1)`, i, conv, status); err != nil {
			t.Fatal(err)
		}
	}
	for _, status := range []string{"pending", "sent", "sending"} {
		if _, err = s.DB.ExecContext(ctx, `INSERT INTO most_scheduled_send (conversation_id, text, due_ts, status, created_ts, updated_ts)
			VALUES (?, 'Later', 1, ?, 1, 1)`, conv, status); err != nil {
			t.Fatal(err)
		}
	}
	if n := count(); n != 2 {
		t.Fatalf("one Blast route and one scheduled send dispatching: %d in flight, want 2", n)
	}
}
