//go:build !no_signal

package api

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

// TestSignalStartsAndStops starts and stops the core with only Signal, not logged in, and checks
// that it runs and offers only the linked-device QR login (chat-networks.md "Signal"). Nothing
// connects to Signal: no login exists and no login is started.
func TestSignalStartsAndStops(t *testing.T) {
	t.Setenv("TMPDIR", os.Getenv("TMPDIR"))
	t.Setenv("HOME", os.Getenv("HOME"))
	core, err := New(Config{DataDir: t.TempDir(), LogLevel: "warn", Networks: []string{"signal"}})
	if err != nil {
		t.Fatal(err)
	}
	ready := make(chan struct{}, 1)
	core.SetEventHandler(func(data []byte) {
		if strings.Contains(string(data), `"core.ready"`) {
			select {
			case ready <- struct{}{}:
			default:
			}
		}
	})
	select {
	case <-ready:
	case <-time.After(60 * time.Second):
		t.Fatal("core did not become ready")
	}
	defer core.Shutdown()

	var resp Response
	if err := json.Unmarshal(core.Call([]byte(`{"method":"networks.list"}`)), &resp); err != nil || !resp.OK {
		t.Fatalf("networks.list: %v %s", err, resp.Error)
	}
	raw, _ := json.Marshal(resp.Result)
	var nets []NetworkInfo
	_ = json.Unmarshal(raw, &nets)
	var sig *NetworkInfo
	for i := range nets {
		if nets[i].ID == "signal" {
			sig = &nets[i]
		}
	}
	if sig == nil || !sig.Running || sig.DisplayName != "Signal" || sig.NeedsConfig != "" || sig.StartError != "" {
		t.Fatalf("signal not running: %+v", sig)
	}
	if len(sig.Flows) != 1 || sig.Flows[0].ID != "qr" || !sig.Flows[0].Recommended || sig.Flows[0].Reason == "" {
		t.Fatalf("signal should offer only the recommended linked-device QR login: %+v", sig.Flows)
	}
	for _, flow := range []string{"register", "bogus"} {
		_ = json.Unmarshal(core.Call([]byte(`{"method":"login.start","params":{"network":"signal","flow_id":"`+flow+`"}}`)), &resp)
		if resp.OK {
			t.Errorf("flow %q started", flow)
		}
	}
}
