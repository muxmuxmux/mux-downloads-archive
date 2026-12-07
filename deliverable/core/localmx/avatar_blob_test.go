package localmx

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadBoundedAvatarBlobOnlyReadsPrivateRegularFiles(t *testing.T) {
	root := t.TempDir()
	blobs, err := NewBlobs(root)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	payload := []byte("fixture")
	hash, err := blobs.Put(payload)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := blobs.ReadBounded(ctx, hash, int64(len(payload))); err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("valid local blob: %q, %v", got, err)
	}
	if _, err := blobs.ReadBounded(ctx, hash, int64(len(payload)-1)); err == nil {
		t.Fatal("oversized local file was read")
	}
	outside := filepath.Join(t.TempDir(), "foreign")
	if err = os.WriteFile(outside, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	other := strings.Repeat("a", 64)
	if err = os.MkdirAll(filepath.Dir(blobs.path(other)), 0o700); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(outside, blobs.path(other)); err != nil {
		t.Fatal(err)
	}
	if _, err = blobs.ReadBounded(ctx, other, int64(len(payload))); err == nil {
		t.Fatal("read a path that escapes the private blob store")
	}
	if !blobs.HasLocalAvatar(string(blobs.URI(hash))) {
		t.Fatal("the private regular file was not found")
	}
	for _, ref := range []string{
		string(blobs.URI(other)), string(blobs.URI(strings.Repeat("c", 64))),
		string(blobs.URI(strings.ToUpper(hash))), "mxc://foreign.example/" + hash,
		"https://example.com/" + hash, "mxc://most.local/../" + hash,
	} {
		if blobs.HasLocalAvatar(ref) {
			t.Fatalf("unavailable or invalid avatar offered: %s", ref)
		}
	}
}
