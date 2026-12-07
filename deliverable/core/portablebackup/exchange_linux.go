package portablebackup

import "golang.org/x/sys/unix"

func exchangeDirectories(parent int, live, stage string) error {
	return unix.Renameat2(parent, live, parent, stage, unix.RENAME_EXCHANGE)
}

func installFreshDirectory(parent int, stage, live string) error {
	return unix.Renameat2(parent, stage, parent, live, unix.RENAME_NOREPLACE)
}
