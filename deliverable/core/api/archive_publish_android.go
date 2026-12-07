package api

import "golang.org/x/sys/unix"

func publishVerifiedArchive(staged, destination string) error {
	// Android app sandboxes can deny hard links, even within private cache.
	// The authenticated draft and destination are in the same directory.
	return unix.Renameat2(unix.AT_FDCWD, staged, unix.AT_FDCWD, destination, unix.RENAME_NOREPLACE)
}
