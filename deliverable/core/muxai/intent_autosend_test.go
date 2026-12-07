package muxai

import "testing"

func TestAsksToSend(t *testing.T) {
	for text, want := range map[string]bool{
		"tomorrow at 9 send Bob the report":                      true,
		"When Bob messages me on Signal, reply that I'm driving": true,
		"forward it to alice@example.com":                        true,
		"tomorrow at 9 remind me to send Bob the report":         false,
		"remind me to reply to Alice":                            false,
		"summarize my unread mail":                               false,
		"remind me at 9 and send Bob the report":                 true,
	} {
		if got := AsksToSend(text); got != want {
			t.Errorf("AsksToSend(%q) = %v, want %v", text, got, want)
		}
	}
	in := DeriveIntent("tomorrow remind me to send Bob the report").WithoutSends()
	if in.Allows("chat.send") || in.Allows("email.send") || !in.Allows("drafts.write") {
		t.Fatalf("WithoutSends %+v", in)
	}
}
