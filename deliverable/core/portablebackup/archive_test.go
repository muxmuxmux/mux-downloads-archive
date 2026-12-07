package portablebackup

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func fixtureArchive(t *testing.T, data []byte) ([]byte, string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "most.db"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	hash := sha256.Sum256(data)
	m := manifest{
		Version: formatVersion,
		Schema:  minimumPhotoSchema,
		Scope:   photoScope,
		Bytes:   int64(len(data)),
		Files:   []entry{{"most.db", int64(len(data)), hex.EncodeToString(hash[:])}},
	}
	code, err := recoveryCode()
	if err != nil {
		t.Fatal(err)
	}
	var encrypted bytes.Buffer
	if err := writeArchive(t.Context(), &encrypted, root, m, code); err != nil {
		t.Fatal(err)
	}
	return encrypted.Bytes(), code
}

func TestEncryptedArchiveRoundTrip(t *testing.T) {
	payload := bytes.Repeat([]byte("fictional portable history"), 8000)
	encrypted, code := fixtureArchive(t, payload)
	if bytes.Contains(encrypted, payload[:40]) || bytes.Contains(encrypted, []byte(manifestName)) {
		t.Fatal("plaintext leaked to the document")
	}
	dir, m, err := stageArchive(t.Context(), bytes.NewReader(encrypted), t.TempDir(), code, int64(len(payload)), photoScope)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "most.db"))
	if err != nil || !bytes.Equal(data, payload) || m.Bytes != int64(len(payload)) {
		t.Fatalf("roundtrip: %d bytes, %v", len(data), err)
	}
}

func TestArchiveRejectsTamperTruncationWrongCodeAndInsufficientSpace(t *testing.T) {
	payload := bytes.Repeat([]byte("private synthetic data"), 6000)
	encrypted, code := fixtureArchive(t, payload)
	wrongCode, err := recoveryCode()
	if err != nil {
		t.Fatal(err)
	}
	tampered := bytes.Clone(encrypted)
	tampered[len(tampered)-1] ^= 0xff
	for _, tt := range []struct {
		name string
		data []byte
		code string
		room int64
	}{
		{"tampered", tampered, code, int64(len(payload))},
		{"truncated", encrypted[:len(encrypted)-1], code, int64(len(payload))},
		{"trailing", append(bytes.Clone(encrypted), 0), code, int64(len(payload))},
		{"wrong-key", encrypted, wrongCode, int64(len(payload))},
		{"too-small", encrypted, code, int64(len(payload) - 1)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			parent := t.TempDir()
			dir, _, err := stageArchive(t.Context(), bytes.NewReader(tt.data), parent, tt.code, tt.room, photoScope)
			if dir != "" || err == nil {
				t.Fatal("accepted invalid backup")
			}
			files, err := os.ReadDir(parent)
			if err != nil || len(files) != 0 {
				t.Fatalf("left staged data: %v", err)
			}
		})
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := stageArchive(cancelled, bytes.NewReader(encrypted), t.TempDir(), code, int64(len(payload)), photoScope); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled restore: %v", err)
	}
}

func TestManifestRejectsCredentialAndTraversalPaths(t *testing.T) {
	sum := sha256.Sum256(nil)
	digest := hex.EncodeToString(sum[:])
	for _, name := range []string{"secrets.key", "most.db-wal", "graph.db", "../most.db", "blobs/../../most.db", "blobs/ff/" + digest, "/most.db"} {
		m := manifest{Version: formatVersion, Schema: minimumPhotoSchema, Scope: photoScope, Files: []entry{{name, 0, digest}, {"most.db", 0, digest}}}
		if err := validateManifest(m, 0); err == nil {
			t.Errorf("accepted %q", name)
		}
	}
}
