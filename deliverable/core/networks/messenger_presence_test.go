//go:build !no_messenger

package networks

import (
	"testing"
	"time"

	meta "go.mau.fi/mautrix-meta/pkg/connector"
)

func TestMessengerPresenceEventIsOnlineOnlyForActiveRows(t *testing.T) {
	now := time.UnixMilli(1_800_000_000_000)
	evt := messengerPresenceEvent(nil, meta.ContactPresenceUpdate{Truncate: true, Contacts: []meta.ContactPresence{
		{ContactID: 1001, Status: messengerPresenceActive},
		{ContactID: 1002, Status: messengerPresenceActive, ExpirationTimestampMs: now.Add(time.Minute).UnixMilli()},
		{ContactID: 1003, Status: 0},
		{ContactID: 1004, Status: 1},
	}}, now)
	if evt.Network != "messenger" || !evt.Reset || len(evt.Contacts) != 4 {
		t.Fatalf("event = %+v", evt)
	}
	want := []ContactPresence{
		{NativeID: "1001", Online: true, Expires: now.Add(messengerPresenceTTL)},
		{NativeID: "1002", Online: true, Expires: time.UnixMilli(now.Add(time.Minute).UnixMilli())},
		{NativeID: "1003"},
		{NativeID: "1004"},
	}
	for i, c := range evt.Contacts {
		if c.NativeID != want[i].NativeID || c.Online != want[i].Online || !c.Expires.Equal(want[i].Expires) {
			t.Fatalf("contact %d = %+v, want %+v", i, c, want[i])
		}
	}
}
