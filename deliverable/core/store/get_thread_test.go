package store

import (
	"context"
	"fmt"
	"reflect"
	"testing"
)

// GetThread lists only the asked thread's conversations; its answer is the same row the whole
// list has, for person threads over several chats, merged groups, plain and archived chats.
func TestGetThreadMatchesTheWholeList(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	for _, a := range []string{"whatsapp:1", "telegram:1"} {
		if err := s.UpsertAccount(ctx, &Account{ID: a, Kind: "chat", Network: a[:len(a)-2]}); err != nil {
			t.Fatal(err)
		}
	}
	conv := func(native, account, kind string, ts int64) int64 {
		t.Helper()
		id, _, err := s.EnsureConversation(ctx, native, account, kind)
		if err != nil {
			t.Fatal(err)
		}
		_ = s.SetConversationTitle(ctx, id, native)
		if _, err = s.InsertItem(ctx, &Item{AccountID: account, ConversationID: id, Kind: "message",
			NativeID: native + "/1", TS: ts, Summary: "hello"}, true); err != nil {
			t.Fatal(err)
		}
		return id
	}
	if _, err := s.DB.Exec(`INSERT INTO most_person (id, display_name) VALUES (7, 'Alice')`); err != nil {
		t.Fatal(err)
	}
	dmA := conv("!dm-a:most.local", "whatsapp:1", "dm", 1_000)
	dmB := conv("!dm-b:most.local", "telegram:1", "dm", 2_000)
	for _, id := range []int64{dmA, dmB} {
		if _, err := s.DB.Exec(`UPDATE most_conversation SET thread_kind = 'person', thread_person_id = 7 WHERE id = ?`, id); err != nil {
			t.Fatal(err)
		}
	}
	g1 := conv("!g1:most.local", "whatsapp:1", "group", 3_000)
	g2 := conv("!g2:most.local", "telegram:1", "group", 4_000)
	if _, err := s.DB.Exec(`UPDATE most_conversation SET thread_group_id = ? WHERE id = ?`, g1, g2); err != nil {
		t.Fatal(err)
	}
	plain := conv("!plain:most.local", "whatsapp:1", "group", 5_000)
	archived := conv("!old:most.local", "telegram:1", "group", 6_000)
	if err := s.ArchiveThreadAt(ctx, ConversationThreadID(archived), 7_000); err != nil {
		t.Fatal(err)
	}
	all, err := s.ListThreads(ctx, HubFilter{IncludeArchived: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 4 {
		t.Fatalf("%d threads in the fixture", len(all))
	}
	for _, want := range all {
		got, err := s.GetThread(ctx, want.ID)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("GetThread(%s) = %+v\nwant %+v", want.ID, got, want)
		}
	}
	for _, id := range []string{fmt.Sprintf("c:%d", g2), fmt.Sprintf("c:%d", dmA), "p:99", "c:99999"} {
		if got, err := s.GetThread(ctx, id); err != nil || got != nil {
			t.Errorf("GetThread(%s) = %+v, %v; want none", id, got, err)
		}
	}
	_ = plain
}
