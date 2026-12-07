package localmx

import (
	"context"
	"testing"
	"time"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/bridgev2/simplevent"
	"maunium.net/go/mautrix/bridgev2/status"
	"maunium.net/go/mautrix/event"
)

// TestStretchedKeepaliveCatchUp (battery.md "Stretched checks and Telegram"): with the connection
// check stretched past Telegram's idle timeout, the connection drops between checks, reconnects at
// the next one and catches up. The catch-up replays what arrived before the drop and delivers what
// was missed: every message is stored once, the missed one notifies once, and nothing notifies twice.
func TestStretchedKeepaliveCatchUp(t *testing.T) {
	ctx := context.Background()
	fb := startFakeBridge(t)
	key := networkid.PortalKey{ID: "alice", Receiver: fb.login.ID}
	msg := func(msgID, text string, ts time.Time) {
		t.Helper()
		res := fb.br.QueueRemoteEvent(fb.login, &simplevent.Message[string]{
			EventMeta: simplevent.EventMeta{Type: bridgev2.RemoteEventMessage, PortalKey: key, CreatePortal: true,
				Sender: bridgev2.EventSender{Sender: "alice"}, Timestamp: ts},
			ID: networkid.MessageID(msgID), Data: text,
			ConvertMessageFunc: func(_ context.Context, _ *bridgev2.Portal, _ bridgev2.MatrixAPI, data string) (*bridgev2.ConvertedMessage, error) {
				return &bridgev2.ConvertedMessage{Parts: []*bridgev2.ConvertedMessagePart{{
					Type: event.EventMessage, Content: &event.MessageEventContent{MsgType: event.MsgText, Body: data},
				}}}, nil
			},
		})
		if res.Error != nil {
			t.Fatal(res.Error)
		}
	}
	room := RoomIDFor("fake", key)
	native := func(msgID string) string { return string(DeterministicEventID(room, key, networkid.MessageID(msgID), "")) }

	// Before the drop: a live message notifies.
	start := time.Now().Add(-9 * time.Minute)
	msg("before", "are you around?", start)
	if notified, _ := fb.addedItem(t, native("before")); !notified {
		t.Fatal("the live message did not notify")
	}

	// The phone sleeps; Telegram closes the idle socket. At the next check (up to 10 minutes later)
	// the ping goes unanswered and the connection reconnects.
	fb.login.BridgeState.Send(status.BridgeState{StateEvent: status.StateTransientDisconnect, Error: "read length: EOF"})
	fb.login.Client.Connect(ctx)

	// The catch-up overlaps what arrived before the drop and brings two missed messages.
	msg("before", "are you around?", start)
	msg("missed1", "call me when you can", start.Add(3*time.Minute))
	msg("missed2", "it's about Friday", start.Add(7*time.Minute))
	for _, id := range []string{"missed1", "missed2"} {
		if notified, _ := fb.addedItem(t, native(id)); !notified {
			t.Errorf("%s did not notify after the catch-up", id)
		}
	}
	// A second, overlapping catch-up (the next check reconnects again) adds nothing.
	msg("missed2", "it's about Friday", start.Add(7*time.Minute))
	msg("after", "see you", time.Now())
	fb.addedItem(t, native("after"))

	fb.sink.mu.Lock()
	defer fb.sink.mu.Unlock()
	counts := map[string]int{}
	notifies := map[string]int{}
	for i, it := range fb.sink.added {
		counts[it.NativeID]++
		if fb.sink.notified[i] {
			notifies[it.NativeID]++
		}
	}
	for _, id := range []string{"before", "missed1", "missed2", "after"} {
		if counts[native(id)] != 1 || notifies[native(id)] != 1 {
			t.Errorf("%s: added %d times, notified %d times; want once each", id, counts[native(id)], notifies[native(id)])
		}
	}
	convID, _, _ := fb.st.ConversationIDByNativeID(ctx, string(room))
	if conv, _ := fb.st.GetConversation(ctx, convID); conv == nil || conv.UnreadCount != 4 {
		t.Fatalf("unread = %+v, want 4", conv)
	}
}
