package networks

import (
	"context"

	"go.mau.fi/whatsmeow"
	"maunium.net/go/mautrix/bridgev2"
)

// WakeResult says what a wake check found for one login. A wake check never resets a connection
// itself: the core decides, and only for a login that has been connected for a while (apps.md
// "Background connection"), so a reset cannot race the connector's own reconnect.
type WakeResult struct {
	Checked    bool // a keepalive was sent
	Unanswered bool // it went unanswered within the check's time
}

// wakeWhatsmeow sends one keepalive on a whatsmeow connection. While the phone sleeps, whatsmeow's
// own keepalive timer does not run, so the server may have dropped the socket unnoticed.
func wakeWhatsmeow(ctx context.Context, cli *whatsmeow.Client) WakeResult {
	if cli == nil || !cli.IsConnected() || !cli.IsLoggedIn() {
		return WakeResult{}
	}
	ok, _ := cli.DangerousInternals().SendKeepAlive(ctx)
	if ok || ctx.Err() != nil {
		return WakeResult{Checked: true}
	}
	return WakeResult{Checked: true, Unanswered: true}
}

// resetWhatsmeow makes whatsmeow drop its socket and reconnect on its own; it is idempotent.
func resetWhatsmeow(cli *whatsmeow.Client) bool {
	if cli == nil || !cli.IsLoggedIn() {
		return false
	}
	cli.ResetConnection()
	return true
}

// SoftReset is a network's own lightweight reconnect of one login, or nil to recreate the client.
type SoftReset func(login *bridgev2.UserLogin) bool
