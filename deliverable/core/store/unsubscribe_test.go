package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

// TestUnsubscribedPersists (data-model.md "Unsubscribed senders"): the state survives reopening the
// database, a new unsubscribe keeps the mute, and mute can be turned off.
func TestUnsubscribedPersists(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "most.db")
	open := func() (*Store, *sql.DB) {
		t.Helper()
		db, err := sql.Open("sqlite3", "file:"+path+"?_foreign_keys=on&_txlock=immediate&_busy_timeout=5000")
		if err != nil {
			t.Fatal(err)
		}
		s := New(db)
		if err = s.Upgrade(ctx); err != nil {
			t.Fatal(err)
		}
		return s, db
	}
	s, db := open()
	if err := s.SetUnsubscribed(ctx, "News@Example.com", "gmail:me@example.com", "one_click", 1000, true); err != nil {
		t.Fatal(err)
	}
	db.Close()

	s, db = open()
	defer db.Close()
	u, err := s.UnsubscribedSender(ctx, "news@example.com")
	if err != nil || u == nil || u.Method != "one_click" || u.TS != 1000 || !u.Muted || u.AccountID != "gmail:me@example.com" {
		t.Fatalf("after reopening: %+v %v", u, err)
	}
	if err = s.SetUnsubscribed(ctx, "news@example.com", "gmail:me@example.com", "mailto", 2000, false); err != nil {
		t.Fatal(err)
	}
	if u, _ = s.UnsubscribedSender(ctx, "news@example.com"); u.Method != "mailto" || u.TS != 2000 || !u.Muted {
		t.Fatalf("unsubscribing again: %+v", u)
	}
	if ok, err := s.SetUnsubscribedMuted(ctx, "news@example.com", false); !ok || err != nil {
		t.Fatalf("unmute: %v %v", ok, err)
	}
	if u, _ = s.UnsubscribedSender(ctx, "news@example.com"); u.Muted {
		t.Fatal("still muted")
	}
	if ok, _ := s.SetUnsubscribedMuted(ctx, "other@example.com", true); ok {
		t.Fatal("muted a sender never unsubscribed from")
	}
	if u, _ = s.UnsubscribedSender(ctx, "other@example.com"); u != nil {
		t.Fatalf("unknown sender: %+v", u)
	}
}
