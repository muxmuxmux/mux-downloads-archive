//go:build !no_telegram

package networks

import (
	"maunium.net/go/mautrix/bridgev2"

	"go.mau.fi/mautrix-telegram/pkg/gotd/tg"
)

// TelegramAPI is the login's own gotd API client, for the paced roster reads of directory.md
// "Rosters"; it errs while the login is not connected.
func TelegramAPI(login *bridgev2.UserLogin) (*tg.Client, error) { return telegramAPI(login) }
