package store

import (
	"sync"
	"testing"
	"time"
)

func TestNativeSendUpgradeAndInterruptedRetry(t *testing.T) {
	ctx := t.Context()
	db, err := SchemaTemplate(ctx, 52)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := New(db)
	const accountID = "gmail:alice@example.test"
	if err = s.UpsertAccount(ctx, &Account{ID: accountID, Kind: "email", Network: "gmail"}); err != nil {
		t.Fatal(err)
	}
	convID, _, err := s.EnsureConversation(ctx, accountID+"/out/fixture@example.test", accountID, "email_thread")
	if err != nil {
		t.Fatal(err)
	}
	const legacyBody = `{"message_id":"legacy@example.test","text":"fixture"}`
	if _, err = db.ExecContext(ctx, `INSERT INTO most_item (account_id, conversation_id, kind, native_id, ts, summary, payload, from_me, send_status)
		VALUES (?, ?, 'email', ?, 1, 'Fixture', ?, 1, 'failed')`, accountID, convID, accountID+"/msg/legacy@example.test", legacyBody); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err = s.Upgrade(ctx); err != nil {
			t.Fatal(err)
		}
	}
	legacy, err := s.ItemByNativeID(ctx, accountID+"/msg/legacy@example.test")
	if err != nil || legacy == nil || legacy.CanRetrySend || string(legacy.Payload) != legacyBody {
		t.Fatalf("legacy failure changed during migration: %v", err)
	}
	var integrity string
	if err = db.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&integrity); err != nil || integrity != "ok" {
		t.Fatalf("integrity check = %q, %v", integrity, err)
	}

	item := &Item{AccountID: accountID, ConversationID: convID, Kind: "email", NativeID: accountID + "/msg/fixture@example.test",
		FromMe: true, TS: time.Now().Add(-time.Hour).UnixMilli(), SendStatus: "failed",
		Payload: []byte(`{"message_id":"fixture@example.test"}`)}
	type send struct{ Raw []byte }
	fixture := send{Raw: []byte("fixture")}
	profileCtx := WithNativeSendProfile(ctx, EverythingProfile)
	sendCtx, err := WithNativeSendSnapshot(profileCtx, fixture)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := s.InsertHistoricalItem(sendCtx, item); err != nil || !ok {
		t.Fatalf("insert with snapshot: %v, %v", ok, err)
	}
	if _, err = db.ExecContext(ctx, upgrades[52]); err != nil {
		t.Fatalf("repeat v53 migration SQL: %v", err)
	}
	var wait sync.WaitGroup
	claimed := make(chan bool, 8)
	for range cap(claimed) {
		wait.Go(func() {
			ok, err := s.ClaimNativeSendRetry(ctx, item, EverythingProfile)
			if err != nil {
				t.Error(err)
			}
			claimed <- ok
		})
	}
	wait.Wait()
	close(claimed)
	count := 0
	for ok := range claimed {
		if ok {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("got %d concurrent retry claims, want one", count)
	}
	if _, err := s.SetItemSendStatus(ctx, item.NativeID, "failed", "Definitive rejection"); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.ClaimNativeSendRetry(ctx, item, EverythingProfile); err != nil || ok {
		t.Fatalf("a stale request reclaimed a later failure: %v, %v", ok, err)
	}
	fresh, err := s.GetItem(ctx, item.ID)
	if err != nil || !fresh.CanRetrySend || fresh.NativeSendAttempt != item.NativeSendAttempt+1 {
		t.Fatalf("later failure did not get a distinct revision: %v", err)
	}
	if ok, err := s.ClaimNativeSendRetry(ctx, fresh, EverythingProfile); err != nil || !ok {
		t.Fatalf("claim after a later definite failure: %v, %v", ok, err)
	}
	restarted := New(db)
	if changes, err := restarted.RecoverInterruptedEmailSends(ctx, time.Now().UnixMilli()); err != nil || len(changes) != 1 {
		t.Fatalf("recover interrupted retry: %v, %v", changes, err)
	}
	got, err := restarted.GetItem(ctx, item.ID)
	if err != nil || got.SendStatus != "uncertain" || got.CanRetrySend {
		t.Fatalf("interrupted retry state: %v", err)
	}
	var snapshot send
	if err = restarted.NativeSendSnapshot(ctx, got.ID, EverythingProfile, &snapshot); err != nil || string(snapshot.Raw) != string(fixture.Raw) {
		t.Fatalf("snapshot did not survive retry and recovery: %v", err)
	}
	if ok, err := restarted.ClaimNativeSendRetry(ctx, got, EverythingProfile); err != nil || ok {
		t.Fatalf("claimed an uncertain attempt: %v, %v", ok, err)
	}
}
