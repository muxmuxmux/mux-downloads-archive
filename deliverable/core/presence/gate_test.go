package presence

import "testing"

// TestPresenceGate is the table safety.md "Incognito and presence" describes.
func TestPresenceGate(t *testing.T) {
	strict := State{Incognito: true, SuppressRead: true, SuppressType: true, Foreground: true}
	for _, kind := range []Kind{Online, Typing, Receipt} {
		if MayBroadcast(kind, strict) {
			t.Errorf("%s was allowed in Incognito", kind)
		}
	}
	explicit := strict
	explicit.Explicit = true
	if MayBroadcast(Online, explicit) || MayBroadcast(Typing, explicit) {
		t.Error("an explicit receipt request allowed presence or typing in Incognito")
	}
	if !MayBroadcast(Receipt, explicit) {
		t.Error("Send receipts now must still send in Incognito")
	}
	normal := State{SuppressRead: true, SuppressType: true, Foreground: true}
	for _, kind := range []Kind{Online, Typing, Receipt} {
		if !MayBroadcast(kind, normal) {
			t.Errorf("%s was refused outside Incognito", kind)
		}
	}
	normal.Foreground = false
	if MayBroadcast(Online, normal) {
		t.Error("presence was allowed in the background")
	}
	if !MayBroadcast(Typing, normal) || !MayBroadcast(Receipt, normal) {
		t.Error("typing and receipts do not depend on the foreground")
	}
	if !MayBroadcast(Session, State{}) || MayBroadcast(Session, State{Incognito: true, Foreground: true, Explicit: true}) {
		t.Error("session availability must follow Incognito alone, whatever the foreground")
	}
	// The user's own Suppress switches turned off.
	open := State{Incognito: true, Foreground: true}
	if MayBroadcast(Online, open) {
		t.Error("presence was allowed in Incognito with the Suppress switches off")
	}
	if !MayBroadcast(Typing, open) || !MayBroadcast(Receipt, open) {
		t.Error("turned-off Suppress switches must keep their documented effect")
	}
}
