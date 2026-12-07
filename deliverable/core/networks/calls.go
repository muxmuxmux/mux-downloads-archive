package networks

import (
	"sync/atomic"
	"time"

	"maunium.net/go/mautrix/bridgev2"
)

// CallEvent is a call signal that a connector does not turn into a message itself, such as
// WhatsApp's CallTerminate (chat-networks.md, "Incoming calls").
type CallEvent struct {
	Network string
	Login   *bridgev2.UserLogin
	// Kind is WhatsApp's "offer", "accept", "reject" or "terminate", or another network's
	// "answered" or "ended" for a call that rang.
	Kind   string
	CallID string
	// Video and Group describe an offer: a video call, a group call.
	Video  bool
	Group  bool
	Reason string
	TS     time.Time
	// Tags are an offer node's child tag names, for the log: protocol names, never content.
	Tags []string
}

var callHandler atomic.Pointer[func(CallEvent)]

// SetCallHandler registers the function that receives call signals.
func SetCallHandler(fn func(CallEvent)) { callHandler.Store(&fn) }

func emitCall(e CallEvent) {
	if fn := callHandler.Load(); fn != nil {
		(*fn)(e)
	}
}
