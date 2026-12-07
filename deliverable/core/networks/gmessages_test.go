//go:build !no_gmessages

package networks

import (
	"testing"

	gmessages "go.mau.fi/mautrix-gmessages/pkg/connector"
)

// TestGMessagesRecommendsGoogleAccount checks the sign-in methods (login-and-health.md "Sign-in
// methods"): Google account pairing, the only method the connector offers, marked recommended; QR
// pairing stays hidden even if a later pin offers it again.
func TestGMessagesRecommendsGoogleAccount(t *testing.T) {
	n, err := Get("gmessages")
	if err != nil {
		t.Fatal(err)
	}
	c, err := n.New(&Settings{})
	if err != nil {
		t.Fatal(err)
	}
	flows := n.Flows(c)
	if len(flows) != 1 || flows[0].ID != gmessages.LoginFlowIDGoogle || flows[0].Name != "Google account" {
		t.Fatalf("flows: %+v", flows)
	}
	if n.Recommended != gmessages.LoginFlowIDGoogle || n.RecommendReason == "" {
		t.Errorf("recommended: %q %q", n.Recommended, n.RecommendReason)
	}
	if n.OffersFlow(gmessages.LoginFlowIDQR) {
		t.Error("QR pairing is not offered")
	}
}
