package portablebackup

import (
	"encoding/json"
	"testing"
)

func TestProjectSettingsKeepsLegacyReceiptModes(t *testing.T) {
	for _, mode := range []string{"", "normal", "never", "manual"} {
		raw, _ := json.Marshal(map[string]any{"incognito": true, "receipt_mode": mode, "device_name": "old-device"})
		got, err := projectSettings(raw)
		if err != nil {
			t.Fatalf("legacy receipt_mode %q was rejected: %v", mode, err)
		}
		var out map[string]any
		if err := json.Unmarshal(got, &out); err != nil {
			t.Fatal(err)
		}
		if out["incognito"] != true || out["device_name"] != nil {
			t.Fatalf("receipt_mode %q projected %s", mode, got)
		}
	}
	if _, err := projectSettings([]byte(`{"receipt_mode":"sometimes"}`)); err == nil {
		t.Fatal("an unknown receipt_mode was accepted")
	}
}
