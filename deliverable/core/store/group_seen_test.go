package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

func TestGroupReadPositionsSchemaUpgradePreservesAggregateStatus(t *testing.T) {
	ctx := context.Background()
	dsn := "file:" + filepath.Join(t.TempDir(), "prior.db") + "?_foreign_keys=on"
	db, err := sql.Open("sqlite3", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	s := New(db)
	if err := s.upgradeTo(ctx, 47); err != nil {
		t.Fatal(err)
	}
	const account = "matrix:prior"
	if err := s.UpsertAccount(ctx, &Account{ID: account, Kind: "chat", Network: "matrix"}); err != nil {
		t.Fatal(err)
	}
	room, _, err := s.EnsureConversation(ctx, "!prior:example.org", account, "group")
	if err != nil {
		t.Fatal(err)
	}
	item := &Item{ConversationID: room, AccountID: account, NativeID: "$prior", Kind: "message", TS: 50, FromMe: true, SendStatus: "read"}
	if _, err := s.InsertItem(ctx, item, false); err != nil {
		t.Fatal(err)
	}
	for pass := range 2 {
		if pass == 1 {
			// Reapply v48 when the migration marker is older than the physical schema.
			if _, err := db.ExecContext(ctx, "UPDATE most_version SET version = 47"); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.Upgrade(ctx); err != nil {
			t.Fatal(err)
		}
	}
	restored, err := s.ItemByNativeID(ctx, item.NativeID)
	if err != nil || restored == nil || restored.SendStatus != "read" {
		t.Fatalf("legacy aggregate status changed: %+v, %v", restored, err)
	}
	positions, err := s.GroupReadPositions(ctx, []int64{room}, "@owner:most.local")
	if err != nil || len(positions) != 0 {
		t.Fatalf("migration guessed a reader from older aggregate status: %+v, %v", positions, err)
	}
	var result string
	if err := db.QueryRow("PRAGMA integrity_check").Scan(&result); err != nil || result != "ok" {
		t.Fatalf("backup migration integrity: %q, %v", result, err)
	}
}
