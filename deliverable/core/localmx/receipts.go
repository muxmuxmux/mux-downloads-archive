package localmx

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/rs/zerolog"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"
)

// ErrNoReadReceipts is returned when the chat's network has no read receipts.
var ErrNoReadReceipts = errors.New("this network does not support read receipts")

// SendAccountReadReceipt sends a bounded receipt through the exact owning login. The native
// receipt never falls back to a preferred login or an unspecified provider read position.
func SendAccountReadReceipt(ctx context.Context, portal *bridgev2.Portal, login *bridgev2.UserLogin, eventID id.EventID) error {
	if portal == nil || login == nil || login.Client == nil || login.Bridge != portal.Bridge ||
		(portal.Receiver != "" && portal.Receiver != login.ID) || !login.Client.IsLoggedIn() {
		return errors.New("the receipt account is not connected to this chat")
	}
	br := portal.Bridge
	up, err := br.DB.UserPortal.Get(ctx, login.UserLogin, portal.PortalKey)
	if err != nil {
		return err
	}
	rr, ok := login.Client.(bridgev2.ReadReceiptHandlingNetworkAPI)
	if !ok {
		return ErrNoReadReceipts
	}
	evt := &bridgev2.MatrixReadReceipt{
		Portal:  portal,
		EventID: eventID,
		Receipt: event.ReadReceipt{Timestamp: time.Now()},
	}
	if evt.ExactMessage, err = br.DB.Message.GetPartByMXID(ctx, eventID); err != nil {
		return fmt.Errorf("find the message: %w", err)
	}
	if evt.ExactMessage == nil || evt.ExactMessage.Room != portal.PortalKey {
		return errors.New("no exact native receipt target in this conversation")
	}
	evt.ReadUpTo = evt.ExactMessage.Timestamp
	if up != nil {
		if !up.LastRead.Before(evt.ReadUpTo) {
			return nil
		}
		evt.LastRead = up.LastRead
	}
	if err = rr.HandleMatrixReadReceipt(ctx, evt); err != nil {
		return err
	}
	if up == nil {
		up = database.UserPortalFor(login.UserLogin, portal.PortalKey)
	} else {
		up = up.CopyWithoutValues()
	}
	if up.LastRead.Before(evt.ReadUpTo) {
		up.LastRead = evt.ReadUpTo
	}
	if err = br.DB.UserPortal.Put(ctx, up); err != nil {
		zerolog.Ctx(ctx).Err(err).Msg("Failed to save the read position after a read receipt")
	}
	if br.DisappearLoop != nil && portal.MXID != "" {
		br.DisappearLoop.StartAllBefore(ctx, portal.MXID, evt.ReadUpTo)
	}
	return nil
}
