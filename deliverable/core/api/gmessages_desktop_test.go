package api

import (
	"slices"
	"testing"
)

func TestMacGoogleMessagesIsExcludedBeforePairing(t *testing.T) {
	c, _ := newBareCore(t)
	c.cfg.MacHost = true
	if slices.Contains(macBridgeNetworks(), "gmessages") {
		t.Fatal("Mac discovery would start Google Messages")
	}
	for _, net := range c.networkList() {
		if net.ID == "gmessages" {
			t.Fatal("Mac exposed a Google Messages sign-in")
		}
	}
	for _, flow := range []string{"", "google", "qr"} {
		resp, err := c.loginStart("gmessages", flow)
		if resp != nil || err == nil || err.Error() != "this sign-in method is unavailable on Mac" {
			t.Fatalf("unexpected response for flow %q: %+v, %v", flow, resp, err)
		}
	}
}
