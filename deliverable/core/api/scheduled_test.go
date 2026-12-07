package api

import (
	"os"
	"testing"
	"time"

	"most/core/store"
)

func TestScheduledQueue(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TMPDIR", os.Getenv("TMPDIR"))
	t.Setenv("HOME", os.Getenv("HOME"))
	core, err := New(Config{DataDir: dir, LogLevel: "warn", Networks: []string{"whatsapp"}})
	if err != nil {
		t.Fatal(err)
	}
	defer core.Shutdown()
	ctx := core.ctx
	_ = core.Store.UpsertAccount(ctx, &store.Account{ID: "whatsapp:1", Kind: "chat", Network: "whatsapp"})
	// A conversation the core cannot send to, so sends fail without touching a network.
	convID, _, err := core.Store.EnsureConversation(ctx, "not-a-room", "whatsapp:1", "dm")
	if err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(time.Hour).UnixMilli()
	m, err := core.scheduleAdd(convID, "  see you  ", "", "", future)
	if err != nil || m.Text != "see you" || m.Status != "pending" {
		t.Fatalf("add: %+v %v", m, err)
	}
	if _, err = core.scheduleAdd(convID, " ", "", "", future); err == nil {
		t.Error("empty text was scheduled")
	}
	if next := core.nextScheduledDue(); next != future {
		t.Errorf("next due = %d, want %d", next, future)
	}
	if n := core.runScheduled("test"); n != 0 {
		t.Errorf("sent %d before it was due", n)
	}
	if m, err = core.scheduleUpdate(m.ID, "see you soon", future+1000); err != nil || m.Text != "see you soon" {
		t.Fatalf("update: %+v %v", m, err)
	}

	// Due a minute ago: the send fails, so it stays pending to retry, with the error.
	recent, _ := core.scheduleAdd(convID, "retry me", "", "", time.Now().Add(-time.Minute).UnixMilli())
	core.runScheduled("test")
	if got, _ := core.Store.GetScheduled(ctx, recent.ID); got.Status != "pending" || got.Error == "" {
		t.Errorf("recent failure: %+v", got)
	}
	if next := core.nextScheduledDue(); next < time.Now().Add(30*time.Second).UnixMilli() {
		t.Errorf("a retry should wait, next due %d", next)
	}

	// Due two hours ago: it fails for good.
	old, _ := core.scheduleAdd(convID, "too late", "", "", time.Now().Add(-2*time.Hour).UnixMilli())
	core.runScheduled("test")
	if got, _ := core.Store.GetScheduled(ctx, old.ID); got.Status != "failed" {
		t.Errorf("old failure: %+v", got)
	}

	if err = core.scheduleCancel(m.ID); err != nil {
		t.Fatal(err)
	}
	if err = core.scheduleCancel(m.ID); err != store.ErrNotPending {
		t.Errorf("cancel twice: %v", err)
	}
	list, err := core.scheduleList()
	if err != nil || len(list) != 3 || list[0].ID != recent.ID {
		t.Fatalf("list: %v %v", list, err)
	}
}
