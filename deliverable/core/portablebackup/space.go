package portablebackup

import "errors"

var ErrArchiveWorkspaceFull = errors.New("not enough free space in the archive workspace")

func requireArchiveSpace(path string, size int64) error {
	if size <= 0 {
		return nil
	}
	blocks, blockSize, ok := archiveSpace(path)
	if ok && blocks < 1+(uint64(size)-1)/blockSize {
		return ErrArchiveWorkspaceFull
	}
	return nil
}
