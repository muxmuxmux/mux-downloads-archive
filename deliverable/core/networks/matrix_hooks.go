package networks

import (
	"context"
	"errors"

	"maunium.net/go/mautrix/bridgev2"
)

// ErrNoMatrix means the core was built without the Matrix network (no goolm tag).
var ErrNoMatrix = errors.New("this build has no Matrix network")

// matrixEncryption and matrixVerify are set by the Matrix network when it is linked in.
var (
	matrixEncryption func(ctx context.Context, login *bridgev2.UserLogin) (any, bool, error)
	matrixVerify     func(ctx context.Context, login *bridgev2.UserLogin, key string) (any, bool, error)
)

// MatrixEncryption reads a Matrix account's encryption state (matrix.md "Verification and key
// backup"); ok is false for another network's login.
func MatrixEncryption(ctx context.Context, login *bridgev2.UserLogin) (info any, ok bool, err error) {
	if matrixEncryption == nil {
		return nil, false, ErrNoMatrix
	}
	return matrixEncryption(ctx, login)
}

// MatrixVerify verifies a Matrix account's device with its recovery key or security phrase; the key
// is used once and never stored or logged.
func MatrixVerify(ctx context.Context, login *bridgev2.UserLogin, key string) (res any, ok bool, err error) {
	if matrixVerify == nil {
		return nil, false, ErrNoMatrix
	}
	return matrixVerify(ctx, login, key)
}
