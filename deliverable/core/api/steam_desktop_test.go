package api

import (
	"slices"
	"testing"
)

func TestMacSteamKeepsAndroidSignInOutOfDiscovery(t *testing.T) {
	c, _ := newBareCore(t)
	c.cfg.SteamAndroid = true
	c.cfg.SecretsKey = "fixture"

	hasSteam := func() bool {
		return slices.ContainsFunc(c.networkList(), func(n *NetworkInfo) bool { return n.ID == steamNetwork })
	}
	if !hasSteam() {
		t.Fatal("Android discovery lost Steam")
	}

	c.cfg.MacHost = true
	if hasSteam() || slices.Contains(macBridgeNetworks(), steamNetwork) {
		t.Fatal("Mac discovery exposed Android Steam setup")
	}
	for _, flow := range []string{"", "qr"} {
		resp, err := c.loginStart(steamNetwork, flow)
		if resp != nil || err == nil || err.Error() != "this sign-in method is unavailable on Mac" {
			t.Fatalf("unexpected Mac Steam result for %q: %+v, %v", flow, resp, err)
		}
	}
}
