package store

import (
	"context"
	"testing"
)

func TestPersonReplyHistoryUsesMergedProfileScope(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	const personID = int64(7)
	if _, err := s.DB.ExecContext(ctx, "INSERT INTO most_person (id, display_name) VALUES (7, 'Fixture')"); err != nil {
		t.Fatal(err)
	}
	addRoom := func(network, kind string, ts int64, fromMe bool, status string) {
		t.Helper()
		account := network + ":fixture"
		if err := s.UpsertAccount(ctx, &Account{ID: account, Network: network, Kind: "chat"}); err != nil {
			t.Fatal(err)
		}
		room, _, err := s.EnsureConversation(ctx, "!"+network+":most.local", account, kind)
		if err != nil {
			t.Fatal(err)
		}
		if err = s.BindPersonMultiSendConversation(ctx, room, personID, account, kind); err != nil {
			t.Fatal(err)
		}
		if _, err = s.InsertItem(ctx, &Item{
			AccountID: account, ConversationID: room, NativeID: network, Kind: "message",
			FromMe: fromMe, TS: ts, Summary: "Synthetic reply", SendStatus: status,
		}, false); err != nil {
			t.Fatal(err)
		}
	}
	addRoom("telegram", "dm", 100, true, "sent")
	addRoom("whatsapp", "dm", 200, false, "")
	addRoom("signal", "dm", 300, true, "queued")
	addRoom("gmail", "email_thread", 400, false, "")
	work, err := s.CreateProfile(ctx, "Work", "briefcase", "blue")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.SetAccountMember(ctx, work.ID, "signal:fixture", true); err != nil {
		t.Fatal(err)
	}
	all, err := s.PersonReplyHistory(ctx, personID, EverythingProfile, 0, 1000)
	if err != nil || len(all) != 3 || all[0].NativeID != "signal" || all[0].Settled || !all[2].Settled {
		t.Fatalf("all history: %+v, %v", all, err)
	}
	global, err := s.PersonReplyHistory(ctx, personID, GlobalProfile, 0, 1000)
	if err != nil || len(global) != 2 || global[0].NativeID != "whatsapp" || global[0].FromMe {
		t.Fatalf("global history: %+v, %v", global, err)
	}
	scoped, err := s.PersonReplyHistory(ctx, personID, work.ID, 0, 1000)
	if err != nil || len(scoped) != 1 || scoped[0].NativeID != "signal" {
		t.Fatalf("work history: %+v, %v", scoped, err)
	}
}
