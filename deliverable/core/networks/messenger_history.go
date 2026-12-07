package networks

import (
	"context"
	"errors"
	"fmt"

	"maunium.net/go/mautrix/bridgev2"
)

// EncryptedHistoryStatus is what Messenger reports about an account's secure storage backup
// (chat-networks.md "Messenger encrypted history").
type EncryptedHistoryStatus struct {
	Enrolled          bool
	Pending           bool
	HasBackup         bool
	AttemptsRemaining *int
}

// HistoryPINError is a refused PIN attempt with the attempts Messenger reports left, when it
// reports them.
type HistoryPINError struct {
	AttemptsRemaining *int
}

func (e *HistoryPINError) Error() string {
	if e.AttemptsRemaining == nil {
		return "Messenger did not accept the PIN"
	}
	return fmt.Sprintf("Messenger did not accept the PIN. %d attempts remaining", *e.AttemptsRemaining)
}

var (
	ErrHistoryNoBackup  = errors.New("this Messenger account has no Secure Storage PIN backup")
	ErrHistoryRunning   = errors.New("a PIN attempt is already running")
	ErrHistoryPending   = errors.New("Messenger hasn't confirmed history setup for this device")
	ErrHistoryPINFormat = errors.New("enter your six-digit PIN")
)

// EncryptedHistory restores a Messenger login's encrypted history. RestoreWithPIN makes exactly one
// attempt and zeroes pin.
type EncryptedHistory interface {
	Status(ctx context.Context) (EncryptedHistoryStatus, error)
	RestoreWithPIN(ctx context.Context, pin []byte) error
	Enrolled() bool
	IsEncryptedPortal(portal *bridgev2.Portal) bool
	Reopen(ctx context.Context, portal *bridgev2.Portal) (bool, error)
}
