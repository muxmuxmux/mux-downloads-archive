package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/mattn/go-sqlite3"
)

func TestSendStatusRetriesOnlySQLiteWrite(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	db, err := sql.Open("sqlite3", "file:"+filepath.Join(t.TempDir(), "most.db")+"?_foreign_keys=on&_busy_timeout=0&_journal_mode=WAL&_txlock=immediate")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(2)
	s := New(db)
	if err = s.Upgrade(ctx); err != nil {
		t.Fatal(err)
	}
	conv, _, err := s.EnsureConversation(ctx, "!self:most.local", "whatsapp:fixture", "dm")
	if err != nil {
		t.Fatal(err)
	}
	it := &Item{NativeID: "$self-message", AccountID: "whatsapp:fixture", ConversationID: conv, Kind: "message", FromMe: true, SendStatus: "pending"}
	if _, err = s.InsertItem(ctx, it, false); err != nil {
		t.Fatal(err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err = s.writeSendStatus(ctx, it.NativeID, "sent", "", false, nil); err == nil {
		t.Fatal("fixture did not hold the SQLite writer lock")
	} else {
		var busy sqlite3.Error
		if !errors.As(err, &busy) || (busy.Code != sqlite3.ErrBusy && busy.Code != sqlite3.ErrLocked) {
			t.Fatalf("unexpected lock error: %v", err)
		}
	}
	result := make(chan error, 1)
	go func() {
		_, err := s.SetItemSendStatus(ctx, it.NativeID, "sent", "")
		result <- err
	}()
	select {
	case err := <-result:
		t.Fatalf("status update did not wait for the lock: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err = <-result; err != nil {
		t.Fatal(err)
	}
	got, err := s.ItemByNativeID(ctx, it.NativeID)
	if err != nil || got == nil || got.SendStatus != "sent" {
		t.Fatalf("missing confirmed status: %+v, %v", got, err)
	}
	if id, err := s.writeSendStatus(ctx, it.NativeID, "failed", "older report", true, nil); err != nil || id != 0 {
		t.Fatalf("delayed failure replaced a newer acknowledgement: %d, %v", id, err)
	}
}
