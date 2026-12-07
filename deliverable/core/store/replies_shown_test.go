package store

import (
	"context"
	"testing"
	"time"
)

// The Settings diagnostic (suggested-replies.md "Shown this week"): the bank's counted messages by
// network, and the incoming messages suggestions showed for, once each, for 30 days.
func TestReplyDiagnostic(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	_ = s.UpsertAccount(ctx, &Account{ID: "wa:1", Kind: "chat", Network: "whatsapp"})
	_ = s.UpsertAccount(ctx, &Account{ID: "tg:1", Kind: "chat", Network: "telegram"})
	wa, _, _ := s.EnsureConversation(ctx, "!alice:most.local", "wa:1", "dm")
	tg, _, _ := s.EnsureConversation(ctx, "!bob:most.local", "tg:1", "dm")
	insert := func(acct string, conv int64, nid string) {
		t.Helper()
		if _, err := s.InsertItem(ctx, &Item{AccountID: acct, ConversationID: conv, Kind: "message", NativeID: nid, TS: 1000,
			Summary: "ok", FromMe: true}, false); err != nil {
			t.Fatal(err)
		}
	}
	insert("wa:1", wa, "$w1")
	insert("wa:1", wa, "$w2")
	insert("tg:1", tg, "$t1")
	_, _ = s.DB.Exec(`INSERT INTO most_reply_group (id, norm, intent, lang, uses, score, score_ts, last_ts, pinned, pin_text, suppressed, updated_ts)
		VALUES (1, 'ok', 'ack', '', 4, 4, 0, 0, 0, '', 0, 0)`)
	for _, nid := range []string{"$w1", "$w2", "$t1", "$deleted-chat"} {
		if _, err := s.DB.Exec(`INSERT INTO most_reply_use (item_native_id, group_id, ts) VALUES (?, 1, 1000)`, nid); err != nil {
			t.Fatal(err)
		}
	}
	by, err := s.ReplyUsesByNetwork(ctx)
	if err != nil || len(by) != 2 || by[0] != (ReplyNetworkUses{"whatsapp", 2}) || by[1] != (ReplyNetworkUses{"telegram", 1}) {
		t.Fatalf("by network = %+v, %v", by, err)
	}

	now := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	note := func(nid, surface string, at time.Time) {
		t.Helper()
		if err := s.NoteReplyShown(ctx, nid, surface, at); err != nil {
			t.Fatal(err)
		}
	}
	note("$in1", "chat", now.Add(-time.Hour))
	note("$in1", "chat", now.Add(-time.Minute)) // opened again: still once
	note("$in1", "notification", now.Add(-time.Hour))
	note("$in2", "notification", now.Add(-2*24*time.Hour))
	note("$old", "chat", now.Add(-10*24*time.Hour))
	note("", "chat", now)
	if n, err := s.ReplyShownSince(ctx, now.Add(-7*24*time.Hour)); err != nil || n != 2 {
		t.Fatalf("shown this week = %d, %v", n, err)
	}
	// A note older than 30 days is dropped at the next one.
	note("$in3", "chat", now.Add(35*24*time.Hour))
	var rows int
	_ = s.DB.QueryRow(`SELECT COUNT(*) FROM most_reply_shown`).Scan(&rows)
	if rows != 1 {
		t.Fatalf("kept %d notes", rows)
	}
	if err := s.ClearReplyBank(ctx); err != nil {
		t.Fatal(err)
	}
	_ = s.DB.QueryRow(`SELECT COUNT(*) FROM most_reply_shown`).Scan(&rows)
	if rows != 0 {
		t.Fatalf("clear kept %d notes", rows)
	}
}
