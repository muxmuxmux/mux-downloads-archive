// Package presence holds the one rule for what mux may announce about the user (safety.md
// "Incognito and presence"). Every path that sends the user's presence, typing or receipts
// asks MayBroadcast first.
package presence

// Kind is what would be announced.
type Kind int

const (
	// Online is the user's own available or online presence.
	Online Kind = iota
	// Typing is a typing or recording indicator.
	Typing
	// Receipt is a read or story-seen receipt, or a network delivery acknowledgement.
	Receipt
	// Session is the connection-level availability a network needs to deliver messages at all
	// (XMPP available presence, Slack active connection). Allowed whenever Incognito is off;
	// the foreground does not matter.
	Session
)

func (k Kind) String() string {
	switch k {
	case Online:
		return "presence"
	case Typing:
		return "typing"
	case Receipt:
		return "receipt"
	case Session:
		return "session"
	}
	return "unknown"
}

// State is what the decision depends on.
type State struct {
	// Incognito is global Incognito, or the chat's own Always use Incognito.
	Incognito bool
	// SuppressRead and SuppressType are the Incognito switches; on by default.
	SuppressRead bool
	SuppressType bool
	// Foreground is whether the app last said it is on screen.
	Foreground bool
	// Explicit is a user action that asks for this one send (Send receipts now, Mark seen).
	Explicit bool
}

// MayBroadcast reports whether mux may announce kind in state.
//
//   - Online presence: only outside Incognito and only in the foreground. Nothing overrides this.
//   - Typing: never in Incognito while Suppress typing indicators is on.
//   - Receipt: never automatically in Incognito while Suppress read receipts is on; an explicit
//     user request for that receipt is allowed.
//   - Session: connection-level availability, whenever Incognito is off.
func MayBroadcast(kind Kind, s State) bool {
	switch kind {
	case Online:
		return !s.Incognito && s.Foreground
	case Typing:
		return !(s.Incognito && s.SuppressType)
	case Receipt:
		return s.Explicit || !(s.Incognito && s.SuppressRead)
	case Session:
		return !s.Incognito
	}
	return false
}
