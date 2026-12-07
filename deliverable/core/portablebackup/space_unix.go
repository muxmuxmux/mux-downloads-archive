//go:build linux || darwin

package portablebackup

import "golang.org/x/sys/unix"

func archiveSpace(path string) (blocks, size uint64, ok bool) {
	var stats unix.Statfs_t
	if err := unix.Statfs(path, &stats); err != nil || stats.Bsize <= 0 {
		return 0, 0, false
	}
	return uint64(stats.Bavail), uint64(stats.Bsize), true
}
