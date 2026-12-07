//go:build goolm

package matrix

import (
	"testing"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/event"
)

func TestGroupSeenUsesOnlyPublicRoomReadsFromOtherPeople(t *testing.T) {
	peer := bridgev2.EventSender{Sender: GhostID(alice)}
	self := bridgev2.EventSender{Sender: GhostID(me), IsFromMe: true}
	tests := []struct {
		sender bridgev2.EventSender
		kind   event.ReceiptType
		thread event.ThreadID
		want   bool
	}{
		{peer, event.ReceiptTypeRead, "", true},
		{peer, event.ReceiptTypeRead, event.ReadReceiptThreadMain, true},
		{peer, event.ReceiptTypeRead, "$thread", false},
		{peer, event.ReceiptTypeReadPrivate, "", false},
		{self, event.ReceiptTypeRead, "", false},
		{bridgev2.EventSender{}, event.ReceiptTypeRead, "", false},
	}
	for _, tt := range tests {
		if got := publicPeerRoomRead(tt.sender, tt.kind, event.ReadReceipt{ThreadID: tt.thread}); got != tt.want {
			t.Fatalf("sender=%+v kind=%v thread=%q: got %v, want %v", tt.sender, tt.kind, tt.thread, got, tt.want)
		}
	}
}
