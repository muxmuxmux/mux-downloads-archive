package api

import (
	"testing"
	"time"
)

func TestAccountHistoryInheritsWithoutAddingAutomaticWork(t *testing.T) {
	defaults := historySettings(nil)
	state := accountHistoryState{}
	if defaults.Mode != "on_demand" || state.due(defaults) != 0 {
		t.Fatal("existing accounts should retain their automatic behavior")
	}
	defaults = historyDefaultSettings{Mode: "weekly", Changed: 100}
	if got := state.due(defaults); got != 100+historyInterval.Milliseconds() {
		t.Fatalf("inherited weekly due = %d", got)
	}
	state.Mode = "off"
	state.Manual, state.Requested = 31, 200
	if state.due(defaults) != 0 {
		t.Fatal("off must pause queued history")
	}
	state.Mode = "on_demand"
	if state.due(defaults) != 200 {
		t.Fatal("on-demand should run only its explicit request")
	}
	state.Retry = time.Hour.Milliseconds()
	if state.due(defaults) != state.Retry {
		t.Fatal("retry backoff must be respected")
	}
	state.Manual = 0
	if state.due(defaults) != 0 {
		t.Fatal("the override must prevent inherited weekly history")
	}
}

func TestOlderHistoryOnlyExposesVerifiedBackwardAdapters(t *testing.T) {
	for network, want := range map[string]bool{
		"matrix": true, "reddit": true, "irc": false, "signal": false, "gmail": false,
		"whatsapp": false, "googlechat": false, "telegram": false, "": false,
	} {
		if got := supportsOlderHistory(network); got != want {
			t.Fatalf("%q history support = %v", network, got)
		}
	}
}
