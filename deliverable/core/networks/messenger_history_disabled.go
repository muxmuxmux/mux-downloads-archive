//go:build no_messenger

package networks

import "maunium.net/go/mautrix/bridgev2"

// MessengerEncryptedHistory is unavailable in builds without Messenger.
func MessengerEncryptedHistory(*bridgev2.UserLogin) EncryptedHistory { return nil }
