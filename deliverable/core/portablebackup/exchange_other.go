//go:build !linux && !darwin

package portablebackup

import "errors"

func exchangeDirectories(_ int, _, _ string) error {
	return errors.New("atomic directory exchange is not supported on this platform")
}

func installFreshDirectory(parent int, stage, live string) error {
	return errors.New("atomic install is not supported on this platform")
}
