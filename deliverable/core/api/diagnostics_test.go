package api

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"most/core/diagnostics"
)

func TestDiagnosticsRecordSnapshotAndClear(t *testing.T) {
	c, _ := newBareCore(t)
	call(t, c, "diagnostics.record", map[string]any{"kind": "startup", "source": "android", "detail": "core 120 ms, hub 340 ms", "duration_ms": 460})
	call(t, c, "diagnostics.record", map[string]any{"kind": "frames", "source": "chat", "count": 12, "duration_ms": 90})
	raw, _ := json.Marshal(map[string]any{"method": "diagnostics.record", "params": map[string]any{"kind": "slow_call"}})
	if out := string(c.Call(raw)); !json.Valid([]byte(out)) || out[:11] != `{"ok":false` {
		t.Fatalf("a core-only kind was accepted: %s", out)
	}
	var snap struct {
		Summary DiagnosticsSummary  `json:"summary"`
		Issues  []diagnostics.Issue `json:"issues"`
	}
	if err := json.Unmarshal(call(t, c, "diagnostics.snapshot", map[string]any{"limit": 10}), &snap); err != nil {
		t.Fatal(err)
	}
	if len(snap.Issues) != 2 || snap.Issues[0].Kind != "frames" || snap.Issues[1].DurationMS != 460 {
		t.Fatalf("issues = %+v", snap.Issues)
	}
	// Every call is counted, the snapshot's own calls included.
	if snap.Summary.SinceTS == 0 || len(snap.Summary.Methods) == 0 || snap.Summary.IssueCounts["startup"] != 1 {
		t.Fatalf("summary = %+v", snap.Summary)
	}
	if _, err := os.Stat(filepath.Join(c.cfg.DataDir, "logs", "diagnostics.jsonl")); err != nil {
		t.Fatal(err)
	}
	call(t, c, "diagnostics.clear", nil)
	_ = json.Unmarshal(call(t, c, "diagnostics.snapshot", nil), &snap)
	if len(snap.Issues) != 0 {
		t.Fatalf("issues after clear = %+v", snap.Issues)
	}
}

func TestDiagnosticsCountsReconnectsAndBattery(t *testing.T) {
	c, _ := newBareCore(t)
	c.diag.Reconnect("telegram", "io-timeout")
	call(t, c, "device.state", map[string]any{"screen_on": false, "network": "wifi", "battery_pct": 80, "reason": "screen_off"})
	s := c.diagnosticsSummary()
	if s.Reconnects["telegram"] != 1 || s.WakesSinceTS == 0 {
		t.Fatalf("summary = %+v", s)
	}
}
