//go:build !no_googlechat

package networks

import "testing"

// TestGoogleChatInvitesAreRequests checks requests.md "Google Chat": space invitations become
// requests, and the bridge passes the user's leave on, so Decline reaches the connector.
func TestGoogleChatInvitesAreRequests(t *testing.T) {
	n, err := Get("googlechat")
	if err != nil {
		t.Fatal(err)
	}
	if !n.InvitesAsRequests {
		t.Error("Google Chat space invitations are requests")
	}
	cfg := BridgeConfig("!googlechat")
	n.AdjustBridge(cfg)
	if !cfg.BridgeMatrixLeave {
		t.Error("Decline is the user's leave; the bridge must pass it to the connector")
	}
	if !n.Caps.Requests.Supported {
		t.Error("the capabilities table must say Google Chat has requests")
	}
	if BridgeConfig("!whatsapp").BridgeMatrixLeave {
		t.Error("other networks keep leaves to themselves")
	}
}
