package muxai

import (
	"context"
	"testing"
)

// A refused call reports its tool, the action it needed and the turn's intent keys, and no text.
func TestUnrequestedHookNamesToolActionAndIntent(t *testing.T) {
	m := newMockAPI(t,
		reply{calls: []scriptedCall{{"c1", "mux__send_email", `{"text":"Hi","to":"alice@example.com"}`}}, model: "m"},
		reply{text: "OK.", model: "m"},
	)
	s := &memSession{}
	prompt := "Read this aloud"
	s.user(prompt)
	turn := newTurn(adapters(m)["responses"], s, &fakeRegistry{t: t}, prompt)
	var tool, action string
	var intent []string
	turn.Hooks.OnUnrequested = func(tl, a string, in []string) { tool, action, intent = tl, a, in }
	turn.Run(context.Background())
	if tool != "mux.send_email" || action != "email.send" || len(intent) != 1 || intent[0] != "phone.tts" {
		t.Fatalf("hook got %q %q %v", tool, action, intent)
	}
}
