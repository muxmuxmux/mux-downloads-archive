package api

import (
	"errors"
	"reflect"
	"sync"
	"testing"

	"maunium.net/go/mautrix/bridgev2/status"

	"most/core/store"
)

func TestFailedReadReceiptIsSentAfterReconnect(t *testing.T) {
	c, _ := newBareCore(t)
	const account = "telegram:fixture"
	convID := incognitoFixture(t, c, account, "!owed:most.local")
	var mu sync.Mutex
	var sent []string
	var failure error
	c.explicitReceipt = func(cv *store.Conversation, event string) error {
		mu.Lock()
		defer mu.Unlock()
		if cv.AccountID != account || cv.ID != convID {
			t.Error("receipt crossed a route")
		}
		if failure != nil {
			return failure
		}
		sent = append(sent, event)
		return nil
	}
	sentNow := func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), sent...)
	}
	conv, err := c.Store.GetConversation(c.ctx, convID)
	if err != nil {
		t.Fatal(err)
	}
	owed := func() string {
		t.Helper()
		p, err := c.Store.OwedReceipt(c.ctx, conv)
		if err != nil {
			t.Fatal(err)
		}
		return p.NativeID
	}
	connected := func() {
		t.Helper()
		(*sink)(c).BridgeState(c.ctx, "telegram", &status.BridgeState{StateEvent: status.StateConnected, RemoteID: "fixture"})
		c.receiptWork.Wait()
	}

	// The account is reconnecting: the local read succeeds but its receipt cannot be sent.
	failure = errors.New("fixture: not connected")
	receiptFixtureItem(t, c, convID, account, "incoming-1", 10, "")
	if err := c.markRead(convID, false); err != nil {
		t.Fatal(err)
	}
	first, _ := c.Store.OwedReceipt(c.ctx, conv)
	receiptFixtureItem(t, c, convID, account, "incoming-2", 20, "")
	if err := c.markRead(convID, false); err != nil {
		t.Fatal(err)
	}
	cv, _ := c.Store.GetConversation(c.ctx, convID)
	if cv.UnreadCount != 0 || owed() != "incoming-2" {
		t.Fatalf("unread %d, owed %q; want only the latest position owed", cv.UnreadCount, owed())
	}
	// Recording an older position again is idempotent and cannot lower the owed receipt.
	if err := c.Store.RecordOwedReceipt(c.ctx, conv, first); err != nil || owed() != "incoming-2" {
		t.Fatalf("an older position replaced the owed receipt: %q, %v", owed(), err)
	}

	failure = nil
	connected()
	if got := sentNow(); !reflect.DeepEqual(got, []string{"incoming-2"}) || owed() != "" {
		t.Fatalf("after reconnect sent %v, owed %q", got, owed())
	}
	connected()
	if got := sentNow(); len(got) != 1 {
		t.Fatalf("an owed receipt was sent twice: %v", got)
	}

	// The next read of the chat also sends an owed receipt.
	failure = errors.New("fixture: not connected")
	receiptFixtureItem(t, c, convID, account, "incoming-3", 30, "")
	if err := c.markRead(convID, false); err != nil || owed() != "incoming-3" {
		t.Fatalf("owed %q, %v", owed(), err)
	}
	failure = nil
	if err := c.markRead(convID, true); err != nil {
		t.Fatal(err)
	}
	if got := sentNow(); !reflect.DeepEqual(got, []string{"incoming-2", "incoming-3"}) || owed() != "" {
		t.Fatalf("the next read did not send the owed receipt: %v, owed %q", got, owed())
	}
}

func TestIncognitoBlocksOwedReadReceipt(t *testing.T) {
	c, _ := newBareCore(t)
	const account = "telegram:fixture"
	convID := incognitoFixture(t, c, account, "!owed-incognito:most.local")
	var sent []string
	var failure error
	c.explicitReceipt = func(_ *store.Conversation, event string) error {
		if failure != nil {
			return failure
		}
		sent = append(sent, event)
		return nil
	}
	conv, _ := c.Store.GetConversation(c.ctx, convID)
	failure = errors.New("fixture: not connected")
	receiptFixtureItem(t, c, convID, account, "incoming-1", 10, "")
	if err := c.markRead(convID, false); err != nil {
		t.Fatal(err)
	}
	if p, _ := c.Store.OwedReceipt(c.ctx, conv); p.NativeID != "incoming-1" {
		t.Fatalf("owed %q", p.NativeID)
	}
	failure = nil
	if err := c.setIncognito(true); err != nil {
		t.Fatal(err)
	}
	(*sink)(c).BridgeState(c.ctx, "telegram", &status.BridgeState{StateEvent: status.StateConnected, RemoteID: "fixture"})
	c.receiptWork.Wait()
	if len(sent) != 0 {
		t.Fatalf("Incognito sent an owed receipt: %v", sent)
	}
	if p, _ := c.Store.OwedReceipt(c.ctx, conv); p.ID != 0 {
		t.Fatal("a receipt Incognito withheld stayed owed")
	}
	if err := c.setIncognito(false); err != nil {
		t.Fatal(err)
	}
	(*sink)(c).BridgeState(c.ctx, "telegram", &status.BridgeState{StateEvent: status.StateConnected, RemoteID: "fixture"})
	c.receiptWork.Wait()
	if len(sent) != 0 {
		t.Fatalf("a dropped receipt was sent after Incognito ended: %v", sent)
	}
}
