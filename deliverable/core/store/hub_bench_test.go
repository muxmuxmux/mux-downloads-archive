package store

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"
)

// BenchmarkListThreads times the hub list on a store the size of a well-used phone: 1,500
// conversations over a few accounts and 15,000 items (views.md "Opening the app").
func BenchmarkListThreads(b *testing.B) {
	ctx := context.Background()
	db, err := sql.Open("sqlite3", "file:"+filepath.Join(b.TempDir(), "most.db")+"?_foreign_keys=on&_txlock=immediate&_busy_timeout=5000&_journal_mode=WAL")
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { db.Close() })
	s := New(db)
	if err = s.Upgrade(ctx); err != nil {
		b.Fatal(err)
	}
	accounts := []string{"whatsapp:1", "telegram:1", "signal:1", "gmail:alice@example.com"}
	for _, a := range accounts {
		network := a[:len(a)-2]
		if a[0] == 'g' {
			network = "gmail"
		}
		if err = s.UpsertAccount(ctx, &Account{ID: a, Kind: "chat", Network: network}); err != nil {
			b.Fatal(err)
		}
	}
	const convs, itemsPer = 1500, 10
	for i := range convs {
		acc := accounts[i%len(accounts)]
		kind := "dm"
		if i%5 == 0 {
			kind = "group"
		}
		native := fmt.Sprintf("!c%d:most.local", i)
		id, _, err := s.EnsureConversation(ctx, native, acc, kind)
		if err != nil {
			b.Fatal(err)
		}
		_ = s.SetConversationTitle(ctx, id, fmt.Sprintf("Chat %d", i))
		for j := range itemsPer {
			if _, err = s.InsertItem(ctx, &Item{AccountID: acc, ConversationID: id, Kind: "message",
				NativeID: fmt.Sprintf("%s/%d", native, j), TS: int64(1_700_000_000_000 + i*1000 + j), Summary: "hello"}, j%3 == 0); err != nil {
				b.Fatal(err)
			}
		}
	}
	b.ResetTimer()
	for b.Loop() {
		threads, err := s.ListThreads(ctx, HubFilter{Limit: 400})
		if err != nil {
			b.Fatal(err)
		}
		if len(threads) != 400 {
			b.Fatalf("%d rows", len(threads))
		}
	}
}

// BenchmarkGetThread times one thread's row on the same store, as each chat open asks for it.
func BenchmarkGetThread(b *testing.B) {
	ctx := context.Background()
	db, err := sql.Open("sqlite3", "file:"+filepath.Join(b.TempDir(), "most.db")+"?_foreign_keys=on&_txlock=immediate&_busy_timeout=5000&_journal_mode=WAL")
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { db.Close() })
	s := New(db)
	if err = s.Upgrade(ctx); err != nil {
		b.Fatal(err)
	}
	if err = s.UpsertAccount(ctx, &Account{ID: "whatsapp:1", Kind: "chat", Network: "whatsapp"}); err != nil {
		b.Fatal(err)
	}
	var last int64
	for i := range 1500 {
		native := fmt.Sprintf("!c%d:most.local", i)
		id, _, err := s.EnsureConversation(ctx, native, "whatsapp:1", "group")
		if err != nil {
			b.Fatal(err)
		}
		for j := range 10 {
			if _, err = s.InsertItem(ctx, &Item{AccountID: "whatsapp:1", ConversationID: id, Kind: "message",
				NativeID: fmt.Sprintf("%s/%d", native, j), TS: int64(1_700_000_000_000 + i*1000 + j), Summary: "hello"}, false); err != nil {
				b.Fatal(err)
			}
		}
		last = id
	}
	tid := ConversationThreadID(last)
	b.Run("one thread", func(b *testing.B) {
		for b.Loop() {
			if t, err := s.GetThread(ctx, tid); err != nil || t == nil {
				b.Fatal(t, err)
			}
		}
	})
	// What GetThread did before: list every thread, then pick one.
	b.Run("whole list", func(b *testing.B) {
		for b.Loop() {
			if _, err := s.ListThreads(ctx, HubFilter{IncludeArchived: true}); err != nil {
				b.Fatal(err)
			}
		}
	})
}
