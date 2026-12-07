package api

import (
	"encoding/json"
	"sync/atomic"
	"testing"

	"most/core/store"
)

func TestSettingsExchangeThroughCore(t *testing.T) {
	source, _ := newBareCore(t)
	target, _ := newBareCore(t)
	const key = "appearance.network_icons"
	call(t, source, "prefs.set", map[string]any{"key": key, "value": "mono"})

	fileJSON := call(t, source, "settings.exchange.export", nil)
	var file store.SettingsExchangeFile
	if err := json.Unmarshal(fileJSON, &file); err != nil || file.FileName == "" || file.Contents == "" {
		t.Fatalf("invalid exchange file: %s (%v)", fileJSON, err)
	}
	var events atomic.Int64
	target.SetEventHandler(func(raw []byte) {
		var event struct {
			Type           string `json:"type"`
			ConversationID int64  `json:"conversation_id"`
			Key            string `json:"key"`
			Value          string `json:"value"`
			Origin         string `json:"origin"`
		}
		if json.Unmarshal(raw, &event) == nil && event.Type == "prefs.changed" &&
			event.ConversationID == 0 && event.Key == key && event.Value == "mono" && event.Origin == "settings_exchange" {
			events.Add(1)
		}
	})
	defer target.SetEventHandler(nil)

	resultJSON := call(t, target, "settings.exchange.import", file)
	var result store.SettingsExchangeImport
	if err := json.Unmarshal(resultJSON, &result); err != nil || result.Status != "applied" || result.Changed != 1 {
		t.Fatalf("invalid exchange receipt: %s (%v)", resultJSON, err)
	}
	if prefs := call(t, target, "prefs.get", nil); string(prefs) != `{"appearance.network_icons":"mono"}` {
		t.Fatalf("target did not read the committed choice: %s", prefs)
	}

	call(t, target, "settings.exchange.import", file)
	if events.Load() != 1 {
		t.Fatalf("expected one event for the changed setting, got %d", events.Load())
	}
}
