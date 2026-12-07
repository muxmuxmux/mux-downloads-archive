//go:build !linux && !darwin

package portablebackup

func archiveSpace(string) (blocks, size uint64, ok bool) {
	return 0, 0, false
}
