//go:build !no_whatsapp

package networks

import (
	"testing"
	"time"

	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

func TestWhatsAppPresenceIsOnlineOnlyWhenAvailable(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	from := types.NewJID("16135550101", types.DefaultUserServer)
	evt, ok := whatsAppPresence(&events.Presence{From: from}, now)
	if !ok || evt.Network != "whatsapp" || len(evt.Contacts) != 1 {
		t.Fatalf("event = %+v", evt)
	}
	if c := evt.Contacts[0]; c.NativeID != "16135550101" || !c.Online || !c.Expires.Equal(now.Add(whatsAppPresenceTTL)) {
		t.Fatalf("available = %+v", c)
	}
	evt, _ = whatsAppPresence(&events.Presence{From: from, Unavailable: true, LastSeen: now.Add(-time.Minute)}, now)
	if c := evt.Contacts[0]; c.Online {
		t.Fatalf("unavailable with last seen counted as online: %+v", c)
	}
	if _, ok := whatsAppPresence(&events.Presence{From: types.NewJID("123", types.GroupServer)}, now); ok {
		t.Fatal("a group JID produced presence")
	}
}
