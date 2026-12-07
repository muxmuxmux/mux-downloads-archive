//go:build !no_messenger

package networks

import (
	"context"
	"errors"

	meta "go.mau.fi/mautrix-meta/pkg/connector"
	"go.mau.fi/mautrix-meta/pkg/messagix/securehistory"
	"maunium.net/go/mautrix/bridgev2"
)

type metaEncryptedHistory struct{ client *meta.MetaClient }

// MessengerEncryptedHistory returns the encrypted-history restore of a Messenger login, or nil for
// any other login.
func MessengerEncryptedHistory(login *bridgev2.UserLogin) EncryptedHistory {
	if login == nil {
		return nil
	}
	client, ok := login.Client.(*meta.MetaClient)
	if !ok || client.LoginMeta == nil || !client.LoginMeta.Platform.IsMessenger() {
		return nil
	}
	return metaEncryptedHistory{client}
}

func (h metaEncryptedHistory) Status(ctx context.Context) (EncryptedHistoryStatus, error) {
	status, err := h.client.EncryptedHistoryStatus(ctx)
	if err != nil {
		return EncryptedHistoryStatus{}, err
	}
	return EncryptedHistoryStatus{Enrolled: status.Enrolled, Pending: status.Pending,
		HasBackup: status.HasBackup, AttemptsRemaining: status.AttemptsRemaining}, nil
}

func (h metaEncryptedHistory) RestoreWithPIN(ctx context.Context, pin []byte) error {
	return mapHistoryError(h.client.RestoreEncryptedHistory(ctx, pin))
}

func mapHistoryError(err error) error {
	var recoveryErr *securehistory.RecoveryError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &recoveryErr):
		return &HistoryPINError{AttemptsRemaining: recoveryErr.AttemptsRemaining}
	case errors.Is(err, securehistory.ErrNoPINBackup):
		return ErrHistoryNoBackup
	case errors.Is(err, meta.ErrHistoryRestoreRunning):
		return ErrHistoryRunning
	case errors.Is(err, meta.ErrHistoryEnrollmentPending):
		return ErrHistoryPending
	case errors.Is(err, meta.ErrHistoryPINFormat):
		return ErrHistoryPINFormat
	}
	return err
}

func (h metaEncryptedHistory) Enrolled() bool { return h.client.CanBackfillEncrypted() }

func (h metaEncryptedHistory) IsEncryptedPortal(portal *bridgev2.Portal) bool {
	return meta.IsEncryptedHistoryPortal(portal)
}

func (h metaEncryptedHistory) Reopen(ctx context.Context, portal *bridgev2.Portal) (bool, error) {
	return h.client.ReopenEncryptedBackfill(ctx, portal)
}
