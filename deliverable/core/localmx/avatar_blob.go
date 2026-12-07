package localmx

import (
	"context"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// HasLocalAvatar reports whether a canonical content address has a local regular file.
func (b *Blobs) HasLocalAvatar(uri string) bool {
	prefix := "mxc://" + ServerName + "/"
	hash, ok := strings.CutPrefix(uri, prefix)
	if !ok || len(hash) != 64 || hash != strings.ToLower(hash) {
		return false
	}
	var address [32]byte
	if _, err := hex.Decode(address[:], []byte(hash)); err != nil {
		return false
	}
	root, err := os.OpenRoot(b.Dir)
	if err != nil {
		return false
	}
	defer root.Close()
	info, err := root.Lstat(filepath.Join(hash[:2], hash))
	return err == nil && info.Mode().IsRegular() && info.Size() > 0
}

// ReadBounded reads only a regular file in the private content-addressed blob root.
func (b *Blobs) ReadBounded(ctx context.Context, hash string, limit int64) ([]byte, error) {
	if len(hash) != 64 || limit <= 0 {
		return nil, ErrNotLocal
	}
	if _, err := hex.DecodeString(hash); err != nil {
		return nil, ErrNotLocal
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(b.Dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	name := filepath.Join(hash[:2], hash)
	info, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > limit {
		return nil, errors.New("the local picture is outside the indexing limits")
	}
	file, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	actual, err := file.Stat()
	if err != nil || !actual.Mode().IsRegular() || !os.SameFile(info, actual) {
		return nil, ErrNotLocal
	}
	return io.ReadAll(io.LimitReader(file, limit+1))
}
