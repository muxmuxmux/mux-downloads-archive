package api

import (
	"testing"
	"time"
)

// The history pass waits on mobile data, Battery Saver, a low battery off the charger and, on
// Android, while the phone is in use; the Mac waits only for the network and Low Power Mode.
func TestHistoryHold(t *testing.T) {
	low, ok := 15, 80
	cases := []struct {
		android bool
		st      *DeviceState
		sig     policySignals
		want    string
	}{
		{true, nil, policySignals{}, "device"},
		{false, nil, policySignals{}, ""},
		{true, &DeviceState{Network: "wifi"}, policySignals{BatteryPct: &ok}, ""},
		{true, &DeviceState{Network: "wifi", ScreenOn: true}, policySignals{}, "in_use"},
		{true, &DeviceState{Network: "wifi", ScreenOn: true, Charging: true}, policySignals{}, ""},
		{true, &DeviceState{Network: "cellular", Charging: true}, policySignals{Metered: true}, "metered"},
		{true, &DeviceState{Network: "wifi", PowerSave: true, Charging: true}, policySignals{}, "battery_saver"},
		{true, &DeviceState{Network: "wifi"}, policySignals{BatteryPct: &low}, "low_battery"},
		{true, &DeviceState{Network: "wifi", Charging: true}, policySignals{BatteryPct: &low}, ""},
		{true, &DeviceState{Network: "none", Charging: true}, policySignals{}, "offline"},
		{false, &DeviceState{Network: "wifi", ScreenOn: true}, policySignals{}, ""},
		{false, &DeviceState{Network: "wifi", PowerSave: true}, policySignals{}, "battery_saver"},
	}
	for i, tc := range cases {
		if got := historyHold(tc.android, tc.st, tc.sig); got != tc.want {
			t.Errorf("case %d: %q, want %q", i, got, tc.want)
		}
	}
}

// Meta's history runs at night or on the charger only.
func TestHistoryNight(t *testing.T) {
	at := func(h int) time.Time { return time.Date(2026, 12, 3, h, 30, 0, 0, time.Local) }
	if !historyNight(at(23), false) || !historyNight(at(3), false) || historyNight(at(12), false) || !historyNight(at(12), true) {
		t.Fatal("night window")
	}
}
