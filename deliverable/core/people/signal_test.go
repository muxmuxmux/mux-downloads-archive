package people

import (
	"fmt"
	"testing"
)

// TestSignalKeys checks Signal identities (chat-networks.md "Signal"): the native ID is the ACI (or
// a "pni_" PNI) and carries no key, and the E.164 phone the connector reports as a tel: identifier
// becomes the phone key that auto-merges with WhatsApp and SMS.
func TestSignalKeys(t *testing.T) {
	SetDefaultRegion("CA")
	for _, id := range []string{"8f2d4b0e-2c1a-4f6e-9d3b-0a1b2c3d4e5f", "pni_0f1e2d3c-4b5a-4968-8776-655443322110"} {
		if k := KeysFromNativeID("signal", id); len(k) != 0 {
			t.Errorf("Signal native ID %q yielded keys %v", id, k)
		}
	}
	k := KeysFromIdentifiers([]string{"tel:+421900123456", "signal:nadja.01"})
	want := [][2]string{{"phone", "+421900123456"}}
	if fmt.Sprint(k) != fmt.Sprint(want) {
		t.Errorf("identifiers: %v, want %v", k, want)
	}

	f := newFixture(t)
	sig := f.ident("signal", "8f2d4b0e-2c1a-4f6e-9d3b-0a1b2c3d4e5f", "Nadja", "phone:+421900123456")
	wa := f.ident("whatsapp", "421900123456", "Nadja F", "phone:+421900123456")
	f.recompute()
	if f.personOf(sig) != f.personOf(wa) {
		t.Fatalf("Signal and WhatsApp identities with one phone did not merge: %v", f.groups())
	}
}
