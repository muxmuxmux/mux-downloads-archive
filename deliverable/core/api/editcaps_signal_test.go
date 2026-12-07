//go:build !no_signal

package api

import (
	"testing"
	"time"

	signal "go.mau.fi/mautrix-signal/pkg/connector"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
)

// TestEditCapabilitiesSignal: Signal edits within 24 hours and 10 times, with no limit in Note to
// Self (chat-networks.md "Message features").
func TestEditCapabilitiesSignal(t *testing.T) {
	cli := &signal.SignalClient{UserLogin: &bridgev2.UserLogin{UserLogin: &database.UserLogin{ID: "me"}}}
	self := testPortal(database.RoomTypeDM, "me", nil)
	self.Receiver = "me"
	checkEditCases(t, []editCase{
		{"Signal group", "signal", cli, testPortal(database.RoomType(""), "group", nil), true, 24 * time.Hour, 10},
		{"Signal Note to Self", "signal", cli, self, true, 0, 10},
	})
}
