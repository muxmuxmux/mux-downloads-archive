package networks

import (
	"context"
	"errors"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"
)

// Network-side person actions that bridgev2 has no event for (people.md "On the network"):
// closing a DM where the connector has no delete-chat handler, and removing a connection.

// ErrPersonActionUnsupported reports a person action the login's connector cannot make.
var ErrPersonActionUnsupported = errors.New("this network can't do that from mux")

// connectionRemover is the method the muxmuxmux forks add for Remove connection (Telegram
// contacts.deleteContacts, an XMPP roster removal).
type connectionRemover interface {
	RemoveConnection(ctx context.Context, userID networkid.UserID) error
}

// directDM closes a 1:1 chat through the connector's own session, for a connector with no
// delete-chat handler (Discord). Nil when no linked connector needs it.
var directDM = map[string]func(ctx context.Context, login *bridgev2.UserLogin, portal networkid.PortalKey) error{}

// directRemover removes a connection through the connector's own session (Discord's friends).
var directRemover = map[string]func(ctx context.Context, login *bridgev2.UserLogin, userID networkid.UserID) error{}

// CanCloseDM reports whether network closes a DM through the connector's session.
func CanCloseDM(network string) bool { return directDM[network] != nil }

// CloseDM closes a 1:1 chat on the network through the connector's session.
func CloseDM(ctx context.Context, network string, login *bridgev2.UserLogin, portal networkid.PortalKey) error {
	f := directDM[network]
	if f == nil || login == nil {
		return ErrPersonActionUnsupported
	}
	return f(ctx, login, portal)
}

// CanRemoveConnection reports whether the login can remove a connection: its network declares it
// and the connector has a way to make the call.
func CanRemoveConnection(network string, login *bridgev2.UserLogin) bool {
	n, err := Get(network)
	if err != nil || !n.Caps.RemoveConnection.Supported || login == nil || login.Client == nil {
		return false
	}
	if _, ok := login.Client.(connectionRemover); ok {
		return true
	}
	return directRemover[network] != nil
}

// RemoveConnection removes the user from the account's contacts or friends on the network.
func RemoveConnection(ctx context.Context, network string, login *bridgev2.UserLogin, userID networkid.UserID) error {
	if !CanRemoveConnection(network, login) {
		return ErrPersonActionUnsupported
	}
	if r, ok := login.Client.(connectionRemover); ok {
		return r.RemoveConnection(ctx, userID)
	}
	return directRemover[network](ctx, login, userID)
}

// PersonCaps returns a network's person-action capabilities, all No for an unknown network.
func PersonCaps(network string) (block, report, deleteChat, remove Capability) {
	n, err := Get(network)
	if err != nil {
		return
	}
	return n.Caps.Block, n.Caps.ReportSpam, n.Caps.DeleteChat, n.Caps.RemoveConnection
}

// Connect and add (people.md "Connect and add").

// Connection states a connector reports.
const (
	ConnectionConnected = "connected"
	ConnectionPending   = "pending"
)

// connectionAdder is the method the muxmuxmux forks add for the Connect row (Telegram
// contacts.addContact, an XMPP roster add with a subscription request).
type connectionAdder interface {
	AddConnection(ctx context.Context, userID networkid.UserID) error
}

// connectionStater reports, from the connector's own cache, whether the user is connected or a
// request is pending.
type connectionStater interface {
	ConnectionState(ctx context.Context, userID networkid.UserID) (string, error)
}

// directAdder adds a connection through the connector's own session (Discord's friend request).
var directAdder = map[string]func(ctx context.Context, login *bridgev2.UserLogin, userID networkid.UserID) error{}

// directState reads a connection's state through the connector's own session.
var directState = map[string]func(ctx context.Context, login *bridgev2.UserLogin, userID networkid.UserID) (string, error){}

// CanAddConnection reports whether the login can add a connection: its network declares
// add_contact and the connector has a call for it. Matrix's Start chat goes through the core's
// start-chat path instead.
func CanAddConnection(network string, login *bridgev2.UserLogin) bool {
	n, err := Get(network)
	if err != nil || !n.Caps.AddContact.Supported || login == nil || login.Client == nil {
		return false
	}
	if _, ok := login.Client.(connectionAdder); ok {
		return true
	}
	return directAdder[network] != nil
}

// AddConnection adds the user to the account's contacts, friends or roster on the network.
func AddConnection(ctx context.Context, network string, login *bridgev2.UserLogin, userID networkid.UserID) error {
	if !CanAddConnection(network, login) {
		return ErrPersonActionUnsupported
	}
	if a, ok := login.Client.(connectionAdder); ok {
		return a.AddConnection(ctx, userID)
	}
	return directAdder[network](ctx, login, userID)
}

// ConnectionState is the connector's own view of the connection: ConnectionConnected,
// ConnectionPending, or "" when it does not know or there is none.
func ConnectionState(ctx context.Context, network string, login *bridgev2.UserLogin, userID networkid.UserID) string {
	if login == nil || login.Client == nil {
		return ""
	}
	var (
		state string
		err   error
	)
	if s, ok := login.Client.(connectionStater); ok {
		state, err = s.ConnectionState(ctx, userID)
	} else if f := directState[network]; f != nil {
		state, err = f(ctx, login, userID)
	}
	if err != nil {
		return ""
	}
	return state
}
