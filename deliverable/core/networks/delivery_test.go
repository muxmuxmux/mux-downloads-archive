package networks

import "testing"

// TestLocalNetworksDeclareDeliveryAndRead keeps networks.md's local delivery table complete.
func TestLocalNetworksDeclareDeliveryAndRead(t *testing.T) {
	for _, id := range []string{"localsend", "kdeconnect", "bonjour", "bitchat", "quickshare"} {
		row, ok := LocalDelivery[id]
		if !ok {
			t.Errorf("%s has no delivery row", id)
			continue
		}
		if row.Delivered.Reason == "" || row.Seen.Reason == "" {
			t.Errorf("%s: every row needs a reason: %+v", id, row)
		}
	}
	if LocalDelivery["kdeconnect"].Seen.Supported {
		t.Error("KDE Connect has no read acknowledgement")
	}
}
