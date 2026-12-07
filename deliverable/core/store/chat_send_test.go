package store

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"
)

func TestChatSendMigrationKeepsLegacyFailureAndDoesNotAuthorizeRetry(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite3", ":memory:?_foreign_keys=on")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	s := New(db)
	if err = s.upgradeTo(ctx, 50); err != nil {
		t.Fatal(err)
	}
	account := &Account{ID: "slack:fixture", Network: "slack", Kind: "chat"}
	if err = s.UpsertAccount(ctx, account); err != nil {
		t.Fatal(err)
	}
	conv, _, err := s.EnsureConversation(ctx, "fixture", account.ID, "dm")
	if err != nil {
		t.Fatal(err)
	}
	legacy := &Item{AccountID: account.ID, ConversationID: conv, Kind: "message", NativeID: "$old",
		FromMe: true, TS: 122, Summary: "Old attempt", SendStatus: "failed", SendError: "Prior error"}
	if _, err = s.InsertItem(ctx, legacy, false); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err = s.Upgrade(ctx); err != nil {
			t.Fatal(err)
		}
	}
	var version int
	if err = db.QueryRowContext(ctx, `SELECT version FROM most_version`).Scan(&version); err != nil || version != CurrentSchemaVersion() {
		t.Fatalf("schema version %d: %v", version, err)
	}
	legacyRead, err := s.GetItem(ctx, legacy.ID)
	if err != nil || legacyRead == nil || legacyRead.Summary != legacy.Summary ||
		legacyRead.SendStatus != legacy.SendStatus || legacyRead.SendError != legacy.SendError || legacyRead.CanRetrySend {
		t.Fatalf("legacy failure changed on migration: %+v, %v", legacyRead, err)
	}
	route := ChatSendRoute{ProfileID: EverythingProfile, NativeID: "fixture", Network: "slack"}
	current := *legacy
	current.ID, current.NativeID, current.Summary = 0, "$new", "Another attempt"
	if _, err = s.InsertItem(WithChatSend(ctx, route), &current, false); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.ClaimChatSendRetry(ctx, legacyRead, "$cannot"); err != nil || ok {
		t.Fatalf("old failed message was made retryable: %v, %v", ok, err)
	}
	if ok, err := s.ClaimChatSendRetry(ctx, &current, "$new-attempt"); err != nil || !ok {
		t.Fatalf("no atomic retry claim: %v, %v", ok, err)
	}
	if ok, err := s.ClaimChatSendRetry(ctx, &current, "$second-attempt"); err != nil || ok {
		t.Fatalf("previous attempt can claim a second retry: %v, %v", ok, err)
	}
	if changes, err := s.RecoverInterruptedChatSends(ctx, time.Now().Add(time.Second)); err != nil ||
		len(changes) != 1 || changes[0].ConversationID != conv || changes[0].NativeID != "$new-attempt" {
		t.Fatalf("interrupted attempt events: %+v, %v", changes, err)
	}
	got, err := s.GetItem(ctx, current.ID)
	if err != nil || got == nil || got.NativeID != "$new-attempt" || got.SendStatus != "uncertain" || got.CanRetrySend {
		t.Fatalf("interrupted outcome is not recoverably conservative: %+v, %v", got, err)
	}
	var integrity string
	if err = db.QueryRowContext(ctx, `PRAGMA integrity_check`).Scan(&integrity); err != nil || !strings.EqualFold(integrity, "ok") {
		t.Fatalf("migration integrity %q: %v", integrity, err)
	}
	if err = s.DeleteItemForMe(ctx, got.NativeID); err != nil {
		t.Fatal(err)
	}
	if r, err := s.ChatSendRoute(ctx, current.ID); err != nil || r != nil {
		t.Fatalf("local retry record outlived discard: %+v, %v", r, err)
	}
}
