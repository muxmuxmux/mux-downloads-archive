package portablebackup

import "golang.org/x/sys/unix"

func exchangeDirectories(parent int, live, stage string) error {
	return unix.RenameatxNp(parent, live, parent, stage, unix.RENAME_SWAP)
}

func installFreshDirectory(parent int, stage, live string) error {
	return unix.RenameatxNp(parent, stage, parent, live, unix.RENAME_EXCL)
}
