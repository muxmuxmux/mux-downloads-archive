package store

import (
	"context"
	"testing"
)

func TestAccountHistoryChatsRequireExactAccountAndAnchor(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	add := func(account, name, kind string, anchor bool) int64 {
		t.Helper()
		if err := s.UpsertAccount(ctx, &Account{ID: account, Network: "matrix", Kind: "chat"}); err != nil {
			t.Fatal(err)
		}
		id, _, err := s.EnsureConversation(ctx, name, account, kind)
		if err != nil {
			t.Fatal(err)
		}
		if anchor {
			if _, err := s.InsertItem(ctx, &Item{AccountID: account, ConversationID: id, NativeID: name, Kind: "message", TS: 100}, false); err != nil {
				t.Fatal(err)
			}
		}
		return id
	}
	a := "matrix:fixture"
	eligible := add(a, "!room:fixture", "dm", true)
	add(a, "!blank:fixture", "dm", false)
	other := add("matrix:other", "!other:fixture", "dm", true)
	chats, err := s.AccountHistoryConversations(ctx, a, 0)
	if err != nil || len(chats) != 1 || chats[0].ID != eligible {
		t.Fatalf("history chats: %v, %v", chats, err)
	}
	if _, err := s.AccountHistoryConversation(ctx, a, other); err == nil {
		t.Fatal("another account's source must not be eligible")
	}
	if _, err := s.AccountHistoryConversation(ctx, a, eligible); err != nil {
		t.Fatal(err)
	}
	if chats, err := s.AccountHistoryConversations(ctx, a, eligible); err != nil || len(chats) != 0 {
		t.Fatalf("history paging: %v, %v", chats, err)
	}
}
