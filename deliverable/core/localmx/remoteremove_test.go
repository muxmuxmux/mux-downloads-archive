package localmx

import (
	"context"
	"testing"
	"time"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/bridgev2/simplevent"
)

// TestRemoteMessageRemove: a message the network deleted is shown deleted. bridgev2 sends the
// redaction with the redacted part as its meta, so the redaction must not take the message's ID.
func TestRemoteMessageRemove(t *testing.T) {
	ctx := context.Background()
	fb := startFakeBridge(t)
	room := fb.dm(t, "msg1", "soon gone")
	key := networkid.PortalKey{ID: "alice", Receiver: fb.login.ID}
	res := fb.br.QueueRemoteEvent(fb.login, &simplevent.MessageRemove{
		EventMeta: simplevent.EventMeta{
			Type: bridgev2.RemoteEventMessageRemove, PortalKey: key,
			Sender: bridgev2.EventSender{Sender: "alice"}, Timestamp: time.Now(),
		},
		TargetMessage: "msg1",
	})
	if res.Error != nil {
		t.Fatal(res.Error)
	}
	convID, _, _ := fb.st.ConversationIDByNativeID(ctx, string(room))
	msgEvt := string(DeterministicEventID(room, key, "msg1", ""))
	waitFor(t, "the message shown deleted", func() bool {
		items, _ := fb.st.ListItems(ctx, convID, 0, 10)
		for _, it := range items {
			if it.NativeID == msgEvt {
				return it.Redacted
			}
		}
		return false
	})
}

func TestWhatsAppRetainsRevokeAndDropsDeleteOnlyForMe(t *testing.T) {
	ctx := context.Background()
	fb := startFakeBridge(t)
	fb.mx.Network = "whatsapp"
	room := fb.dm(t, "revoke", "fictional revoke")
	fb.dm(t, "local", "fictional local removal")
	convID, _, err := fb.st.ConversationIDByNativeID(ctx, string(room))
	if err != nil || convID == 0 {
		t.Fatalf("conversation = %d, %v", convID, err)
	}
	key := networkid.PortalKey{ID: "alice", Receiver: fb.login.ID}
	for _, tc := range []struct {
		messageID networkid.MessageID
		local     bool
	}{
		{messageID: "revoke"},
		{messageID: "local", local: true},
	} {
		var sender bridgev2.EventSender
		if !tc.local {
			sender.Sender = "alice"
		}
		res := fb.br.QueueRemoteEvent(fb.login, &simplevent.MessageRemove{
			EventMeta: simplevent.EventMeta{
				Type: bridgev2.RemoteEventMessageRemove, PortalKey: key, Sender: sender, Timestamp: time.Now(),
			},
			TargetMessage: tc.messageID, OnlyForMe: tc.local,
		})
		if res.Error != nil {
			t.Fatal(res.Error)
		}
		nativeID := string(DeterministicEventID(room, key, tc.messageID, ""))
		waitFor(t, "the redaction saved", func() bool {
			item, _ := fb.st.ItemByNativeID(ctx, nativeID)
			return item != nil && item.Summary == ""
		})
		item, err := fb.st.ItemByNativeID(ctx, nativeID)
		if err != nil || item == nil {
			t.Fatalf("item = %v, %v", item, err)
		}
		kept, err := fb.st.RevealDeletedContent(ctx, convID, item.ID)
		if err != nil || (kept != nil) == tc.local || kept != nil && kept.Body != "fictional revoke" {
			t.Fatalf("retained after %s = %+v, %v", tc.messageID, kept, err)
		}
	}
}
