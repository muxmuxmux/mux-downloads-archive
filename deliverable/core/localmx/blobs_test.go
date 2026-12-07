package localmx

import (
	"bytes"
	"os"
	"testing"
)

func TestBlobsPutRepairsTruncatedFile(t *testing.T) {
	blobs, err := NewBlobs(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	original := []byte("synthetic original video bytes")
	hash, err := blobs.Put(original)
	if err != nil {
		t.Fatal(err)
	}
	path := blobs.path(hash)
	if err := os.Truncate(path, 4); err != nil {
		t.Fatal(err)
	}
	repairedHash, err := blobs.Put(original)
	if err != nil || repairedHash != hash {
		t.Fatalf("Put after truncation returned %q, %v", repairedHash, err)
	}
	repaired, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(repaired, original) {
		t.Fatalf("repaired media = %q, error = %v", repaired, err)
	}
}
