package portablebackup

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
	"testing"

	"filippo.io/age"
)

func TestLargeUnifiedArchiveStreaming(t *testing.T) {
	if testing.Short() {
		t.Skip("streams a sparse fixture through the authenticated writer")
	}
	const size int64 = (4 << 30) + 1
	ctx := t.Context()
	dir := t.TempDir()
	path := filepath.Join(dir, unifiedDB)
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(size); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	hash := sha256.New()
	zeroes := make([]byte, 1<<20)
	for left := size; left > 0; {
		n := min(left, int64(len(zeroes)))
		if _, err := hash.Write(zeroes[:n]); err != nil {
			t.Fatal(err)
		}
		left -= n
	}
	item := entry{Name: unifiedDB, Bytes: size, SHA256: hex.EncodeToString(hash.Sum(nil))}
	m := manifest{
		Version: formatVersion, Scope: unifiedScope, Schema: unifiedVersion, Bytes: size, Files: []entry{item},
		Unified: &UnifiedManifest{Version: unifiedVersion, Encrypted: true, CreatedAt: "2026-12-04T00:00:00Z", Coverage: []UnifiedCoverage{}},
	}
	key, err := recoveryCode()
	if err != nil {
		t.Fatal(err)
	}
	reader, writer := io.Pipe()
	defer reader.Close()
	done := make(chan error, 1)
	go func() {
		err := writeArchive(ctx, writer, root, m, key)
		_ = writer.CloseWithError(err)
		done <- err
	}()
	encoded := &io.LimitedReader{R: reader, N: maxUnifiedStream + 1}
	identity, err := age.NewScryptIdentity(key)
	if err != nil {
		t.Fatal(err)
	}
	identity.SetMaxWorkFactor(workFactor)
	plain, err := age.Decrypt(encoded, identity)
	if err != nil {
		t.Fatal(err)
	}
	tarReader := tar.NewReader(plain)
	got, err := readManifest(tarReader, maxUnifiedBytes, unifiedScope)
	if err != nil || got.Bytes != size || len(got.Files) != 1 || got.Files[0] != item {
		t.Fatalf("large manifest did not round-trip: %v", err)
	}
	h, err := tarReader.Next()
	if err != nil || !regularHeader(h, unifiedDB) || h.Size != size {
		t.Fatalf("large USTAR member did not round-trip: %v", err)
	}
	if err := copyEntry(ctx, io.Discard, tarReader, item, true); err != nil {
		t.Fatal(err)
	}
	if _, err := tarReader.Next(); !errors.Is(err, io.EOF) {
		t.Fatalf("archive terminator: %v", err)
	}
	if err := endOfStream(plain); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if wireBytes := maxUnifiedStream + 1 - encoded.N; wireBytes <= size {
		t.Fatalf("wire byte counter = %d, expected more than %d", wireBytes, size)
	}
}

func TestUnifiedUSTAREntryBoundary(t *testing.T) {
	const digest = "0000000000000000000000000000000000000000000000000000000000000000"
	m := manifest{
		Version: formatVersion, Scope: unifiedScope, Schema: unifiedVersion,
		Unified: &UnifiedManifest{Version: unifiedVersion, CreatedAt: "2026-12-04T00:00:00Z", Coverage: []UnifiedCoverage{}},
	}
	for _, size := range []int64{(1 << 30) + 1, (4 << 30) + 1, MaxPortableEntryBytes} {
		m.Bytes, m.Files = size, []entry{{Name: unifiedDB, Bytes: size, SHA256: digest}}
		if err := validateManifest(m, maxUnifiedBytes); err != nil {
			t.Fatalf("manifest at %d bytes: %v", size, err)
		}
		var buf bytes.Buffer
		if err := tar.NewWriter(&buf).WriteHeader(&tar.Header{Name: unifiedDB, Size: size, Mode: 0o600, Format: tar.FormatUSTAR}); err != nil {
			t.Fatalf("USTAR header at %d bytes: %v", size, err)
		}
		if n := unifiedTarRemainder(1, m.Files); n <= size || n%tarBlockSize != tarBlockSize-1 {
			t.Fatalf("invalid remaining TAR length %d for member %d", n, size)
		}
	}
	m.Bytes++
	m.Files[0].Bytes++
	if err := validateManifest(m, maxUnifiedBytes); !errors.Is(err, ErrUnifiedTooLarge) {
		t.Fatalf("oversize member: %v", err)
	}
	m.Files = []entry{
		{Name: "blobs/00/" + digest, Bytes: 5 << 30, SHA256: digest},
		{Name: unifiedDB, Bytes: 5 << 30, SHA256: digest},
	}
	m.Bytes = 10 << 30
	if err := validateManifest(m, maxUnifiedBytes); err != nil {
		t.Fatalf("valid aggregate over the per-entry limit: %v", err)
	}
	m.Bytes = math.MaxInt64
	if err := validateManifest(m, maxUnifiedBytes); !errors.Is(err, ErrUnifiedTooLarge) {
		t.Fatalf("unrepresentable total: %v", err)
	}
}

func TestUnifiedArchiveWorkspaceAdmission(t *testing.T) {
	dir := t.TempDir()
	blocks, size, ok := archiveSpace(dir)
	if !ok || size == 0 || blocks > (math.MaxInt64-1)/size {
		t.Skip("filesystem does not report a representable free-space bound")
	}
	if err := requireArchiveSpace(dir, math.MaxInt64); !errors.Is(err, ErrArchiveWorkspaceFull) {
		t.Fatalf("declared bytes beyond the workspace allocation: %v", err)
	}
}
