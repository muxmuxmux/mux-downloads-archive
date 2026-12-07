package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"testing"

	"most/core/store"
)

func TestChatStateReadsRoomState(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite3-fk-wal", filepath.Join(t.TempDir(), "most.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	s := store.New(db)
	if err = s.Upgrade(ctx); err != nil {
		t.Fatal(err)
	}
	if err = s.UpsertAccount(ctx, &store.Account{ID: "signal:alice", Kind: "chat", Network: "signal", State: "connected"}); err != nil {
		t.Fatal(err)
	}
	room := "!group:mux.local"
	convID, _, err := s.EnsureConversation(ctx, room, "signal:alice", "group")
	if err != nil {
		t.Fatal(err)
	}
	conv, _ := s.GetConversation(ctx, convID)

	empty, err := chatStateOf(ctx, s, conv)
	if err != nil || empty.Topic != "" || empty.Disappearing != nil || empty.AdminsOnly || len(empty.Pinned) != 0 {
		t.Fatalf("empty state = %+v, %v", empty, err)
	}

	put := func(typ, content string) {
		t.Helper()
		if err := s.PutState(ctx, &store.StateEvent{RoomID: room, Type: typ, Content: json.RawMessage(content), TS: 1}); err != nil {
			t.Fatal(err)
		}
	}
	put("m.room.topic", `{"topic":"  Weekend climbing plans "}`)
	put("com.beeper.disappearing_timer", `{"type":"after_send","timer":604800000}`)
	put("m.room.power_levels", `{"events_default":50,"users_default":0}`)
	put("m.room.pinned_events", `{"pinned":["$old","$new"]}`)
	if _, err = s.InsertItem(ctx, &store.Item{AccountID: "signal:alice", ConversationID: convID, Kind: "message",
		NativeID: "$new", SenderName: "Bob", TS: 5, Summary: "Meet at 9"}, false); err != nil {
		t.Fatal(err)
	}

	got, err := chatStateOf(ctx, s, conv)
	if err != nil {
		t.Fatal(err)
	}
	if got.Topic != "Weekend climbing plans" {
		t.Errorf("topic = %q", got.Topic)
	}
	if got.Disappearing == nil || got.Disappearing.Type != "after_send" || got.Disappearing.TimerMS != 604800000 {
		t.Errorf("disappearing = %+v", got.Disappearing)
	}
	if !got.AdminsOnly {
		t.Error("admins-only not reported")
	}
	if len(got.Pinned) != 2 || got.Pinned[0].EventID != "$new" || got.Pinned[0].ItemID == 0 || got.Pinned[0].Summary != "Meet at 9" ||
		got.Pinned[1].EventID != "$old" || got.Pinned[1].ItemID != 0 {
		t.Errorf("pinned = %+v", got.Pinned)
	}

	put("com.beeper.disappearing_timer", `{"type":"","timer":0}`)
	put("m.room.power_levels", `{"events_default":0,"users_default":0}`)
	got, _ = chatStateOf(ctx, s, conv)
	if got.Disappearing != nil || got.AdminsOnly {
		t.Errorf("off state = %+v", got)
	}
}
