package networks

import (
	"context"
	"sync/atomic"
	"time"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"
)

// Live locations (location-sharing.md): positions a connector receives but does not bridge, and
// most's own sending where the connector sends only one-time locations.

// LiveEvent is a live location's position from the network, for a message the connector bridged.
type LiveEvent struct {
	Network string
	Login   *bridgev2.UserLogin
	// MessageID is the bridged message's network ID; Receivers are the portal receivers to look
	// it up under, in order.
	MessageID networkid.MessageID
	Receivers []networkid.UserLoginID
	// SenderIDs, set instead of MessageID where the network's update names no message (WhatsApp),
	// are the sharer's ghost IDs; the update applies to their newest live location in the account.
	SenderIDs []networkid.UserID
	Lat, Lng  float64
	Updated   time.Time
	// Until is when it ends, zero when the network does not say.
	Until   time.Time
	Stopped bool
}

var liveHandler atomic.Pointer[func(LiveEvent)]

// SetLiveHandler registers the function that receives live location positions.
func SetLiveHandler(fn func(LiveEvent)) { liveHandler.Store(&fn) }

func emitLive(e LiveEvent) {
	if fn := liveHandler.Load(); fn != nil {
		(*fn)(e)
	}
}

// LiveSender sends a live location in one chat: Start with the first point and how long it runs,
// Update with later points, Stop to end it. Each is called only for a share the user started.
// UntilStopped is whether Start takes a zero duration: a live location with no end.
type LiveSender struct {
	UntilStopped bool
	Start        func(ctx context.Context, login *bridgev2.UserLogin, portal networkid.PortalKey, lat, lng float64, d time.Duration) (networkid.MessageID, error)
	Update       func(ctx context.Context, login *bridgev2.UserLogin, portal networkid.PortalKey, msg networkid.MessageID, lat, lng float64) error
	Stop         func(ctx context.Context, login *bridgev2.UserLogin, portal networkid.PortalKey, msg networkid.MessageID) error
}

// LiveSenderOf is the network's live location sender, or nil.
func LiveSenderOf(network string) *LiveSender {
	if n, ok := registry[network]; ok {
		return n.LiveLocation
	}
	return nil
}
