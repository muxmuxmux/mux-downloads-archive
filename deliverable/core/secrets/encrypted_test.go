package secrets

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func key(b byte) []byte { return bytes.Repeat([]byte{b}, 32) }

func TestEncryptedStoreRoundTrip(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir, key(1), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Put("a/app_password", "hunter2"); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, "secrets.enc"))
	if bytes.Contains(raw, []byte("hunter2")) {
		t.Fatal("secret stored in the clear")
	}
	again, err := Open(dir, key(1), nil)
	if err != nil {
		t.Fatal(err)
	}
	if v, err := again.Get("a/app_password"); err != nil || v != "hunter2" {
		t.Fatalf("got %q, %v", v, err)
	}
	if err = again.Delete("a/app_password"); err != nil {
		t.Fatal(err)
	}
	if _, err = again.Get("a/app_password"); err != ErrNotFound {
		t.Fatalf("after delete: %v", err)
	}
}

func TestPlaintextMigratesIntoEncrypted(t *testing.T) {
	dir := t.TempDir()
	plain, _ := NewFileStore(filepath.Join(dir, "secrets.json"))
	_ = plain.Put("gmail:x/app_password", "abcd efgh")
	s, err := Open(dir, key(2), nil)
	if err != nil {
		t.Fatal(err)
	}
	if v, err := s.Get("gmail:x/app_password"); err != nil || v != "abcd efgh" {
		t.Fatalf("migrated value: %q, %v", v, err)
	}
	if _, err = os.Stat(filepath.Join(dir, "secrets.json")); !os.IsNotExist(err) {
		t.Fatalf("secrets.json should be gone after the move: %v", err)
	}
}

func TestWrongKeyKeepsOldFileAside(t *testing.T) {
	dir := t.TempDir()
	s, _ := Open(dir, key(3), nil)
	_ = s.Put("k", "v")
	var notes []string
	s2, err := Open(dir, key(4), func(m string) { notes = append(notes, m) })
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s2.Get("k"); err != ErrNotFound {
		t.Fatalf("new store should start empty: %v", err)
	}
	entries, _ := os.ReadDir(dir)
	aside := false
	for _, e := range entries {
		aside = aside || strings.HasPrefix(e.Name(), "secrets.enc.unreadable-")
	}
	if !aside || len(notes) != 1 {
		t.Fatalf("unreadable file not kept aside: %v %v", entries, notes)
	}
}

func TestNoKeyUsesPlaintextStore(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := s.(*FileStore); !ok {
		t.Fatalf("got %T", s)
	}
}
