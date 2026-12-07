package localmx

import "maunium.net/go/mautrix/bridgev2"

// RecreateClient disconnects a login's client, loads a fresh one and connects it, the way bridgev2
// recovers from an unknown error. A connector's client cannot always be connected again once it was
// disconnected (Telegram's gotd client reports "client already closed"), so reconnecting must load
// a new client rather than call Connect on the old one.
func RecreateClient(login *bridgev2.UserLogin) error {
	login.Client.Disconnect()
	ctx := login.Log.WithContext(login.Bridge.BackgroundCtx)
	if err := login.Bridge.Network.LoadUserLogin(ctx, login); err != nil {
		return err
	}
	login.Client.Connect(ctx)
	return nil
}
